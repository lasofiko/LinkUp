package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrStateWithoutPair = errors.New("state has no pair")

// PairStore — PostgreSQL-реализация interaction.Store и протокола
// PairCommander (тот же протокол защиты пары, что у memory.PairStore).
//
// Каждая команда над парой (лайк, отзыв лайка, блокировка) выполняется
// в одной транзакции, которая первым действием берёт транзакционную
// advisory-блокировку pg_advisory_xact_lock по хешу канонической пары BIGINT.
// Блокировка снимается при COMMIT/ROLLBACK,
// поэтому команды над одной парой сериализуются. Порядок захвата всегда
// одинаковый и вторая блокировка пары в транзакции не берётся, поэтому
// циклический захват блокировок пары исключён.
type PairStore struct {
	db pairDB
}

func NewPairStore(pool *pgxpool.Pool) *PairStore {
	return &PairStore{db: pool}
}

var _ interaction.Store = (*PairStore)(nil)
var _ interaction.ContextReader = (*PairStore)(nil)

// querier покрывает и пул, и транзакцию, чтобы чтение состояния пары
// работало одинаково внутри и вне транзакции.
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// A pool in production; a dedicated connection in concurrency tests.
type pairDB interface {
	querier
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Use the bigint overload: user IDs in the schema are BIGINT, not INTEGER.
// A hash collision can only serialize unrelated pairs, not mix their data.
const pairLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1::bigint::text || ':' || $2::bigint::text, 0))`

func (s *PairStore) Load(pair interaction.Pair) (interaction.State, bool, error) {
	return s.LoadContext(context.Background(), pair)
}

func (s *PairStore) LoadContext(ctx context.Context, pair interaction.Pair) (interaction.State, bool, error) {
	if err := interaction.ValidatePair(pair); err != nil {
		return interaction.State{}, false, err
	}
	return loadState(ctx, s.db, pair)
}

func loadState(ctx context.Context, q querier, pair interaction.Pair) (interaction.State, bool, error) {
	var firstLikes, secondLikes, blocked bool
	err := q.QueryRow(ctx, `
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
// Изменения применяются как diff внутри транзакции. При неподтверждённом
// COMMIT нужно перечитать состояние: результат может быть уже сохранён.
func (s *PairStore) Save(state interaction.State) error {
	if state.Pair == (interaction.Pair{}) {
		return ErrStateWithoutPair
	}
	ctx := context.Background()
	return s.withPairLock(ctx, state.Pair, func(tx pgx.Tx, prev interaction.State) error {
		if err := interaction.ValidateUpdate(state.Pair, prev, state); err != nil {
			return err
		}
		if prev == state {
			return nil
		}
		return persistState(ctx, tx, prev, state)
	})
}

// Update — атомарное read-modify-write состояния пары (протокол
// PairCommander): блокировка пары, чтение, apply, запись diff — всё
// в одной транзакции. Ошибка apply или записи до COMMIT отменяет транзакцию.
func (s *PairStore) Update(
	ctx context.Context,
	pair interaction.Pair,
	apply func(interaction.State) (interaction.State, bool, error),
) (interaction.State, error) {
	var result interaction.State
	err := s.withPairLock(ctx, pair, func(tx pgx.Tx, prev interaction.State) error {
		next, changed, err := apply(prev)
		if err != nil {
			return err
		}
		if changed {
			if err := interaction.ValidateUpdate(pair, prev, next); err != nil {
				return err
			}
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
		return interaction.ApplyBlock(state, pair)
	})
}

// MatchStatus читает состояние match пары: существует ли строка и активна ли.
// Нужен для проверки транзакционной связки «реакция + match» в тестах.
func (s *PairStore) MatchStatus(ctx context.Context, pair interaction.Pair) (active bool, found bool, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT is_active FROM matches
		WHERE first_user_id = $1 AND second_user_id = $2`,
		int64(pair.FirstUserID), int64(pair.SecondUserID)).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("match status %v: %w", pair, err)
	}
	return active, true, nil
}

// withPairLock открывает транзакцию, берёт advisory-блокировку пары
// и читает текущее состояние. При неизвестном результате COMMIT нельзя
// гарантировать откат: вызывающая сторона должна перечитать состояние.
func (s *PairStore) withPairLock(ctx context.Context, pair interaction.Pair, fn func(tx pgx.Tx, prev interaction.State) error) (err error) {
	defer func() { err = transactionError(err, false) }()
	if err := interaction.ValidatePair(pair); err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	// После Commit Rollback возвращает pgx.ErrTxClosed — это ожидаемо.
	defer func() {
		// The request context may already be canceled; still release DB resources.
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	if _, err := tx.Exec(ctx,
		pairLockSQL,
		int64(pair.FirstUserID), int64(pair.SecondUserID)); err != nil {
		return fmt.Errorf("lock pair %v: %w", pair, err)
	}

	prev, found, err := loadState(ctx, tx, pair)
	if err != nil {
		return err
	}
	if !found {
		prev = interaction.State{}
	}

	if err := fn(tx, prev); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", transactionError(err, true))
	}
	return nil
}

// persistState применяет diff prev -> next внутри транзакции:
// снятые направленные лайки удаляются, новые вставляются; реакция второй
// стороны не затрагивается, потому что diff меняет только изменившиеся
// направления. Блокировка только добавляется (снятия в модели нет).
// Match активируется при взаимности и деактивируется иначе — той же
// транзакцией, что и изменение реакции.
func persistState(ctx context.Context, tx pgx.Tx, prev, next interaction.State) error {
	first, second := int64(next.Pair.FirstUserID), int64(next.Pair.SecondUserID)

	if err := syncLike(ctx, tx, first, second, prev.FirstLikesSecond, next.FirstLikesSecond); err != nil {
		return err
	}
	if err := syncLike(ctx, tx, second, first, prev.SecondLikesFirst, next.SecondLikesFirst); err != nil {
		return err
	}

	if !prev.Blocked && next.Blocked {
		if _, err := tx.Exec(ctx, `
			INSERT INTO pair_blocks (first_user_id, second_user_id)
			VALUES ($1, $2)
			ON CONFLICT (first_user_id, second_user_id) DO NOTHING`,
			first, second); err != nil {
			return fmt.Errorf("insert pair block %v: %w", next.Pair, err)
		}
	}

	if next.IsMutual() {
		if _, err := tx.Exec(ctx, `
			INSERT INTO matches (first_user_id, second_user_id, is_active)
			VALUES ($1, $2, TRUE)
			ON CONFLICT (first_user_id, second_user_id)
			DO UPDATE SET is_active = TRUE, updated_at = now()`,
			first, second); err != nil {
			return fmt.Errorf("activate match %v: %w", next.Pair, err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE matches
			SET is_active = FALSE, updated_at = now()
			WHERE first_user_id = $1 AND second_user_id = $2 AND is_active`,
			first, second); err != nil {
			return fmt.Errorf("deactivate match %v: %w", next.Pair, err)
		}
	}
	return nil
}

func syncLike(ctx context.Context, tx pgx.Tx, from, to int64, had, has bool) error {
	switch {
	case had && !has:
		if _, err := tx.Exec(ctx,
			"DELETE FROM likes WHERE from_user_id = $1 AND to_user_id = $2", from, to); err != nil {
			return fmt.Errorf("delete like %d->%d: %w", from, to, err)
		}
	case !had && has:
		if _, err := tx.Exec(ctx,
			"INSERT INTO likes (from_user_id, to_user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING", from, to); err != nil {
			return fmt.Errorf("insert like %d->%d: %w", from, to, err)
		}
	}
	return nil
}
