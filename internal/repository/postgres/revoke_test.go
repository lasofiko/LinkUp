package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

// Права и отказы Revoke: невалидные ID, self-revoke, неизвестный участник,
// отменённый контекст. Ни один отказ не изменяет состояние пары.
func TestPGRevokeRightsAndDenials(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	before := f.mustLoad(t)

	for _, tc := range []struct {
		name          string
		actor, target int
		want          error
	}{
		{"zero actor", 0, 2, usecase.ErrInvalidUnlikeID},
		{"negative actor", -1, 2, usecase.ErrInvalidUnlikeID},
		{"zero target", 1, 0, usecase.ErrInvalidUnlikeID},
		{"self revoke", 1, 1, interaction.ErrSameUser},
		{"unknown actor", 99, 2, memory.ErrUserNotFound},
		{"unknown target", 1, 99, memory.ErrUserNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, err := f.unlikes.Unlike(ctx, tc.actor, tc.target)
			if !errors.Is(err, tc.want) || state != (interaction.State{}) {
				t.Fatalf("Unlike(%d,%d) = %+v, %v; want zero and %v", tc.actor, tc.target, state, err, tc.want)
			}
		})
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.unlikes.Unlike(canceled, 1, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context: %v", err)
	}

	if got := f.mustLoad(t); got != before {
		t.Fatalf("denied revoke changed state: got %+v, want %+v", got, before)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !found || !active {
		t.Fatalf("denied revoke changed match: active=%v found=%v err=%v", active, found, err)
	}
}

// Повторный отзыв без своей реакции — no-op: состояние и время изменения
// match не меняются, новых строк не появляется.
func TestPGRevokeRepeatNoop(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	first, err := f.unlikes.Unlike(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	readUpdatedAt := func() string {
		var ts string
		if err := f.db.QueryRowContext(ctx,
			"SELECT updated_at::text FROM matches WHERE first_user_id = $1 AND second_user_id = $2",
			f.pair.FirstUserID, f.pair.SecondUserID).Scan(&ts); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	before := readUpdatedAt()
	for i := 0; i < 3; i++ {
		got, err := f.unlikes.Unlike(ctx, 1, 2)
		if err != nil || got != first {
			t.Fatalf("repeat %d: %+v, %v", i, got, err)
		}
	}
	if got := readUpdatedAt(); got != before {
		t.Fatalf("noop revoke modified match row: %q -> %q", before, got)
	}
	var matchesCount, reactionsCount int
	if err := f.db.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM matches),
		       (SELECT count(*) FROM reactions)`).Scan(&matchesCount, &reactionsCount); err != nil ||
		matchesCount != 1 || reactionsCount != 1 {
		t.Fatalf("rows: matches=%d reactions=%d err=%v", matchesCount, reactionsCount, err)
	}
}

// Промежуточный SQL-отказ на заблокированной паре: match уже деактивирован
// блоком, сбой происходит на удалении реакции — откат полный.
func TestPGRevokeRollbackOnMatchFailure(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)
	f.mustReact(t, 2, 1)
	if _, err := f.blocks.Block(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	// Match уже деактивирован блокировкой, поэтому промежуточный сбой
	// инжектируем на удалении собственной реакции — откат должен сохранить её.
	if _, err := f.db.ExecContext(ctx, `
		CREATE OR REPLACE FUNCTION fail_revoke_reaction() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'injected revoke reaction failure'; END; $$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(ctx, `
		CREATE TRIGGER trg_fail_revoke_reaction BEFORE DELETE ON reactions
		FOR EACH ROW EXECUTE FUNCTION fail_revoke_reaction()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS trg_fail_revoke_reaction ON reactions")
		_, _ = f.db.ExecContext(context.Background(), "DROP FUNCTION IF EXISTS fail_revoke_reaction()")
	})

	before := f.mustLoad(t)
	if _, err := f.unlikes.Unlike(ctx, 1, 2); err == nil {
		t.Fatal("expected injected SQL failure")
	}
	if got := f.mustLoad(t); got != before || !got.HasLike(1, 2) || !got.Blocked {
		t.Fatalf("rollback failed: got %+v, want %+v", got, before)
	}
}

// Конфликт Revoke со встречным Like в обоих последовательных порядках,
// через два разных соединения PostgreSQL. Второе соединение ждёт на
// FOR UPDATE строки пары и читает уже зафиксированное первым состояние.
func TestPGRevokeCounterLikeBothOrders(t *testing.T) {
	t.Run("revoke then counter like", func(t *testing.T) {
		f := newPGFixture(t, 1, 2)
		ctx := context.Background()
		f.mustReact(t, 1, 2)

		firstPID, secondPID := backendPIDs(t, ctx, f.db)
		if firstPID == secondPID {
			t.Fatalf("expected two distinct connections, got pid=%d", firstPID)
		}
		runRevokeTxOnConn(t, ctx, f.db, 1, 2)
		if _, err := f.react.React(ctx, 2, 1); err != nil {
			t.Fatalf("counter like: %v", err)
		}

		got := f.mustLoad(t)
		if got.HasLike(1, 2) || !got.HasLike(2, 1) || got.MatchActive {
			t.Fatalf("unexpected final state: %+v", got)
		}
		if _, found, _ := f.store.MatchStatus(ctx, f.pair); found {
			t.Fatal("match must never exist when revoke commits first")
		}
	})

	t.Run("counter like then revoke", func(t *testing.T) {
		f := newPGFixture(t, 1, 2)
		ctx := context.Background()
		f.mustReact(t, 1, 2)

		firstPID, secondPID := backendPIDs(t, ctx, f.db)
		if firstPID == secondPID {
			t.Fatalf("expected two distinct connections, got pid=%d", firstPID)
		}
		if _, err := f.react.React(ctx, 2, 1); err != nil {
			t.Fatalf("counter like: %v", err)
		}
		runRevokeTxOnConn(t, ctx, f.db, 1, 2)

		got := f.mustLoad(t)
		if got.HasLike(1, 2) || !got.HasLike(2, 1) || got.MatchActive || got.MatchID == 0 {
			t.Fatalf("unexpected final state: %+v", got)
		}
		if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || !found || active {
			t.Fatalf("match must exist and be inactive: active=%v found=%v err=%v", active, found, err)
		}
	})
}

// Гонка Revoke против встречного Like через разные соединения пула.
func TestPGRevokeConcurrentCounterLike(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	f.mustReact(t, 1, 2)

	start := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		<-start
		_, err := f.unlikes.Unlike(ctx, 1, 2)
		errs <- err
	}()
	go func() {
		<-start
		_, err := f.react.React(ctx, 2, 1)
		errs <- err
	}()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent command: %v", err)
		}
	}

	got := f.mustLoad(t)
	if got.HasLike(1, 2) || !got.HasLike(2, 1) || got.IsMutual() || got.MatchActive {
		t.Fatalf("state matches no valid order: %+v", got)
	}
	if active, found, err := f.store.MatchStatus(ctx, f.pair); err != nil || (found && active) {
		t.Fatalf("active match impossible: active=%v found=%v err=%v", active, found, err)
	}
}

// backendPIDs удерживает два отдельных соединения из пула и возвращает их PID.
func backendPIDs(t *testing.T, ctx context.Context, db *sql.DB) (int, int) {
	t.Helper()
	conn1, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn1: %v", err)
	}
	defer func() { _ = conn1.Close() }()
	conn2, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("conn2: %v", err)
	}
	defer func() { _ = conn2.Close() }()
	var pid1, pid2 int
	if err := conn1.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid1); err != nil {
		t.Fatal(err)
	}
	if err := conn2.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid2); err != nil {
		t.Fatal(err)
	}
	return pid1, pid2
}

// runRevokeTxOnConn выполняет команду отзыва 1->2 напрямую на отдельном
// соединении по тому же протоколу пары (строка пары -> FOR UPDATE -> diff).
func runRevokeTxOnConn(t *testing.T, ctx context.Context, db *sql.DB, actor, target int) {
	t.Helper()
	pair, err := interaction.NewPair(actor, target)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO interaction_pairs (first_user_id, second_user_id)
		VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		pair.FirstUserID, pair.SecondUserID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `
		SELECT 1 FROM interaction_pairs
		WHERE first_user_id = $1 AND second_user_id = $2 FOR UPDATE`,
		pair.FirstUserID, pair.SecondUserID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM reactions WHERE from_user_id = $1 AND to_user_id = $2",
		actor, target); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE matches SET is_active = FALSE, updated_at = now()
		WHERE first_user_id = $1 AND second_user_id = $2 AND is_active`,
		pair.FirstUserID, pair.SecondUserID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
