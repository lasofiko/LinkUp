package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrInvalidUnlikeID = errors.New("invalid unlike user id")

// UnlikeService отзывает лайк актора (actorID -> targetID) — команда Revoke.
//
// Команда идёт через тот же протокол защиты пары, что лайк (ReactService)
// и блокировка (BlockService): атомарный interaction.Commander.Update по
// канонической паре, а для хранилищ без Update — Load/apply/Save.
//
// Зафиксированное поведение:
//   - удаляется только своя реакция (actorID -> targetID); реакция второй
//     стороны сохраняется всегда;
//   - активный match деактивируется той же транзакцией, строка match
//     остаётся как история пары;
//   - повторный отзыв и отзыв при отсутствии своей реакции — успешный
//     no-op, состояние не меняется;
//   - отзыв после блокировки разрешён: своя реакция удаляется, блокировка
//     остаётся в силе, новые реакции на заблокированной паре по-прежнему
//     отклоняются с ErrPairBlocked.
type UnlikeService struct {
	users EligibilityUserReader
	store interaction.Store
}

func NewUnlikeService(users EligibilityUserReader, store interaction.Store) *UnlikeService {
	return &UnlikeService{users: users, store: store}
}

func (s *UnlikeService) Unlike(ctx context.Context, actorID, targetID int) (interaction.State, error) {
	if err := ctx.Err(); err != nil {
		return interaction.State{}, err
	}
	if actorID <= 0 || targetID <= 0 {
		return interaction.State{}, ErrInvalidUnlikeID
	}
	if actorID == targetID {
		return interaction.State{}, interaction.ErrSameUser
	}
	if _, err := s.users.GetByID(ctx, actorID); err != nil {
		return interaction.State{}, fmt.Errorf("get actor: %w", err)
	}
	if _, err := s.users.GetByID(ctx, targetID); err != nil {
		return interaction.State{}, fmt.Errorf("get target: %w", err)
	}
	pair, err := interaction.NewPair(actorID, targetID)
	if err != nil {
		return interaction.State{}, err
	}

	apply := func(state interaction.State) (interaction.State, bool, error) {
		return interaction.ApplyUnlike(state, actorID, targetID)
	}

	if commander, ok := s.store.(interaction.Commander); ok {
		return commander.Update(ctx, pair, apply)
	}

	state, found, err := s.store.Load(ctx, pair)
	if err != nil {
		return interaction.State{}, fmt.Errorf("load unlike pair %v: %w", pair, err)
	}
	if !found {
		state = interaction.State{}
	}
	next, changed, err := apply(state)
	if err != nil {
		return interaction.State{}, err
	}
	if changed {
		if err := ctx.Err(); err != nil {
			return interaction.State{}, err
		}
		if err := s.store.Save(ctx, next); err != nil {
			return interaction.State{}, fmt.Errorf("save unlike pair %v: %w", pair, err)
		}
	}
	return next, nil
}
