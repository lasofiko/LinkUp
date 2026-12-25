package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrPairBlocked = interaction.ErrPairBlocked

// BlockStore must save the block and deactivate the match atomically.
// Memory and PostgreSQL implement the same transition and pair lock.
type BlockStore interface {
	Block(ctx context.Context, pair interaction.Pair) (interaction.State, error)
}

type BlockService struct {
	users UserReader
	store BlockStore
}

func NewBlockService(users UserReader, store BlockStore) *BlockService {
	return &BlockService{users: users, store: store}
}

func (s *BlockService) Block(ctx context.Context, actorID, targetID int) (interaction.State, error) {
	pair, err := checkedPair(ctx, s.users, actorID, targetID, ErrInvalidBlockID)
	if err != nil {
		return interaction.State{}, err
	}
	state, err := s.store.Block(ctx, pair)
	if err != nil {
		return interaction.State{}, fmt.Errorf("block pair: %w", err)
	}
	return state, nil
}

var ErrInvalidBlockID = errors.New("invalid block user id")
