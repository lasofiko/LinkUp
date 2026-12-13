package usecase

import (
	"context"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
)

type PairCandidateSource interface {
	Recommend(ctx context.Context, userID int) ([]domain.Profile, error)
}

type PairDiscoveryService struct {
	candidates PairCandidateSource
	pairs      interaction.Reader
}

func NewPairDiscoveryService(candidates PairCandidateSource, pairs interaction.Reader) *PairDiscoveryService {
	return &PairDiscoveryService{candidates: candidates, pairs: pairs}
}
func (s *PairDiscoveryService) Discover(ctx context.Context, userID int) ([]domain.Profile, error) {
	profiles, _, err := s.DiscoverWithFallback(ctx, userID)
	return profiles, err
}

// DiscoverWithFallback carries ranking provenance through pair filtering.
func (s *PairDiscoveryService) DiscoverWithFallback(ctx context.Context, userID int) ([]domain.Profile, bool, error) {
	var candidates []domain.Profile
	var fallback bool
	var err error
	if source, ok := s.candidates.(interface {
		RecommendWithFallback(context.Context, int) ([]domain.Profile, bool, error)
	}); ok {
		candidates, fallback, err = source.RecommendWithFallback(ctx, userID)
	} else {
		candidates, err = s.candidates.Recommend(ctx, userID)
	}
	if err != nil {
		return nil, false, fmt.Errorf("get pair discovery candidates: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	profiles, err := FilterPairCandidates(ctx, userID, candidates, s.pairs)
	if err != nil {
		return nil, false, err
	}
	return profiles, fallback, nil
}

func FilterPairCandidates(ctx context.Context, userID int, candidates []domain.Profile, pairs interaction.Reader) ([]domain.Profile, error) {
	result := make([]domain.Profile, 0, len(candidates))
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if candidate.UserID == userID || !candidate.Available {
			continue
		}
		pair, err := interaction.NewPair(userID, candidate.UserID)
		if err != nil {
			return nil, fmt.Errorf("create discovery pair: %w", err)
		}
		state, found, err := pairs.Load(ctx, pair)
		if err != nil {
			return nil, fmt.Errorf("load discovery pair %v: %w", pair, err)
		}
		if found {
			if state.Pair != pair {
				return nil, fmt.Errorf("load discovery pair %v: %w", pair, interaction.ErrStatePair)
			}
			if state.Blocked || state.HasLike(userID, candidate.UserID) || state.IsMutual() {
				continue
			}
		}
		result = append(result, candidate)
	}
	return matching.FilterRestrictedCandidates(userID, result, nil, nil), nil
}
