package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// assertPGCode проверяет, что ошибка — это ошибка PostgreSQL с заданным
// SQLSTATE. Коды: 23505 unique_violation, 23503 foreign_key_violation,
// 23514 check_violation, 23502 not_null_violation.
func assertPGCode(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected PostgreSQL error with code %s, got %v", code, err)
	}
	if pgErr.Code != code {
		t.Fatalf("expected SQLSTATE %s, got %s (%s)", code, pgErr.Code, pgErr.Message)
	}
}

// Представительные нарушения ограничений целостности.
func TestConstraints(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	run := func(name string, test func(*testing.T)) {
		t.Run(name, func(t *testing.T) {
			resetTestTables(t, pool)
			test(t)
		})
	}

	run("users: UNIQUE email", func(t *testing.T) {
		if _, err := pool.Exec(ctx, "INSERT INTO users (id, name, email) VALUES (1, 'a', 'a@test.dev')"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := pool.Exec(ctx, "INSERT INTO users (id, name, email) VALUES (2, 'b', 'a@test.dev')")
		assertPGCode(t, err, "23505")
	})

	run("users: CHECK name not empty", func(t *testing.T) {
		_, err := pool.Exec(ctx, "INSERT INTO users (name, email) VALUES ('', 'empty@test.dev')")
		assertPGCode(t, err, "23514")
	})

	run("users: NOT NULL name", func(t *testing.T) {
		_, err := pool.Exec(ctx, "INSERT INTO users (name) VALUES (NULL)")
		assertPGCode(t, err, "23502")
	})

	run("likes: PRIMARY KEY direction", func(t *testing.T) {
		createUser(t, pool, 1, "a")
		createUser(t, pool, 2, "b")
		if _, err := pool.Exec(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 2)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := pool.Exec(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 2)")
		assertPGCode(t, err, "23505")
	})

	run("likes: CHECK no self like", func(t *testing.T) {
		createUser(t, pool, 1, "solo")
		_, err := pool.Exec(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 1)")
		assertPGCode(t, err, "23514")
	})

	run("likes: FK to users", func(t *testing.T) {
		createUser(t, pool, 1, "a")
		_, err := pool.Exec(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 999999)")
		assertPGCode(t, err, "23503")
	})

	run("pair_blocks: CHECK canonical order", func(t *testing.T) {
		createUser(t, pool, 1, "a")
		createUser(t, pool, 2, "b")
		_, err := pool.Exec(ctx, "INSERT INTO pair_blocks (first_user_id, second_user_id) VALUES (2, 1)")
		assertPGCode(t, err, "23514")
	})

	run("matches: CHECK canonical order", func(t *testing.T) {
		createUser(t, pool, 1, "a")
		createUser(t, pool, 2, "b")
		_, err := pool.Exec(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (2, 1, TRUE)")
		assertPGCode(t, err, "23514")
	})

	run("matches: PRIMARY KEY pair", func(t *testing.T) {
		createUser(t, pool, 1, "a")
		createUser(t, pool, 2, "b")
		if _, err := pool.Exec(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (1, 2, TRUE)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := pool.Exec(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (1, 2, FALSE)")
		assertPGCode(t, err, "23505")
	})

	run("matches: NOT NULL is_active", func(t *testing.T) {
		createUser(t, pool, 1, "a")
		createUser(t, pool, 2, "b")
		_, err := pool.Exec(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (1, 2, NULL)")
		assertPGCode(t, err, "23502")
	})
}
