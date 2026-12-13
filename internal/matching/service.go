package matching

import (
	"context"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
)

type ProfileRepository interface {
	GetProfile(ctx context.Context, userID int) (domain.Profile, error)
	ListProfiles(ctx context.Context) ([]domain.Profile, error)
}

type DiscoveryService struct {
	repo     ProfileRepository
	rank     func(context.Context, domain.Profile, []domain.Profile) ([]domain.Profile, error)
	fallback bool
}

func NewRPCDiscoveryService(repo ProfileRepository, rank func(context.Context, domain.Profile, []domain.Profile) ([]domain.Profile, error)) *DiscoveryService {
	return &DiscoveryService{repo: repo, rank: rank}
}
func NewFallbackDiscoveryService(repo ProfileRepository, rank func(context.Context, domain.Profile, []domain.Profile) ([]domain.Profile, error)) *DiscoveryService {
	return &DiscoveryService{repo: repo, rank: rank, fallback: true}
}
func NewDiscoveryService(repo ProfileRepository) *DiscoveryService {
	return &DiscoveryService{repo: repo}
}

func (s *DiscoveryService) Recommend(ctx context.Context, userID int) ([]domain.Profile, error) {
	result, _, err := s.RecommendWithFallback(ctx, userID)
	return result, err
}

// RecommendWithFallback reports whether local ranking was used. Canceled parent
// requests always return an error rather than being hidden as a successful fallback.
func (s *DiscoveryService) RecommendWithFallback(ctx context.Context, userID int) ([]domain.Profile, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	target, err := s.repo.GetProfile(ctx, userID)
	if err != nil {
		return nil, false, fmt.Errorf("failed to fetch target profile: %w", err)
	}
	candidates, err := s.repo.ListProfiles(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("failed to fetch profiles: %w", err)
	}
	if s.rank != nil {
		result, err := s.rank(ctx, target, candidates)
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if err == nil {
			return result, false, nil
		}
		if !s.fallback {
			return nil, false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return MatchCandidates(target, candidates), true, nil
}
