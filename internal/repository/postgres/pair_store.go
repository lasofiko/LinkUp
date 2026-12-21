package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lasofiko/LinkUp/internal/interaction"
)

var ErrStateWithoutPair = errors.New("state has no pair")

// PairStore — PostgreSQL-реализация interaction.Store и interaction.Commander.
//
// Протокол пары: каждая команда над парой (лайк, отзыв лайка, блокировка)
// выполняется в одной транзакции:
//  1. INSERT INTO interaction_pairs ... ON CONFLICT DO NOTHING — строка пары
//     создаётся при первой команде;
//  2. SELECT ... FOR UPDATE — строка пары блокируется, поэтому команды над
//     одной парой сериализуются;
//  3. чтение актуальных реакций и match уже под блокировкой;
//  4. проверки и изменения (diff реакций, blocked, match, match_id);
//  5. Commit.
//
// Блокировка строки снимается при COMMIT/ROLLBACK. Транзакция захватывает
// ровно одну строку пары, поэтому deadlock исключён по построению.
// Ошибки запросов классифицируются через mapError, ошибки COMMIT — через mapCommitError.
type PairStore struct {
	db *sql.DB
}

func NewPairStore(db *sql.DB) *PairStore {
	return &PairStore{db: db}
}

var (
	_ interaction.Store     = (*PairStore)(nil)
	_ interaction.Commander = (*PairStore)(nil)
)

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

// DiscoveryExclusions returns blocked partners and recipients of the user's likes.
func (s *PairStore) DiscoveryExclusions(ctx context.Context, userID int) (map[int]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT second_user_id FROM interaction_pairs WHERE first_user_id = $1 AND blocked
		UNION
		SELECT first_user_id FROM interaction_pairs WHERE second_user_id = $1 AND blocked
		UNION
		SELECT to_user_id FROM reactions WHERE from_user_id = $1`, userID)
	if err != nil {
		return nil, mapError(err)
	}
	defer func() { _ = rows.Close() }()

	excluded := make(map[int]struct{})
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, mapError(err)
		}
		excluded[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err)
	}
	return excluded, nil
}

// loadState читает состояние пары: строку interaction_pairs, направленные
// реакции и сохранённый match. found=false, если строки пары ещё нет.
func loadState(ctx context.Context, q querier, pair interaction.Pair) (interaction.State, bool, error) {
	first, second := int64(pair.FirstUserID), int64(pair.SecondUserID)

	var (
		blocked, matchActive, firstLikes, secondLikes bool
		matchID                                       sql.NullInt64
	)
	err := q.QueryRowContext(ctx, `
		SELECT p.blocked, p.match_id, COALESCE(m.is_active, FALSE),
		       EXISTS (SELECT 1 FROM reactions WHERE from_user_id = $1 AND to_user_id = $2),
		       EXISTS (SELECT 1 FROM reactions WHERE from_user_id = $2 AND to_user_id = $1)
		FROM interaction_pairs p
		LEFT JOIN matches m ON m.id = p.match_id
		WHERE p.first_user_id = $1 AND p.second_user_id = $2`,
		first, second).Scan(&blocked, &matchID, &matchActive, &firstLikes, &secondLikes)
	if errors.Is(err, sql.ErrNoRows) {
		return interaction.State{}, false, nil
	}
	if err != nil {
		return interaction.State{}, false, fmt.Errorf("load pair %v: %w", pair, err)
	}

	state := interaction.State{
		Pair:             pair,
		FirstLikesSecond: firstLikes,
		SecondLikesFirst: secondLikes,
		Blocked:          blocked,
		MatchActive:      matchActive,
	}
	if matchID.Valid {
		state.MatchID = matchID.Int64
	}
	return state, true, nil
}

// Save сохраняет полное состояние пары одной транзакцией по протоколу пары.
// Частичная запись при ошибке невозможна: изменения применяются как diff
// внутри транзакции и откатываются целиком.
func (s *PairStore) Save(ctx context.Context, state interaction.State) error {
	if state.Pair == (interaction.Pair{}) {
		return ErrStateWithoutPair
	}
	return s.withPairTx(ctx, state.Pair, func(tx *sql.Tx, prev interaction.State) error {
		_, err := persistState(ctx, tx, prev, state)
		return err
	})
}

// Update — атомарное read-modify-write состояния пары (interaction.Commander):
// протокол пары, apply над актуальным состоянием, запись diff — всё в одной
// транзакции. Ошибка apply или записи откатывает транзакцию полностью.
// Возвращается сохранённое состояние, включая ID созданного match.
func (s *PairStore) Update(
	ctx context.Context,
	pair interaction.Pair,
	apply func(interaction.State) (interaction.State, bool, error),
) (interaction.State, error) {
	var result interaction.State
	err := s.withPairTx(ctx, pair, func(tx *sql.Tx, prev interaction.State) error {
		next, changed, err := apply(prev)
		if err != nil {
			return err
		}
		if !changed {
			result = next
			return nil
		}
		saved, err := persistState(ctx, tx, prev, next)
		if err != nil {
			return err
		}
		result = saved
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

// MatchStatus читает состояние сохранённого match пары: существует ли он
// и активен ли. Нужен для проверки транзакционной связки «реакция + match»
// в тестах.
func (s *PairStore) MatchStatus(ctx context.Context, pair interaction.Pair) (active bool, found bool, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT m.is_active
		FROM interaction_pairs p
		JOIN matches m ON m.id = p.match_id
		WHERE p.first_user_id = $1 AND p.second_user_id = $2`,
		int64(pair.FirstUserID), int64(pair.SecondUserID)).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, mapError(fmt.Errorf("match status %v: %w", pair, err))
	}
	return active, true, nil
}

// withPairTx выполняет fn по протоколу пары: создание строки, FOR UPDATE,
// чтение актуального состояния. Ошибка fn откатывает все изменения,
// включая создание строки пары. При потере ответа COMMIT исход неизвестен.
func (s *PairStore) withPairTx(ctx context.Context, pair interaction.Pair, fn func(tx *sql.Tx, prev interaction.State) error) error {
	if err := interaction.ValidatePair(pair); err != nil {
		return err
	}
	first, second := int64(pair.FirstUserID), int64(pair.SecondUserID)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapError(fmt.Errorf("begin tx: %w", err))
	}
	// После Commit Rollback возвращает sql.ErrTxDone — это ожидаемо.
	defer func() { _ = tx.Rollback() }()

	// Шаг 1: создание строки пары — якорь для блокировки и внешних ключей.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO interaction_pairs (first_user_id, second_user_id)
		VALUES ($1, $2)
		ON CONFLICT (first_user_id, second_user_id) DO NOTHING`,
		first, second); err != nil {
		return mapError(fmt.Errorf("create pair %v: %w", pair, err))
	}

	// Шаг 2: блокировка строки пары. Конкурентная команда той же пары ждёт
	// здесь завершения текущей транзакции.
	if err := lockPair(ctx, tx, pair); err != nil {
		return mapError(err)
	}

	// Шаг 3: актуальное состояние читается уже под блокировкой.
	prev, _, err := loadState(ctx, tx, pair)
	if err != nil {
		return mapError(err)
	}

	// Шаг 4: проверки и изменения. Доменные ошибки apply проходят как есть.
	if err := fn(tx, prev); err != nil {
		return err
	}

	// Шаг 5: COMMIT.
	if err := commitTransaction(ctx, tx); err != nil {
		return fmt.Errorf("commit pair %v: %w", pair, err)
	}
	return nil
}

// lockPair берёт блокировку строки пары (SELECT ... FOR UPDATE). Строка
// гарантированно существует: создана шагом 1 протокола.
func lockPair(ctx context.Context, tx *sql.Tx, pair interaction.Pair) error {
	var one int
	err := tx.QueryRowContext(ctx, `
		SELECT 1 FROM interaction_pairs
		WHERE first_user_id = $1 AND second_user_id = $2
		FOR UPDATE`,
		int64(pair.FirstUserID), int64(pair.SecondUserID)).Scan(&one)
	if err != nil {
		return fmt.Errorf("lock pair %v: %w", pair, err)
	}
	return nil
}

// persistState применяет diff prev -> next внутри транзакции и возвращает
// сохранённое состояние: снятые направленные реакции удаляются, новые
// вставляются; реакция второй стороны не затрагивается, потому что diff
// меняет только изменившиеся направления. Блокировка только добавляется
// (снятия в модели нет). Match активируется при взаимности и деактивируется
// иначе — той же транзакцией, что и изменение реакции; ID сохранённого
// match записывается в interaction_pairs.match_id и возвращается
// в сохранённом состоянии.
func persistState(ctx context.Context, tx *sql.Tx, prev, next interaction.State) (interaction.State, error) {
	if err := interaction.ValidateUpdate(prev.Pair, prev, next); err != nil {
		return interaction.State{}, err
	}
	first, second := int64(next.Pair.FirstUserID), int64(next.Pair.SecondUserID)
	saved := next

	if err := syncReaction(ctx, tx, first, second, prev.FirstLikesSecond, next.FirstLikesSecond); err != nil {
		return interaction.State{}, err
	}
	if err := syncReaction(ctx, tx, second, first, prev.SecondLikesFirst, next.SecondLikesFirst); err != nil {
		return interaction.State{}, err
	}

	if !prev.Blocked && next.Blocked {
		if _, err := tx.ExecContext(ctx, `
			UPDATE interaction_pairs
			SET blocked = TRUE, updated_at = now()
			WHERE first_user_id = $1 AND second_user_id = $2`,
			first, second); err != nil {
			return interaction.State{}, mapError(fmt.Errorf("block pair %v: %w", next.Pair, err))
		}
	}

	if next.IsMutual() {
		// Повторная взаимность реактивирует ту же строку match: ID стабилен.
		var matchID int64
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO matches (first_user_id, second_user_id, is_active)
			VALUES ($1, $2, TRUE)
			ON CONFLICT (first_user_id, second_user_id)
			DO UPDATE SET is_active = TRUE, updated_at = now()
			RETURNING id`,
			first, second).Scan(&matchID); err != nil {
			return interaction.State{}, mapError(fmt.Errorf("activate match %v: %w", next.Pair, err))
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE interaction_pairs
			SET match_id = $3, updated_at = now()
			WHERE first_user_id = $1 AND second_user_id = $2`,
			first, second, matchID); err != nil {
			return interaction.State{}, mapError(fmt.Errorf("link match %v: %w", next.Pair, err))
		}
		saved.MatchID = matchID
		saved.MatchActive = true
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE matches
			SET is_active = FALSE, updated_at = now()
			WHERE first_user_id = $1 AND second_user_id = $2 AND is_active`,
			first, second); err != nil {
			return interaction.State{}, mapError(fmt.Errorf("deactivate match %v: %w", next.Pair, err))
		}
		saved.MatchActive = false
	}
	return saved, nil
}

func syncReaction(ctx context.Context, q querier, from, to int64, had, has bool) error {
	switch {
	case had && !has:
		if _, err := q.ExecContext(ctx,
			"DELETE FROM reactions WHERE from_user_id = $1 AND to_user_id = $2", from, to); err != nil {
			return mapError(fmt.Errorf("delete reaction %d->%d: %w", from, to, err))
		}
	case !had && has:
		first, second := from, to
		if first > second {
			first, second = second, first
		}
		if _, err := q.ExecContext(ctx, `
			INSERT INTO reactions (from_user_id, to_user_id, first_user_id, second_user_id)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (from_user_id, to_user_id) DO NOTHING`,
			from, to, first, second); err != nil {
			return mapError(fmt.Errorf("insert reaction %d->%d: %w", from, to, err))
		}
	}
	return nil
}
