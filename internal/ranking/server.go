package ranking

import (
	"context"
	"sort"
	"strings"

	"github.com/lasofiko/LinkUp/internal/domain"
	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	MaxCandidates   = 100
	MaxMessageBytes = 64 << 10
)

type Service struct{ pb.UnimplementedRankingServer }

func (Service) Ping(ctx context.Context, _ *pb.PingRequest) (*pb.PingResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &pb.PingResponse{Ready: true}, nil
}

func checkedSet(values []string) (map[string]struct{}, error) {
	if len(values) > domain.MaxProfileInterests {
		return nil, status.Error(codes.InvalidArgument, "too many interests")
	}
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "" || len(normalized) > domain.MaxInterestBytes {
			return nil, status.Error(codes.InvalidArgument, "invalid interest")
		}
		if _, exists := result[normalized]; exists {
			return nil, status.Error(codes.InvalidArgument, "duplicate interest")
		}
		result[normalized] = struct{}{}
	}
	return result, nil
}

func (Service) Rank(ctx context.Context, req *pb.RankRequest) (*pb.RankResponse, error) {
	if req == nil || len(req.GetCandidates()) > MaxCandidates {
		return nil, status.Error(codes.InvalidArgument, "invalid candidate batch size")
	}
	target, err := checkedSet(req.GetTargetInterests())
	if err != nil {
		return nil, err
	}
	type scored struct {
		id            int64
		shared, union int
	}
	ranked := make([]scored, 0, len(req.GetCandidates()))
	seen := make(map[int64]struct{}, len(req.GetCandidates()))
	for _, item := range req.GetCandidates() {
		if err := ctx.Err(); err != nil {
			return nil, status.FromContextError(err).Err()
		}
		if item == nil || item.GetUserId() <= 0 {
			return nil, status.Error(codes.InvalidArgument, "invalid candidate ID")
		}
		if _, ok := seen[item.GetUserId()]; ok {
			return nil, status.Error(codes.InvalidArgument, "duplicate candidate ID")
		}
		seen[item.GetUserId()] = struct{}{}
		interests, err := checkedSet(item.GetInterests())
		if err != nil {
			return nil, err
		}
		shared := 0
		for interest := range interests {
			if _, ok := target[interest]; ok {
				shared++
			}
		}
		ranked = append(ranked, scored{id: item.GetUserId(), shared: shared, union: len(target) + len(interests) - shared})
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.shared != b.shared {
			return a.shared > b.shared
		}
		if a.union > 0 && b.union > 0 && a.shared*b.union != b.shared*a.union {
			return a.shared*b.union > b.shared*a.union
		}
		return a.id < b.id
	})
	ids := make([]int64, len(ranked))
	for i, item := range ranked {
		ids[i] = item.id
	}
	return &pb.RankResponse{UserIds: ids}, nil
}
