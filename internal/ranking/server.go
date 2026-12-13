package ranking

import (
	"context"
	"sort"
	"strings"

	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const MaxCandidates = 100

// Service receives only ordering features. Filtering, permissions and writes belong to backend.
type Service struct{ pb.UnimplementedRankingServer }

func (Service) Ping(ctx context.Context, _ *pb.PingRequest) (*pb.PingResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	return &pb.PingResponse{Ready: true}, nil
}

func checkedSet(values []string) (map[string]struct{}, error) {
	if len(values) > 100 {
		return nil, status.Error(codes.InvalidArgument, "too many interests")
	}
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized == "" || len(normalized) > 128 {
			return nil, status.Error(codes.InvalidArgument, "invalid interest")
		}
		if _, exists := result[normalized]; exists {
			return nil, status.Error(codes.InvalidArgument, "duplicate interest")
		}
		result[normalized] = struct{}{}
	}
	return result, nil
}

// Rank uses shared unique interests descending, Jaccard ratio descending, then ID ascending.
// Compare exact fractions, avoiding floating-point tie/rounding errors.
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
		// If both unions are zero, both ratios are 0 and ID decides.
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
