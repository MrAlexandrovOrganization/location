package geofence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	pb "location/gen/location/v1"
)

type homeReviewEpisode struct {
	id, revision                   int64
	ruleID                         *int64
	anchorAt, startedAt, throughAt time.Time
	decision                       string
	exitAt                         *time.Time
	decidedThrough                 *time.Time
	latitude, longitude, radiusM   float64
}

func readHomeReviewEpisode(row pgx.Row) (homeReviewEpisode, error) {
	var e homeReviewEpisode
	err := row.Scan(&e.id, &e.ruleID, &e.anchorAt, &e.startedAt, &e.throughAt, &e.decision,
		&e.exitAt, &e.latitude, &e.longitude, &e.radiusM, &e.revision, &e.decidedThrough)
	return e, err
}

func (e homeReviewEpisode) message() *pb.HomeReviewEpisode {
	out := &pb.HomeReviewEpisode{
		Id: e.id, Revision: e.revision, Decision: e.decision,
		AnchorAt: timestamppb.New(e.anchorAt), StartedAt: timestamppb.New(e.startedAt),
		ObservedThrough: timestamppb.New(e.throughAt),
		HomeLatitude:    e.latitude, HomeLongitude: e.longitude, HomeRadiusM: e.radiusM,
	}
	if e.exitAt != nil {
		out.ExitAt = timestamppb.New(*e.exitAt)
	}
	if e.decidedThrough != nil {
		out.DecidedThrough = timestamppb.New(*e.decidedThrough)
	}
	return out
}

type homeReviewReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func (e homeReviewEpisode) withPoints(ctx context.Context, db homeReviewReader) (*pb.HomeReviewEpisode, error) {
	rows, err := db.Query(ctx, query("home_review_points"), e.anchorAt, e.throughAt)
	if err != nil {
		return nil, err
	}
	points, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*pb.HomeReviewPoint, error) {
		p := new(pb.HomeReviewPoint)
		var at time.Time
		err := row.Scan(&p.Latitude, &p.Longitude, &at)
		p.RecordedAt = timestamppb.New(at)
		return p, err
	})
	if err != nil {
		return nil, err
	}
	out := e.message()
	out.Points = points
	return out, nil
}

func (s *Server) ListHomeReviewEpisodes(ctx context.Context, r *pb.ListHomeReviewEpisodesRequest) (*pb.ListHomeReviewEpisodesResponse, error) {
	limit := r.GetLimit()
	if limit == 0 {
		limit = 10
	}
	if limit < 1 || limit > 50 || r.GetBeforeId() < 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid episode page")
	}
	rows, err := s.Store.Pool.Query(ctx, query("home_review_list"), r.GetBeforeId(), limit+1)
	if err != nil {
		return nil, publicError(err)
	}
	episodes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*pb.HomeReviewEpisode, error) {
		e, err := readHomeReviewEpisode(row)
		return e.message(), err
	})
	if err != nil {
		return nil, publicError(err)
	}
	out := &pb.ListHomeReviewEpisodesResponse{Episodes: episodes}
	if len(episodes) > int(limit) {
		out.Episodes = episodes[:limit]
		out.NextBeforeId = episodes[limit-1].GetId()
	}
	return out, nil
}

func (s *Server) GetHomeReviewEpisode(ctx context.Context, r *pb.GetHomeReviewEpisodeRequest) (*pb.GetHomeReviewEpisodeResponse, error) {
	if r.GetEpisodeId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid episode id")
	}
	e, err := readHomeReviewEpisode(s.Store.Pool.QueryRow(ctx, query("home_review_get"), r.GetEpisodeId()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "episode not found")
	}
	if err != nil {
		return nil, publicError(err)
	}
	out, err := e.withPoints(ctx, s.Store.Pool)
	return &pb.GetHomeReviewEpisodeResponse{Episode: out}, publicError(err)
}

func (s *Server) UpdateHomeReviewEpisode(ctx context.Context, r *pb.UpdateHomeReviewEpisodeRequest) (*pb.UpdateHomeReviewEpisodeResponse, error) {
	decision := r.GetDecision()
	if r.GetEpisodeId() <= 0 || r.GetExpectedRevision() <= 0 ||
		(decision != "pending" && decision != "home" && decision != "away") {
		return nil, status.Error(codes.InvalidArgument, "invalid review answer")
	}
	exit := r.GetExitAt()
	if exit != nil && (decision != "away" || exit.CheckValid() != nil) {
		return nil, status.Error(codes.InvalidArgument, "invalid exit time")
	}
	e, err := s.Store.answerHomeReview(ctx, r.GetEpisodeId(), r.GetExpectedRevision(), decision, exit)
	return &pb.UpdateHomeReviewEpisodeResponse{Episode: e}, publicError(err)
}

func (s *Store) answerHomeReview(ctx context.Context, id, revision int64, decision string, exit *timestamppb.Timestamp) (*pb.HomeReviewEpisode, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, query("lock")); err != nil {
		return nil, err
	}

	e, err := readHomeReviewEpisode(tx.QueryRow(ctx, query("home_review_get"), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "episode not found")
	}
	if err != nil {
		return nil, err
	}
	var exitAt *time.Time
	if decision == "away" {
		at := e.startedAt
		if exit != nil {
			at = exit.AsTime().Truncate(time.Microsecond)
		}
		if at.Before(e.anchorAt) || at.After(e.throughAt) {
			return nil, status.Error(codes.InvalidArgument, "exit time is outside the episode")
		}
		exitAt = &at
	}
	if e.decision == decision && sameReviewTime(e.exitAt, exitAt) &&
		(e.revision != revision || e.decidedThrough == nil || e.decidedThrough.Equal(e.throughAt)) {
		return e.message(), tx.Commit(ctx)
	}
	if e.revision != revision {
		return nil, status.Error(codes.Aborted, "episode has a newer answer")
	}
	err = tx.QueryRow(ctx, query("home_review_answer"), id, decision, exitAt, revision).Scan(&e.revision, &e.decidedThrough)
	if err != nil {
		return nil, err
	}
	if e.ruleID != nil {
		_, err = tx.Exec(ctx, query("home_review_refresh"), e.ruleID, e.anchorAt, e.throughAt)
		if err != nil {
			return nil, err
		}
	}
	e.decision, e.exitAt = decision, exitAt
	return e.message(), tx.Commit(ctx)
}

func sameReviewTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (s *Server) ClaimHomeReviewNotification(ctx context.Context, _ *pb.ClaimHomeReviewNotificationRequest) (*pb.ClaimHomeReviewNotificationResponse, error) {
	tx, err := s.Store.Pool.Begin(ctx)
	if err != nil {
		return nil, publicError(err)
	}
	defer tx.Rollback(ctx)
	token := uuid.NewString()
	e, err := readHomeReviewEpisode(tx.QueryRow(ctx, query("home_review_claim"), token))
	if errors.Is(err, pgx.ErrNoRows) {
		return &pb.ClaimHomeReviewNotificationResponse{}, nil
	}
	if err != nil {
		return nil, publicError(err)
	}
	episode, err := e.withPoints(ctx, tx)
	if err != nil {
		return nil, publicError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, publicError(err)
	}
	return &pb.ClaimHomeReviewNotificationResponse{Episode: episode, LeaseToken: token}, nil
}

func (s *Server) CompleteHomeReviewNotification(ctx context.Context, r *pb.CompleteHomeReviewNotificationRequest) (*pb.CompleteHomeReviewNotificationResponse, error) {
	token, err := uuid.Parse(r.GetLeaseToken())
	if r.GetEpisodeId() <= 0 || err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid notification lease")
	}
	// A repeated completion or a lease superseded by another claim is a no-op.
	_, err = s.Store.Pool.Exec(ctx, query("home_review_complete"), r.GetEpisodeId(), token.String(), r.GetSuccess())
	return &pb.CompleteHomeReviewNotificationResponse{}, publicError(err)
}
