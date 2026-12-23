package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// testDB возвращает пул к отдельной тестовой БД, применяет миграции
// и очищает таблицы. При обычном запуске без явного URL недоступную БД
// можно пропустить. Тесты не используют t.Parallel():
// они работают с общей тестовой БД и сбрасывают её перед сценарием.
func testDB(t testing.TB) *sql.DB {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	db := openTestDB(t, ctx, testDatabaseURL())
	if err := Migrate(ctx, db, "../../../migrations"); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	resetTables(t, db)
	return db
}

func testDatabaseURL() string {
	if raw := os.Getenv("LINKUP_TEST_DATABASE_URL"); raw != "" {
		return raw
	}
	return "postgres://postgres@127.0.0.1:5432/linkup_test?sslmode=disable"
}

func openTestDB(t testing.TB, ctx context.Context, raw string) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(raw)
	if err != nil || !strings.HasSuffix(cfg.Database, "_test") {
		t.Fatal("PostgreSQL tests require a valid URL for a database ending in _test")
	}
	db, err := NewDB(ctx, raw, DefaultPoolConfig())
	if err != nil {
		if os.Getenv("LINKUP_TEST_DATABASE_URL") != "" || os.Getenv("LINKUP_ACCEPT_MVP") == "1" {
			t.Fatalf("configured test database is not available: %v", err)
		}
		t.Skipf("local test database is not available: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// resetTables очищает все таблицы, чтобы сценарии и сабтесты не зависели
// от данных друг друга.
func resetTables(t testing.TB, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"TRUNCATE reactions, interaction_pairs, matches, profile_interests, profiles, users RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("reset tables: %v", err)
	}
}

// createUser вставляет пользователя с явным id, чтобы тестовые фикстуры
// совпадали с id в memory-хранилищах (users — якорь внешних ключей).
func createUser(t testing.TB, db *sql.DB, id int, name string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"INSERT INTO users (id, name) VALUES ($1, $2)", int64(id), name); err != nil {
		t.Fatalf("create user %d: %v", id, err)
	}
}

// createProfile вставляет профиль пользователя с версией по умолчанию.
func createProfile(t testing.TB, db *sql.DB, userID int) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"INSERT INTO profiles (user_id) VALUES ($1)", int64(userID)); err != nil {
		t.Fatalf("create profile %d: %v", userID, err)
	}
}

// isolatedTestDB starts with an empty schema so an upgrade test can install
// its exact legacy schema without changing the tables used by other tests.
func isolatedTestDB(t testing.TB) *sql.DB {
	t.Helper()
	raw := testDatabaseURL()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	admin := openTestDB(t, ctx, raw)
	schema := fmt.Sprintf("upgrade_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgx.ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	return db
}
