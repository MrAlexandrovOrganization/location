package geofence

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	pb "location/gen/location/v1"
)

func (s *Server) ListZoneBlacklist(ctx context.Context, _ *pb.ListZoneBlacklistRequest) (*pb.ListZoneBlacklistResponse, error) {
	rules, err := s.Store.zoneBlacklist(ctx)
	if err != nil {
		return nil, publicError(err)
	}
	return &pb.ListZoneBlacklistResponse{Rules: rules}, nil
}

func (s *Server) SaveZoneBlacklistRule(ctx context.Context, r *pb.SaveZoneBlacklistRuleRequest) (*pb.SaveZoneBlacklistRuleResponse, error) {
	rule := r.GetRule()
	name := strings.TrimSpace(rule.GetName())
	if !validZoneBlacklistRule(rule, name) {
		return nil, status.Error(codes.InvalidArgument, "invalid zone blacklist rule")
	}
	var requestID string
	if rule.Id == 0 {
		id, err := uuid.Parse(r.GetRequestId())
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "request id required")
		}
		requestID = id.String()
	}
	saved, err := s.Store.saveZoneBlacklistRule(ctx, rule, name, requestID)
	if err != nil {
		return nil, publicError(err)
	}
	return &pb.SaveZoneBlacklistRuleResponse{Rule: saved}, nil
}

func validZoneBlacklistRule(rule *pb.ZoneBlacklistRule, name string) bool {
	if rule == nil || rule.Id < 0 || !utf8.ValidString(name) || name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\x00\r\n") {
		return false
	}
	return (rule.Mode == "inside" || rule.Mode == "outside") &&
		math.Abs(rule.Latitude) <= 90 && math.Abs(rule.Longitude) <= 180 &&
		rule.RadiusM > 0 && rule.RadiusM <= 100000
}

func (s *Server) AddZoneBlacklistException(ctx context.Context, r *pb.AddZoneBlacklistExceptionRequest) (*pb.AddZoneBlacklistExceptionResponse, error) {
	requestID, err := uuid.Parse(r.GetRequestId())
	if err != nil || r.GetRuleId() <= 0 || r.GetStartsAt().CheckValid() != nil || r.GetEndsAt().CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid zone blacklist exception")
	}
	startsAt := r.StartsAt.AsTime().Truncate(time.Microsecond)
	endsAt := r.EndsAt.AsTime().Truncate(time.Microsecond)
	if !startsAt.Before(endsAt) {
		return nil, status.Error(codes.InvalidArgument, "exception end must follow start")
	}
	if err := s.Store.addZoneBlacklistException(ctx, requestID.String(), r.RuleId, startsAt, endsAt); err != nil {
		return nil, publicError(err)
	}
	return &pb.AddZoneBlacklistExceptionResponse{}, nil
}

func (s *Store) saveZoneBlacklistRule(ctx context.Context, rule *pb.ZoneBlacklistRule, name, requestID string) (*pb.ZoneBlacklistRule, error) {
	queryName := "zone_blacklist_update"
	var key any = rule.Id
	if rule.Id == 0 {
		queryName, key = "zone_blacklist_create", requestID
	}
	row := s.Pool.QueryRow(ctx, query(queryName), key, name, rule.Latitude, rule.Longitude, rule.RadiusM, rule.Mode, rule.Enabled)
	saved, err := scanZoneBlacklistRule(row)
	if errors.Is(err, pgx.ErrNoRows) {
		if rule.Id == 0 {
			return nil, status.Error(codes.AlreadyExists, "request id already used")
		}
		return nil, status.Error(codes.NotFound, "zone blacklist rule not found")
	}
	return saved, err
}

func (s *Store) addZoneBlacklistException(ctx context.Context, requestID string, ruleID int64, startsAt, endsAt time.Time) error {
	tag, err := s.Pool.Exec(ctx, query("zone_blacklist_exception_add"), requestID, ruleID, startsAt, endsAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return status.Error(codes.NotFound, "zone blacklist rule not found")
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return status.Error(codes.AlreadyExists, "request id already used")
	}
	return nil
}

func (s *Store) zoneBlacklist(ctx context.Context) ([]*pb.ZoneBlacklistRule, error) {
	rows, err := s.Pool.Query(ctx, query("zone_blacklist"))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*pb.ZoneBlacklistRule, error) {
		return scanZoneBlacklistRule(row)
	})
}

func scanZoneBlacklistRule(row pgx.Row) (*pb.ZoneBlacklistRule, error) {
	rule := new(pb.ZoneBlacklistRule)
	var startsAt time.Time
	if err := row.Scan(&rule.Id, &rule.Name, &rule.Latitude, &rule.Longitude, &rule.RadiusM, &rule.Mode, &rule.Enabled, &startsAt); err != nil {
		return nil, err
	}
	rule.StartsAt = timestamppb.New(startsAt)
	return rule, nil
}
