package repository_test

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	pb "location/gen/location/v1"
	"location/internal/migrate"
	"location/internal/model"
	"location/internal/repository"
	"location/migrations"
)

func TestZoneBlacklistGRPC(t *testing.T) {
	db := isolatedPostgres(t)
	if err := migrate.Run(t.Context(), db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	client, ctx := testGeofencesClient(t, db)
	request := &pb.SaveZoneBlacklistRuleRequest{
		RequestId: uuid.NewString(),
		Rule: &pb.ZoneBlacklistRule{
			Name: "  Synthetic city  ", RadiusM: 15000, Mode: "outside", Enabled: true,
			StartsAt: timestamppb.New(time.Unix(0, 0)),
		},
	}
	if _, err := client.SaveZoneBlacklistRule(t.Context(), request); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated save: %v", err)
	}
	request.Rule.Latitude = math.NaN()
	if _, err := client.SaveZoneBlacklistRule(ctx, request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid geometry: %v", err)
	}
	request.Rule.Latitude = 0
	first, err := client.SaveZoneBlacklistRule(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	rule := first.GetRule()
	start := rule.GetStartsAt().AsTime()
	if rule.GetId() <= 0 || rule.GetName() != "Synthetic city" || !start.After(time.Unix(0, 0)) {
		t.Fatalf("saved rule: %v", rule)
	}
	again, err := client.SaveZoneBlacklistRule(ctx, request)
	if err != nil || again.GetRule().GetId() != rule.GetId() || !again.GetRule().GetStartsAt().AsTime().Equal(start) {
		t.Fatalf("retry changed rule: %v %v", again, err)
	}
	request.Rule.RadiusM = 12000
	if _, err := client.SaveZoneBlacklistRule(ctx, request); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("reuse with different rule: %v", err)
	}

	repo := repository.NewPostgres(db)
	save := func(lon float64, offset time.Duration, wantHidden bool) string {
		t.Helper()
		at := start.Add(offset)
		point := &model.Location{
			ID: uuid.NewString(), Latitude: 0, Longitude: lon, Accuracy: 5,
			Source: "ios", RecordedAt: at, Date: at.Format(time.DateOnly),
		}
		if err := repo.Save(ctx, point); err != nil || point.Hidden != wantHidden {
			t.Fatalf("point hidden=%v, want %v: %v", point.Hidden, wantHidden, err)
		}
		return point.ID
	}
	assertVisible := func(id string) {
		t.Helper()
		point, err := repo.Get(ctx, id)
		if err != nil || point.Hidden {
			t.Fatalf("point %s not restored: %v %v", id, point, err)
		}
	}
	save(.1, time.Minute, false)
	save(.5, -time.Microsecond, false)
	tripPoint := save(.5, time.Minute, true)
	afterTripPoint := save(.5, 2*time.Minute, true)
	exception := &pb.AddZoneBlacklistExceptionRequest{
		RuleId: rule.GetId(), RequestId: uuid.NewString(),
		StartsAt: timestamppb.New(start.Add(time.Minute)),
		EndsAt:   timestamppb.New(start.Add(2 * time.Minute)),
	}
	if _, err := client.AddZoneBlacklistException(t.Context(), exception); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated exception: %v", err)
	}
	for range 2 {
		if _, err := client.AddZoneBlacklistException(ctx, exception); err != nil {
			t.Fatalf("save or retry exception: %v", err)
		}
	}
	exception.EndsAt = timestamppb.New(start.Add(3 * time.Minute))
	if _, err := client.AddZoneBlacklistException(ctx, exception); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("reuse with different exception: %v", err)
	}
	assertVisible(tripPoint)
	save(.5, 90*time.Second, false)
	save(.5, 2*time.Minute, true)

	rule.Enabled = false
	disabled, err := client.SaveZoneBlacklistRule(ctx, &pb.SaveZoneBlacklistRuleRequest{Rule: rule})
	if err != nil || disabled.GetRule().GetEnabled() || !disabled.GetRule().GetStartsAt().AsTime().Equal(start) {
		t.Fatalf("disable rule: %v %v", disabled, err)
	}
	assertVisible(afterTripPoint)
	list, err := client.ListZoneBlacklist(ctx, &pb.ListZoneBlacklistRequest{})
	if err != nil || len(list.GetRules()) != 1 || list.GetRules()[0].GetEnabled() {
		t.Fatalf("list disabled rule: %v %v", list, err)
	}
}
