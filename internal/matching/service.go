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

type CandidateFilter func(context.Context, int, []domain.Profile) ([]domain.Profile, error)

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

func (s *DiscoveryService) RecommendWithFallback(ctx context.Context, userID int) ([]domain.Profile, bool, error) {
	return s.RecommendFiltered(ctx, userID, nil)
}

func (s *DiscoveryService) RecommendFiltered(ctx context.Context, userID int, filter CandidateFilter) ([]domain.Profile, bool, error) {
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
	if filter != nil {
		candidates, err = filter(ctx, userID, candidates)
		if err != nil {
			return nil, false, err
		}
	}
	if s.rank != nil {
		result, err := s.rank(ctx, target, candidates)
		if err := ctx.Err(); err != nil {
			return nil, false, err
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
