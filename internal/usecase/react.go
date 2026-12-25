package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrReactionUnavailable = errors.New("reaction is unavailable")

type UserReader interface {
	GetByID(ctx context.Context, id int) (domain.User, error)
}

type ProfileReader interface {
	GetProfile(ctx context.Context, userID int) (domain.Profile, error)
}

type ReactService struct {
	users    UserReader
	profiles ProfileReader
	store    interaction.Commander
}

func NewReactService(users UserReader, profiles ProfileReader, store interaction.Commander) *ReactService {
	return &ReactService{users: users, profiles: profiles, store: store}
}

// React applies a directed like. A successful repeat returns the current state
// without saving. On every error the returned state is zero.
func (s *ReactService) React(ctx context.Context, fromUserID, toUserID int) (interaction.State, error) {
	if err := ctx.Err(); err != nil {
		return interaction.State{}, err
	}
	user, err := s.users.GetByID(ctx, fromUserID)
	if err != nil {
		return interaction.State{}, fmt.Errorf("get reacting user %d: %w", fromUserID, err)
	}
	candidate, err := s.users.GetByID(ctx, toUserID)
	if err != nil {
		return interaction.State{}, fmt.Errorf("get reaction candidate %d: %w", toUserID, err)
	}
	profile, err := s.profiles.GetProfile(ctx, candidate.ID)
	if err != nil {
		return interaction.State{}, fmt.Errorf("get reaction candidate profile %d: %w", candidate.ID, err)
	}
	pair, err := interaction.NewPair(user.ID, candidate.ID)
	if err != nil {
		return interaction.State{}, fmt.Errorf("create reaction pair: %w", err)
	}

	apply := func(state interaction.State) (interaction.State, bool, error) {
		if state.Blocked {
			return interaction.State{}, false, ErrPairBlocked
		}
		if state.Pair != (interaction.Pair{}) && state.Pair != pair {
			return interaction.State{}, false, fmt.Errorf("load reaction pair %v: %w", pair, interaction.ErrStatePair)
		}
		status := domain.CheckCandidateEligibility(user.ID, profile, state.HasLike(user.ID, candidate.ID))
		if status == domain.EligibilityUnavailable {
			return interaction.State{}, false, fmt.Errorf("reaction %d -> %d: %w", user.ID, candidate.ID, ErrReactionUnavailable)
		}
		return interaction.ApplyLike(state, user.ID, candidate.ID)
	}

	next, err := s.store.Update(ctx, pair, apply)
	if err != nil {
		return interaction.State{}, err
	}
	return next, nil
}

// checkedPair validates participants for commands that do not need a profile.
func checkedPair(ctx context.Context, users UserReader, actorID, targetID int, invalidID error) (interaction.Pair, error) {
	if err := ctx.Err(); err != nil {
		return interaction.Pair{}, err
	}
	if actorID <= 0 || targetID <= 0 {
		return interaction.Pair{}, invalidID
	}
	pair, err := interaction.NewPair(actorID, targetID)
	if err != nil {
		return interaction.Pair{}, err
	}
	if _, err := users.GetByID(ctx, actorID); err != nil {
		return interaction.Pair{}, fmt.Errorf("get actor: %w", err)
	}
	if _, err := users.GetByID(ctx, targetID); err != nil {
		return interaction.Pair{}, fmt.Errorf("get target: %w", err)
	}
	return pair, nil
}
