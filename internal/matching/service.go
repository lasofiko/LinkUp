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

// NewFallbackDiscoveryService использует локальный MatchCandidates при сбое
// RPC ranking. При активном fallback отказ ranking не блокирует readiness.
func NewFallbackDiscoveryService(repo ProfileRepository, rank func(context.Context, domain.Profile, []domain.Profile) ([]domain.Profile, error)) *DiscoveryService {
	return &DiscoveryService{repo: repo, rank: rank, fallback: true}
}

func NewDiscoveryService(repo ProfileRepository) *DiscoveryService {
	return &DiscoveryService{repo: repo}
}

func (s *DiscoveryService) Recommend(ctx context.Context, userID int) ([]domain.Profile, error) {
	return s.RecommendFiltered(ctx, userID, nil)
}

func (s *DiscoveryService) RecommendFiltered(ctx context.Context, userID int, filter CandidateFilter) ([]domain.Profile, error) {
	target, err := s.repo.GetProfile(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch target profile: %w", err)
	}

	candidates, err := s.repo.ListProfiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch profiles: %w", err)
	}

	if filter != nil {
		candidates, err = filter(ctx, userID, candidates)
		if err != nil {
			return nil, err
		}
	}

	if s.rank != nil {
		result, err := s.rank(ctx, target, candidates)
		if err == nil {
			return result, nil
		}
		if !s.fallback || ctx.Err() != nil {
			return nil, err
		}
	}
	return MatchCandidates(target, candidates), nil
}
