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

// Представительные нарушения ограничений целостности. Каждый сабтест
// начинается с чистых таблиц, чтобы фикстуры не зависели друг от друга.
func TestConstraints(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	t.Run("users: UNIQUE email", func(t *testing.T) {
		resetTables(t, db)
		if _, err := db.ExecContext(ctx, "INSERT INTO users (id, name, email) VALUES (1, 'a', 'a@test.dev')"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO users (id, name, email) VALUES (2, 'b', 'a@test.dev')")
		assertPGCode(t, err, "23505")
	})

	t.Run("users: CHECK name not empty", func(t *testing.T) {
		resetTables(t, db)
		_, err := db.ExecContext(ctx, "INSERT INTO users (name, email) VALUES ('', 'empty@test.dev')")
		assertPGCode(t, err, "23514")
	})

	t.Run("users: NOT NULL name", func(t *testing.T) {
		resetTables(t, db)
		_, err := db.ExecContext(ctx, "INSERT INTO users (name) VALUES (NULL)")
		assertPGCode(t, err, "23502")
	})

	t.Run("profiles: PRIMARY KEY user", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createProfile(t, db, 1)
		_, err := db.ExecContext(ctx, "INSERT INTO profiles (user_id) VALUES (1)")
		assertPGCode(t, err, "23505")
	})

	t.Run("profiles: FK to users", func(t *testing.T) {
		resetTables(t, db)
		_, err := db.ExecContext(ctx, "INSERT INTO profiles (user_id) VALUES (999999)")
		assertPGCode(t, err, "23503")
	})

	t.Run("profiles: CHECK version positive", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		_, err := db.ExecContext(ctx, "INSERT INTO profiles (user_id, version) VALUES (1, 0)")
		assertPGCode(t, err, "23514")
	})

	t.Run("profile_interests: PRIMARY KEY user and interest", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createProfile(t, db, 1)
		if _, err := db.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES (1, 'Go', 0)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES (1, 'Go', 1)")
		assertPGCode(t, err, "23505")
	})

	t.Run("profile_interests: UNIQUE position", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createProfile(t, db, 1)
		if _, err := db.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES (1, 'Go', 0)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES (1, 'Music', 0)")
		assertPGCode(t, err, "23505")
	})

	t.Run("profile_interests: CHECK interest not empty", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createProfile(t, db, 1)
		_, err := db.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES (1, '', 0)")
		assertPGCode(t, err, "23514")
	})

	t.Run("profile_interests: FK to profiles", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		_, err := db.ExecContext(ctx, "INSERT INTO profile_interests (user_id, interest, position) VALUES (1, 'Go', 0)")
		assertPGCode(t, err, "23503")
	})

	t.Run("likes: PRIMARY KEY direction", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		if _, err := db.ExecContext(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 2)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 2)")
		assertPGCode(t, err, "23505")
	})

	t.Run("likes: CHECK no self like", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "solo")
		_, err := db.ExecContext(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 1)")
		assertPGCode(t, err, "23514")
	})

	t.Run("likes: FK to users", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		_, err := db.ExecContext(ctx, "INSERT INTO likes (from_user_id, to_user_id) VALUES (1, 999999)")
		assertPGCode(t, err, "23503")
	})

	t.Run("pair_blocks: CHECK canonical order", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		_, err := db.ExecContext(ctx, "INSERT INTO pair_blocks (first_user_id, second_user_id) VALUES (2, 1)")
		assertPGCode(t, err, "23514")
	})

	t.Run("interaction_pairs: CHECK canonical order", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		_, err := db.ExecContext(ctx, "INSERT INTO interaction_pairs (first_user_id, second_user_id) VALUES (2, 1)")
		assertPGCode(t, err, "23514")
	})

	t.Run("interaction_pairs: PRIMARY KEY pair", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		if _, err := db.ExecContext(ctx, "INSERT INTO interaction_pairs (first_user_id, second_user_id) VALUES (1, 2)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO interaction_pairs (first_user_id, second_user_id) VALUES (1, 2)")
		assertPGCode(t, err, "23505")
	})

	t.Run("interaction_pairs: FK match_id", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		_, err := db.ExecContext(ctx, "INSERT INTO interaction_pairs (first_user_id, second_user_id, match_id) VALUES (1, 2, 999999)")
		assertPGCode(t, err, "23503")
	})

	t.Run("reactions: PRIMARY KEY direction", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		if _, err := db.ExecContext(ctx, "INSERT INTO reactions (from_user_id, to_user_id) VALUES (1, 2)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO reactions (from_user_id, to_user_id) VALUES (1, 2)")
		assertPGCode(t, err, "23505")
	})

	t.Run("reactions: CHECK no self reaction", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "solo")
		_, err := db.ExecContext(ctx, "INSERT INTO reactions (from_user_id, to_user_id) VALUES (1, 1)")
		assertPGCode(t, err, "23514")
	})

	t.Run("reactions: FK to users", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		_, err := db.ExecContext(ctx, "INSERT INTO reactions (from_user_id, to_user_id) VALUES (1, 999999)")
		assertPGCode(t, err, "23503")
	})

	t.Run("matches: CHECK canonical order", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		_, err := db.ExecContext(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (2, 1, TRUE)")
		assertPGCode(t, err, "23514")
	})

	t.Run("matches: UNIQUE pair", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		if _, err := db.ExecContext(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (1, 2, TRUE)"); err != nil {
			t.Fatalf("first insert: %v", err)
		}
		_, err := db.ExecContext(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (1, 2, FALSE)")
		assertPGCode(t, err, "23505")
	})

	t.Run("matches: NOT NULL is_active", func(t *testing.T) {
		resetTables(t, db)
		createUser(t, db, 1, "a")
		createUser(t, db, 2, "b")
		_, err := db.ExecContext(ctx, "INSERT INTO matches (first_user_id, second_user_id, is_active) VALUES (1, 2, NULL)")
		assertPGCode(t, err, "23502")
	})
}
