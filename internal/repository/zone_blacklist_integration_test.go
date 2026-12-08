package repository_test

import (
	"context"
	"testing"
	"time"

	"location/internal/migrate"
	"location/internal/model"
	"location/internal/repository"
	"location/migrations"
)

func TestZoneBlacklistTravelAndUndo(t *testing.T) {
	db := isolatedPostgres(t)
	ctx := context.Background()
	if err := migrate.Run(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	repo := repository.NewPostgres(db)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string, wantHidden bool) {
		t.Helper()
		p, err := repo.Get(ctx, id)
		if err != nil || p.Hidden != wantHidden {
			t.Fatalf("%s: want hidden=%t, got %+v, %v", id, wantHidden, p, err)
		}
	}
	save := func(id string, lon float64, dt time.Duration, baseHidden, wantHidden bool) {
		t.Helper()
		p := &model.Location{
			ID: id, Longitude: lon, Accuracy: 5, Date: "2026-12-01",
			Source: "android", RecordedAt: start.Add(dt), Hidden: baseHidden,
		}
		if err := repo.Save(ctx, p); err != nil || p.Hidden != wantHidden {
			t.Fatalf("save %s: want hidden=%t, got %+v, %v", id, wantHidden, p, err)
		}
		check(id, wantHidden)
	}

	save("before-rule", .04, -time.Minute, false, false)
	save("history", .04, time.Minute, false, false)
	exec(`INSERT INTO location_zone_blacklist (name, latitude, longitude, radius_m, mode, starts_at)
		VALUES ('Outside', 0, 0, location_distance_m(0,0,0,.01), 'outside', $1),
		       ('Inside', 0, .03, 500, 'inside', $1)`, start)
	check("before-rule", false)
	check("history", true)
	save("delayed-before-rule", .04, -time.Minute, false, false)
	save("boundary-is-inside", .01, time.Minute, false, false)
	save("inside-center", .03, 90*time.Second, false, true)
	save("overlap", .031, 90*time.Second, false, true)
	save("manual-before-zone", .05, time.Minute, true, true)
	save("manual-after-zone", .06, time.Minute, false, true)
	exec("UPDATE locations SET hidden=true WHERE id='manual-after-zone'")
	save("legacy-after-zone", .07, time.Minute, false, true)
	exec("INSERT INTO location_blacklist(latitude,longitude) VALUES (0,.07)")
	exec("UPDATE location_blacklist SET enabled=false WHERE longitude=.07")

	point, confirmation := blacklistTransactions(t, db, ctx)
	defer confirmation.Rollback(ctx)
	defer point.Rollback(ctx)
	if _, err := point.Exec(ctx, `INSERT INTO locations(id, latitude, longitude, date, recorded_at)
		VALUES ('concurrent-trip-point', 0, .04, '2026-12-01', $1)`, start.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := confirmation.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan error, 1)
	go func() {
		_, err := confirmation.Exec(ctx, `INSERT INTO location_zone_blacklist_exceptions(rule_id, starts_at, ends_at, note)
			SELECT id, $1, $2, 'Confirmed trip' FROM location_zone_blacklist WHERE name='Outside'`,
			start.Add(time.Minute), start.Add(2*time.Minute))
		confirmed <- err
	}()
	waitForBlacklistLock(t, db, pid)
	if err := point.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-confirmed; err != nil {
		t.Fatal(err)
	}
	if err := confirmation.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	check("concurrent-trip-point", false)
	check("history", false)
	check("overlap", true)
	check("manual-before-zone", true)
	check("manual-after-zone", true)
	check("legacy-after-zone", true)
	save("delayed-during-trip", .04, 90*time.Second, false, false)
	save("trip-end", .04, 2*time.Minute, false, true)
	visible, err := repo.ListByDate(ctx, "2026-12-01", false)
	if err != nil || len(visible) != 6 {
		t.Fatalf("expected six visible points during trip, got %d: %v", len(visible), err)
	}

	exec("UPDATE location_zone_blacklist_exceptions SET ends_at=$1", start.Add(3*time.Minute))
	check("trip-end", false)
	exec("DELETE FROM location_zone_blacklist_exceptions")
	check("history", true)
	check("delayed-during-trip", true)
	check("trip-end", true)

	exec("UPDATE locations SET longitude=0 WHERE id='trip-end'")
	check("trip-end", false)
	exec("UPDATE location_zone_blacklist SET enabled=false WHERE name='Outside'")
	check("history", false)
	check("inside-center", true)
	check("overlap", true)
	check("manual-before-zone", true)
	check("manual-after-zone", true)
	check("legacy-after-zone", true)
	exec("DELETE FROM location_zone_blacklist WHERE name='Inside'")
	check("overlap", false)
}

func TestZoneBlacklistDoesNotPromoteZonedOutlier(t *testing.T) {
	db := isolatedPostgres(t)
	ctx := context.Background()
	if err := migrate.Run(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	repo := repository.NewPostgres(db)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.Exec(ctx, `INSERT INTO location_zone_blacklist (name, latitude, longitude, radius_m, mode, starts_at)
		VALUES ('Outside', 0, 0, 1000, 'outside', $1)`, start); err != nil {
		t.Fatal(err)
	}
	visit := &model.Location{
		ID: "past-visit", Longitude: .5, Accuracy: 5, Date: "2026-12-01",
		Source: "android", RecordedAt: start,
	}
	if err := repo.Save(ctx, visit); err != nil || !visit.Hidden {
		t.Fatalf("save past visit: %+v, %v", visit, err)
	}
	for i, id := range []string{"support-1", "support-2", "reference"} {
		p := &model.Location{
			ID: id, Accuracy: 5, Date: "2026-12-01", Source: "android",
			RecordedAt: start.Add(time.Duration(60+i*30) * time.Second),
		}
		if err := repo.Save(ctx, p); err != nil || p.Hidden {
			t.Fatalf("save reference %s: %+v, %v", id, p, err)
		}
	}
	p := &model.Location{
		ID: "candidate", Longitude: .5, Accuracy: 5, Date: "2026-12-01", Source: "android",
		RecordedAt: start.Add(121 * time.Second), Hidden: true,
	}
	if err := repo.SaveOutlier(ctx, p, "reference", model.CorroboratedJump); err != nil {
		t.Fatal(err)
	}
	var observations, exactRules int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM location_outlier_observations),
		(SELECT count(*) FROM location_blacklist)`).Scan(&observations, &exactRules); err != nil {
		t.Fatal(err)
	}
	if observations != 0 || exactRules != 0 {
		t.Fatalf("zoned point produced %d observations and %d permanent rules", observations, exactRules)
	}

	if _, err := db.Exec(ctx, `INSERT INTO location_zone_blacklist_exceptions(rule_id, starts_at, ends_at)
		SELECT id, $1, $2 FROM location_zone_blacklist`, p.RecordedAt, p.RecordedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	p.ID = "candidate-during-exception"
	if err := repo.SaveOutlier(ctx, p, "reference", model.CorroboratedJump); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM location_outlier_observations),
		(SELECT count(*) FROM location_blacklist)`).Scan(&observations, &exactRules); err != nil {
		t.Fatal(err)
	}
	if observations != 1 || exactRules != 0 {
		t.Fatalf("zoned past visit failed to prevent a permanent rule: %d observations, %d rules", observations, exactRules)
	}
}
