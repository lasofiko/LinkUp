package usecase

import (
	"context"
	"errors"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrInvalidUnlikeID = errors.New("invalid unlike user id")

// UnlikeService removes only the actor's like. It preserves any block
// and the other user's reaction. Repeating the command is a no-op.
type UnlikeService struct {
	users UserReader
	store interaction.Commander
}

func NewUnlikeService(users UserReader, store interaction.Commander) *UnlikeService {
	return &UnlikeService{users: users, store: store}
}

func (s *UnlikeService) Unlike(ctx context.Context, actorID, targetID int) (interaction.State, error) {
	pair, err := checkedPair(ctx, s.users, actorID, targetID, ErrInvalidUnlikeID)
	if err != nil {
		return interaction.State{}, err
	}

	return s.store.Update(ctx, pair, func(state interaction.State) (interaction.State, bool, error) {
		return interaction.ApplyUnlike(state, actorID, targetID)
	})
}
