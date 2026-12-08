package repository_test

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	pb "location/gen/location/v1"
	"location/internal/geofence"
	"location/internal/migrate"
	"location/internal/model"
	"location/internal/repository"
	"location/migrations"
)

func TestHomeReviewDecisionKeepsOtherHidesAndReplaysEventTime(t *testing.T) {
	db := isolatedPostgres(t)
	if err := migrate.Run(t.Context(), db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	client, ctx := testGeofencesClient(t, db)
	store := &geofence.Store{Pool: db}
	repo := repository.NewPostgres(db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	at := func(seconds int) time.Time { return now.Add(time.Duration(seconds) * time.Second) }

	var ruleID int64
	err := db.QueryRow(ctx, `INSERT INTO public.location_zone_blacklist
		(name, latitude, longitude, radius_m, mode, starts_at)
		VALUES ('Synthetic home', 0, 0, 100, 'outside', $1) RETURNING id`, at(-3600)).Scan(&ruleID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO public.location_zone_blacklist
		(name, latitude, longitude, radius_m, mode, starts_at)
		VALUES ('Another zone', 0, .004, 15, 'inside', $1)`, at(-3600)); err != nil {
		t.Fatal(err)
	}

	save := func(id string, longitude float64, offset int, manuallyHidden, wantHidden bool) {
		t.Helper()
		timestamp := at(offset)
		p := &model.Location{ID: id, Longitude: longitude, Accuracy: 5, Hidden: manuallyHidden,
			Source: "ios", RecordedAt: timestamp, Date: timestamp.Format(time.DateOnly)}
		if err := repo.Save(ctx, p); err != nil || p.Hidden != wantHidden {
			t.Fatalf("save %s hidden=%v, want %v: %v", id, p.Hidden, wantHidden, err)
		}
	}
	visible := func(id string, want bool) {
		t.Helper()
		p, err := repo.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !p.Hidden != want {
			t.Fatalf("point %s visible=%v, want %v", id, !p.Hidden, want)
		}
	}

	save("before-activation", .003, -220, false, true)
	if _, err := db.Exec(ctx, "UPDATE public.location_zone_blacklist SET home_review_started_at=$1 WHERE id=$2", at(-180), ruleID); err != nil {
		t.Fatal(err)
	}
	save("inside-first", 0, -150, false, false)
	save("inside-anchor", 0, -115, false, false)
	save("suspect-first", .003, -90, false, false)
	save("suspect-other", .004, -70, false, true)
	save("suspect-manual", .005, -60, true, true)
	save("suspect-last", .006, -40, false, false)
	if err := store.ProcessHomeReviews(ctx, now); err != nil {
		t.Fatal(err)
	}
	list := &pb.ListHomeReviewEpisodesRequest{}
	if _, err := client.ListHomeReviewEpisodes(t.Context(), list); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated list: %v", err)
	}

	claim := &pb.ClaimHomeReviewNotificationRequest{}
	delivery, err := client.ClaimHomeReviewNotification(ctx, claim)
	if err != nil {
		t.Fatal(err)
	}
	e := delivery.GetEpisode()
	if e.GetDecision() != "pending" || e.GetRevision() != 1 ||
		!e.GetAnchorAt().AsTime().Equal(at(-115)) || !e.GetStartedAt().AsTime().Equal(at(-90)) ||
		!e.GetObservedThrough().AsTime().Equal(at(-40)) || len(e.GetPoints()) != 5 || delivery.GetLeaseToken() == "" {
		t.Fatalf("bad pending episode: %v", e)
	}
	if second, err := client.ClaimHomeReviewNotification(ctx, claim); err != nil || second.GetEpisode() != nil {
		t.Fatalf("leased review was claimed twice: %v %v", second, err)
	}
	completion := &pb.CompleteHomeReviewNotificationRequest{EpisodeId: e.Id, LeaseToken: delivery.LeaseToken, Success: true}
	if _, err := client.CompleteHomeReviewNotification(ctx, completion); err != nil {
		t.Fatal(err)
	}
	if next, err := client.ClaimHomeReviewNotification(ctx, claim); err != nil || next.GetEpisode() != nil {
		t.Fatalf("delivered review was claimed twice: %v %v", next, err)
	}

	save("late-before-first", .003, -105, false, false)
	visible("suspect-last", true)
	visible("before-activation", false)
	answer := &pb.UpdateHomeReviewEpisodeRequest{EpisodeId: e.Id, ExpectedRevision: 1, Decision: "home"}
	answered, err := client.UpdateHomeReviewEpisode(ctx, answer)
	if err != nil || answered.GetEpisode().GetRevision() != 2 || !answered.GetEpisode().GetDecidedThrough().AsTime().Equal(at(-40)) {
		t.Fatalf("confirm home: %v %v", answered, err)
	}
	visible("inside-anchor", true)
	visible("late-before-first", false)
	visible("suspect-first", false)
	visible("suspect-last", false)

	save("offline-within-answer", .003, -91, false, true)
	save("fresh-after-answer", .003, -30, false, false)
	if err := store.ProcessHomeReviews(ctx, now); err != nil {
		t.Fatal(err)
	}
	visible("fresh-after-answer", true)
	latest, err := client.GetHomeReviewEpisode(ctx, &pb.GetHomeReviewEpisodeRequest{EpisodeId: e.Id})
	if err != nil || !latest.GetEpisode().GetObservedThrough().AsTime().Equal(at(-30)) ||
		!latest.GetEpisode().GetDecidedThrough().AsTime().Equal(at(-40)) {
		t.Fatalf("future points were included in home answer: %v %v", latest, err)
	}
	retry, err := client.UpdateHomeReviewEpisode(ctx, answer)
	if err != nil || retry.GetEpisode().GetRevision() != 2 || !retry.GetEpisode().GetDecidedThrough().AsTime().Equal(at(-40)) {
		t.Fatalf("retry changed home answer coverage: %v %v", retry, err)
	}
	visible("fresh-after-answer", true)

	answer.Decision, answer.ExitAt = "away", timestamppb.New(at(-100))
	if _, err := client.UpdateHomeReviewEpisode(ctx, answer); status.Code(err) != codes.Aborted {
		t.Fatalf("stale revision accepted: %v", err)
	}
	answer.ExpectedRevision = 2
	if _, err := client.UpdateHomeReviewEpisode(ctx, answer); err != nil {
		t.Fatal(err)
	}
	visible("late-before-first", false)
	visible("suspect-first", true)
	visible("offline-within-answer", true)
	visible("suspect-other", false)
	visible("suspect-manual", false)
	visible("suspect-last", true)

	answer.ExpectedRevision, answer.Decision, answer.ExitAt = 3, "pending", nil
	if _, err := client.UpdateHomeReviewEpisode(ctx, answer); err != nil {
		t.Fatal(err)
	}
	visible("late-before-first", true)
	visible("suspect-other", false)
	visible("suspect-manual", false)
	visible("before-activation", false)
	var revisions int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM public.location_home_review_answers WHERE episode_id=$1", e.Id).Scan(&revisions); err != nil || revisions != 3 {
		t.Fatalf("answer audit = %d: %v", revisions, err)
	}

	save("inside-return-first", 0, 0, false, false)
	save("inside-return-confirm", 0, 40, false, false)
	save("suspect-second-episode", .003, 60, false, false)
	if err := store.ProcessHomeReviews(ctx, at(61)); err != nil {
		t.Fatal(err)
	}
	page, err := client.ListHomeReviewEpisodes(ctx, &pb.ListHomeReviewEpisodesRequest{Limit: 1})
	if err != nil || len(page.GetEpisodes()) != 1 || page.GetNextBeforeId() <= e.Id {
		t.Fatalf("new episode after return was not retained: %v %v", page, err)
	}
	old, err := client.ListHomeReviewEpisodes(ctx, &pb.ListHomeReviewEpisodesRequest{BeforeId: page.NextBeforeId, Limit: 1})
	if err != nil || len(old.GetEpisodes()) != 1 || old.Episodes[0].GetId() != e.Id || old.Episodes[0].GetDecision() != "pending" {
		t.Fatalf("older unanswered review missing: %v %v", old, err)
	}
	if _, err := db.Exec(ctx, "UPDATE public.location_zone_blacklist SET enabled=false WHERE id=$1", ruleID); err != nil {
		t.Fatal(err)
	}
	if next, err := client.ClaimHomeReviewNotification(ctx, claim); err != nil || next.GetEpisode() != nil {
		t.Fatalf("disabled rule still delivering: %v %v", next, err)
	}
}
