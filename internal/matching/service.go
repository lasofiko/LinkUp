package matching

import (
	"context"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
	"golang.org/x/sync/errgroup"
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
	var target domain.Profile
	var candidates []domain.Profile
	reads, readCtx := errgroup.WithContext(ctx)
	reads.Go(func() error {
		profile, err := s.repo.GetProfile(readCtx, userID)
		if err != nil {
			return fmt.Errorf("failed to fetch target profile: %w", err)
		}
		target = profile
		return nil
	})
	reads.Go(func() error {
		profiles, err := s.repo.ListProfiles(readCtx)
		if err != nil {
			return fmt.Errorf("failed to fetch profiles: %w", err)
		}
		candidates = profiles
		return nil
	})
	if err := reads.Wait(); err != nil {
		return nil, false, err
	}
	if filter != nil {
		filtered, err := filter(ctx, userID, candidates)
		if err != nil {
			return nil, false, err
		}
		candidates = filtered
	}
	if s.rank != nil {
		result, err := s.rank(ctx, target, candidates)
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if err == nil {
			return result, false, nil
		}
		// Old profiles may contain interests rejected by today's RPC limits.
		// Local ranking preserves their scores without sending unsupported data.
		if !s.fallback && !errors.Is(err, domain.ErrRankingProfileUnsupported) {
			return nil, false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return MatchCandidates(target, candidates), true, nil
}
