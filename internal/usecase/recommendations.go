package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
	"golang.org/x/sync/errgroup"
)

const (
	MaxRecommendationWindow = 100

	RecommendationModeBatch      = "batch"
	RecommendationModeSequential = "sequential"
	RecommendationModeWorkers    = "workers"

	DefaultRecommendationWorkers = 4
	MaxRecommendationWorkers     = 64
)

type RecommendationProfileSource interface {
	GetProfile(ctx context.Context, userID int) (domain.Profile, error)
	ListProfileIDs(ctx context.Context, limit int) ([]int, error)
	ListProfilesByIDs(ctx context.Context, ids []int) ([]domain.Profile, error)
}

type RecommendationRanker func(ctx context.Context, target domain.Profile, candidates []domain.Profile) ([]domain.Profile, error)

type RecommendationService struct {
	profiles RecommendationProfileSource
	pairs    interaction.Reader
	rank     RecommendationRanker
	fallback bool
	mode     string
	workers  int
}

func NewRecommendationService(
	profiles RecommendationProfileSource,
	pairs interaction.Reader,
	rank RecommendationRanker,
	fallback bool,
	mode string,
	workers int,
) *RecommendationService {
	if mode == "" {
		mode = RecommendationModeBatch
	}
	if workers < 1 {
		workers = DefaultRecommendationWorkers
	}
	if workers > MaxRecommendationWorkers {
		workers = MaxRecommendationWorkers
	}
	return &RecommendationService{
		profiles: profiles,
		pairs:    pairs,
		rank:     rank,
		fallback: fallback,
		mode:     mode,
		workers:  workers,
	}
}

func (s *RecommendationService) Recommend(ctx context.Context, userID int) ([]domain.Profile, error) {
	result, _, err := s.RecommendWithFallback(ctx, userID)
	return result, err
}

func (s *RecommendationService) RecommendWithFallback(ctx context.Context, userID int) ([]domain.Profile, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	target, err := s.profiles.GetProfile(ctx, userID)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, fmt.Errorf("failed to fetch target profile: %w", err)
	}

	ids, err := s.profiles.ListProfileIDs(ctx, MaxRecommendationWindow)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, fmt.Errorf("failed to fetch recommendation window: %w", err)
	}
	if len(ids) > MaxRecommendationWindow {
		ids = ids[:MaxRecommendationWindow]
	}

	candidates, err := s.loadCandidates(ctx, ids)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, err
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	if len(candidates) > 0 {
		filtered, err := FilterPairCandidates(ctx, userID, candidates, s.pairs)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, false, ctxErr
			}
			return nil, false, err
		}
		candidates = filtered
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	target.Interests = matching.UniqueInterests(target.Interests)
	candidates = uniqueFeatureCandidates(candidates)

	if s.rank != nil {
		result, err := s.rank(ctx, target, candidates)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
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
	return matching.MatchCandidates(target, candidates), true, nil
}

func (s *RecommendationService) loadCandidates(ctx context.Context, ids []int) ([]domain.Profile, error) {
	if len(ids) == 0 {
		return []domain.Profile{}, nil
	}
	switch s.mode {
	case RecommendationModeBatch:
		profiles, err := s.profiles.ListProfilesByIDs(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("batch read recommendation candidates: %w", err)
		}
		return profiles, nil

	case RecommendationModeSequential:
		result := make([]domain.Profile, 0, len(ids))
		for _, id := range ids {
			profile, found, err := s.readCandidate(ctx, id)
			if err != nil {
				return nil, err
			}
			if found {
				result = append(result, profile)
			}
		}
		return result, nil

	case RecommendationModeWorkers:
		results := make([]domain.Profile, len(ids))
		found := make([]bool, len(ids))
		group, groupCtx := errgroup.WithContext(ctx)
		group.SetLimit(s.workers)
		for i := range ids {
			i := i
			if err := groupCtx.Err(); err != nil {
				break
			}
			group.Go(func() error {
				profile, ok, err := s.readCandidate(groupCtx, ids[i])
				if err != nil {
					return err
				}
				if ok {
					results[i] = profile
					found[i] = true
				}
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out := make([]domain.Profile, 0, len(ids))
		for i, ok := range found {
			if ok {
				out = append(out, results[i])
			}
		}
		return out, nil

	default:
		return nil, fmt.Errorf("unknown recommendation mode %q", s.mode)
	}
}

func (s *RecommendationService) readCandidate(ctx context.Context, userID int) (domain.Profile, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Profile{}, false, err
	}
	profile, err := s.profiles.GetProfile(ctx, userID)
	if errors.Is(err, domain.ErrProfileNotFound) {
		return domain.Profile{}, false, nil
	}
	if err != nil {
		return domain.Profile{}, false, fmt.Errorf("get recommendation candidate %d: %w", userID, err)
	}
	return profile, true, nil
}

func uniqueFeatureCandidates(candidates []domain.Profile) []domain.Profile {
	result := make([]domain.Profile, len(candidates))
	for i, candidate := range candidates {
		candidate.Interests = matching.UniqueInterests(candidate.Interests)
		result[i] = candidate
	}
	return result
}
