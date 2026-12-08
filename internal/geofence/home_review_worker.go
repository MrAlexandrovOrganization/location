package geofence

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	homeReviewConfirmation = 30 * time.Second
	homeReviewSpan         = 10 * time.Minute
)

type homeReviewState struct {
	lastAt, insideSince, anchorAt *time.Time
	episodeID                     *int64
	startedAt                     *time.Time
}

type homeReviewRule struct {
	id                          int64
	latitude, longitude, radius float64
	startsAt                    time.Time
}

type homeReviewFix struct {
	Fix
	trustedInside bool
}

// ProcessHomeReviews has its own queue and transaction. A failure here leaves
// ordinary geofence evaluation and its queue independent.
func (s *Store) ProcessHomeReviews(ctx context.Context, now time.Time) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, query("lock")); err != nil {
		return err
	}

	var rule homeReviewRule
	var state homeReviewState
	err = tx.QueryRow(ctx, query("home_review_rule")).Scan(
		&rule.id, &rule.latitude, &rule.longitude, &rule.radius, &rule.startsAt,
		&state.lastAt, &state.insideSince, &state.anchorAt, &state.episodeID, &state.startedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		// Inactive rule: retain no observations for later activation.
		if _, err := tx.Exec(ctx, query("home_review_pending_clear")); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}

	earliest := now.Add(-Freshness)
	if earliest.Before(rule.startsAt) {
		earliest = rule.startsAt
	}
	if _, err := tx.Exec(ctx, query("home_review_pending_prune"), earliest, now.Add(30*time.Second)); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, query("home_review_pending"), earliest, now)
	if err != nil {
		return err
	}
	fixes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (homeReviewFix, error) {
		var f homeReviewFix
		err := row.Scan(&f.ID, &f.Latitude, &f.Longitude, &f.Accuracy, &f.At, &f.trustedInside)
		return f, err
	})
	if err != nil {
		return err
	}
	if len(fixes) == 0 {
		return tx.Commit(ctx)
	}

	ids := make([]string, 0, len(fixes))
	lastAt := state.lastAt
	for _, f := range fixes {
		ids = append(ids, f.ID)
		if err := state.observe(ctx, tx, rule, f); err != nil {
			return err
		}
	}
	if state.lastAt != lastAt {
		_, err = tx.Exec(ctx, query("home_review_state_save"), rule.id, state.lastAt, state.insideSince,
			state.anchorAt, state.episodeID)
		if err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, query("home_review_pending_done"), ids); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *homeReviewState) observe(ctx context.Context, tx pgx.Tx, rule homeReviewRule, f homeReviewFix) error {
	at := f.At
	if (s.lastAt != nil && !at.After(*s.lastAt)) ||
		math.IsNaN(f.Latitude) || math.IsNaN(f.Longitude) || math.Abs(f.Latitude) > 90 || math.Abs(f.Longitude) > 180 {
		return nil
	}
	if (s.lastAt != nil && at.Sub(*s.lastAt) > StateGap) ||
		(s.startedAt != nil && at.Sub(*s.startedAt) > homeReviewSpan) {
		*s = homeReviewState{}
	}
	s.lastAt = &at
	d := distance(rule.latitude, rule.longitude, f.Latitude, f.Longitude)
	if f.trustedInside && d+f.Accuracy <= rule.radius {
		if s.episodeID == nil && s.anchorAt != nil && at.Sub(*s.anchorAt) <= StateGap {
			s.anchorAt = &at
			return nil
		}
		if s.insideSince == nil {
			s.insideSince = &at
		}
		if at.Sub(*s.insideSince) >= homeReviewConfirmation {
			// A confirmed return ends this episode and re-arms detection.
			*s = homeReviewState{lastAt: &at, anchorAt: &at}
		}
		return nil
	}

	s.insideSince = nil
	if d-f.Accuracy < rule.radius+math.Max(50, rule.radius*0.25) {
		return nil
	}
	if s.episodeID != nil {
		if _, err := tx.Exec(ctx, query("home_review_extend"), s.episodeID, at); err != nil {
			return err
		}
		return nil
	}
	if s.anchorAt == nil || at.Sub(*s.anchorAt) > StateGap {
		return nil
	}

	var id int64
	err := tx.QueryRow(ctx, query("home_review_create"), rule.id, s.anchorAt, at).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// A late scan after a configuration change can overlap settled history.
		s.anchorAt = nil
		return nil
	}
	if err != nil {
		return err
	}
	s.episodeID, s.startedAt = &id, &at
	return nil
}
