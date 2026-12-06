package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrStateWithoutPair = errors.New("state has no pair")

// PairStore — PostgreSQL-реализация interaction.Store и протокола
// PairCommander (тот же протокол защиты пары, что у memory.PairStore).
//
// Каждая команда над парой (лайк, отзыв лайка, блокировка) выполняется
// в одной транзакции, которая первым действием берёт транзакционную
// advisory-блокировку pg_advisory_xact_lock(first_user_id, second_user_id)
// по каноническому ключу пары. Блокировка снимается при COMMIT/ROLLBACK,
// поэтому команды над одной парой сериализуются. Порядок захвата всегда
// одинаковый и вторая блокировка пары в транзакции не берётся, поэтому
// deadlock исключён по построению.
type PairStore struct {
	db *sql.DB
}

func NewPairStore(db *sql.DB) *PairStore {
	return &PairStore{db: db}
}

var _ interaction.Store = (*PairStore)(nil)

// querier покрывает и пул, и транзакцию, чтобы чтение состояния пары
// работало одинаково внутри и вне транзакции.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *PairStore) Load(ctx context.Context, pair interaction.Pair) (interaction.State, bool, error) {
	state, found, err := loadState(ctx, s.db, pair)
	if err != nil {
		return interaction.State{}, false, mapError(err)
	}
	return state, found, nil
}

func loadState(ctx context.Context, q querier, pair interaction.Pair) (interaction.State, bool, error) {
	var firstLikes, secondLikes, blocked bool
	err := q.QueryRowContext(ctx, `
		SELECT
			EXISTS (SELECT 1 FROM likes WHERE from_user_id = $1 AND to_user_id = $2),
			EXISTS (SELECT 1 FROM likes WHERE from_user_id = $2 AND to_user_id = $1),
			EXISTS (SELECT 1 FROM pair_blocks WHERE first_user_id = $1 AND second_user_id = $2)`,
		int64(pair.FirstUserID), int64(pair.SecondUserID)).
		Scan(&firstLikes, &secondLikes, &blocked)
	if err != nil {
		return interaction.State{}, false, fmt.Errorf("load pair %v: %w", pair, err)
	}
	if !firstLikes && !secondLikes && !blocked {
		return interaction.State{}, false, nil
	}
	return interaction.State{
		Pair:             pair,
		FirstLikesSecond: firstLikes,
		SecondLikesFirst: secondLikes,
		Blocked:          blocked,
	}, true, nil
}

// Save сохраняет полное состояние пары одной транзакцией под блокировкой пары.
// Частичная запись при ошибке невозможна: изменения применяются как diff
// внутри транзакции и откатываются целиком.
func (s *PairStore) Save(ctx context.Context, state interaction.State) error {
	if state.Pair == (interaction.Pair{}) {
		return ErrStateWithoutPair
	}
	return s.withPairLock(ctx, state.Pair, func(tx *sql.Tx, prev interaction.State) error {
		return persistState(ctx, tx, prev, state)
	})
}

// Update — атомарное read-modify-write состояния пары (протокол
// PairCommander): блокировка пары, чтение, apply, запись diff — всё
// в одной транзакции. Ошибка apply или записи откатывает транзакцию
// полностью.
func (s *PairStore) Update(
	ctx context.Context,
	pair interaction.Pair,
	apply func(interaction.State) (interaction.State, bool, error),
) (interaction.State, error) {
	var result interaction.State
	err := s.withPairLock(ctx, pair, func(tx *sql.Tx, prev interaction.State) error {
		next, changed, err := apply(prev)
		if err != nil {
			return err
		}
		if changed {
			if err := persistState(ctx, tx, prev, next); err != nil {
				return err
			}
		}
		result = next
		return nil
	})
	if err != nil {
		return interaction.State{}, err
	}
	return result, nil
}

// Block атомарно записывает блокировку и (через persistState) деактивирует
// match — контракт usecase.BlockStore. Повтор — no-op.
func (s *PairStore) Block(ctx context.Context, pair interaction.Pair) (interaction.State, error) {
	return s.Update(ctx, pair, func(state interaction.State) (interaction.State, bool, error) {
		if state.Blocked {
			return state, false, nil
		}
		state.Pair = pair
		state.Blocked = true
		return state, true, nil
	})
}

// MatchStatus читает состояние match пары: существует ли строка и активна ли.
// Нужен для проверки транзакционной связки «реакция + match» в тестах.
func (s *PairStore) MatchStatus(ctx context.Context, pair interaction.Pair) (active bool, found bool, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT is_active FROM matches
		WHERE first_user_id = $1 AND second_user_id = $2`,
		int64(pair.FirstUserID), int64(pair.SecondUserID)).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, mapError(fmt.Errorf("match status %v: %w", pair, err))
	}
	return active, true, nil
}

// withPairLock открывает транзакцию, берёт advisory-блокировку пары
// и читает текущее состояние. fn выполняется под блокировкой; её ошибка
// или ошибка COMMIT откатывает все изменения.
func (s *PairStore) withPairLock(ctx context.Context, pair interaction.Pair, fn func(tx *sql.Tx, prev interaction.State) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapError(fmt.Errorf("begin tx: %w", err))
	}
	// После Commit Rollback возвращает sql.ErrTxDone — это ожидаемо.
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		"SELECT pg_advisory_xact_lock($1, $2)",
		int64(pair.FirstUserID), int64(pair.SecondUserID)); err != nil {
		return mapError(fmt.Errorf("lock pair %v: %w", pair, err))
	}

	prev, found, err := loadState(ctx, tx, pair)
	if err != nil {
		return mapError(err)
	}
	if !found {
		prev = interaction.State{}
	}

	if err := fn(tx, prev); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return mapCommitError(fmt.Errorf("commit tx: %w", err))
	}
	return nil
}

// persistState применяет diff prev -> next внутри транзакции:
// снятые направленные лайки удаляются, новые вставляются; реакция второй
// стороны не затрагивается, потому что diff меняет только изменившиеся
// направления. Блокировка только добавляется (снятия в модели нет).
// Match активируется при взаимности и деактивируется иначе — той же
// транзакцией, что и изменение реакции.
func persistState(ctx context.Context, tx querier, prev, next interaction.State) error {
	first, second := int64(next.Pair.FirstUserID), int64(next.Pair.SecondUserID)

	if err := syncLike(ctx, tx, first, second, prev.FirstLikesSecond, next.FirstLikesSecond); err != nil {
		return err
	}
	if err := syncLike(ctx, tx, second, first, prev.SecondLikesFirst, next.SecondLikesFirst); err != nil {
		return err
	}

	if !prev.Blocked && next.Blocked {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pair_blocks (first_user_id, second_user_id)
			VALUES ($1, $2)
			ON CONFLICT (first_user_id, second_user_id) DO NOTHING`,
			first, second); err != nil {
			return mapError(fmt.Errorf("insert pair block %v: %w", next.Pair, err))
		}
	}

	if next.IsMutual() {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO matches (first_user_id, second_user_id, is_active)
			VALUES ($1, $2, TRUE)
			ON CONFLICT (first_user_id, second_user_id)
			DO UPDATE SET is_active = TRUE, updated_at = now()`,
			first, second); err != nil {
			return mapError(fmt.Errorf("activate match %v: %w", next.Pair, err))
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE matches
			SET is_active = FALSE, updated_at = now()
			WHERE first_user_id = $1 AND second_user_id = $2 AND is_active`,
			first, second); err != nil {
			return mapError(fmt.Errorf("deactivate match %v: %w", next.Pair, err))
		}
	}
	return nil
}

func syncLike(ctx context.Context, q querier, from, to int64, had, has bool) error {
	switch {
	case had && !has:
		if _, err := q.ExecContext(ctx,
			"DELETE FROM likes WHERE from_user_id = $1 AND to_user_id = $2", from, to); err != nil {
			return mapError(fmt.Errorf("delete like %d->%d: %w", from, to, err))
		}
	case !had && has:
		if _, err := q.ExecContext(ctx,
			"INSERT INTO likes (from_user_id, to_user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING", from, to); err != nil {
			return mapError(fmt.Errorf("insert like %d->%d: %w", from, to, err))
		}
	}
	return nil
}
