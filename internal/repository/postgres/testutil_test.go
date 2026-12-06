package postgres

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

// testDB возвращает пул к отдельной тестовой БД, применяет миграции
// и очищает таблицы. Если БД недоступна (не поднят docker compose),
// тест пропускается, а не падает. Тесты не используют t.Parallel():
// они работают с общей тестовой БД и сбрасывают её перед сценарием.
func testDB(t *testing.T) *sql.DB {
	t.Helper()

	url := os.Getenv("LINKUP_TEST_DATABASE_URL")
	if url == "" {
		url = "postgres://postgres:postgres@localhost:5432/linkup_test?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	db, err := NewDB(ctx, url, DefaultPoolConfig())
	if err != nil {
		t.Skipf("test database is not available: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := Migrate(ctx, db, "../../../migrations"); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	resetTables(t, db)
	return db
}

// resetTables очищает все таблицы, чтобы сценарии и сабтесты не зависели
// от данных друг друга.
func resetTables(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"TRUNCATE reactions, interaction_pairs, likes, pair_blocks, matches, profile_interests, profiles, users RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("reset tables: %v", err)
	}
}

// createUser вставляет пользователя с явным id, чтобы тестовые фикстуры
// совпадали с id в memory-хранилищах (users — якорь внешних ключей).
func createUser(t *testing.T, db *sql.DB, id int, name string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"INSERT INTO users (id, name) VALUES ($1, $2)", int64(id), name); err != nil {
		t.Fatalf("create user %d: %v", id, err)
	}
}

// createProfile вставляет профиль пользователя с версией по умолчанию.
func createProfile(t *testing.T, db *sql.DB, userID int) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		"INSERT INTO profiles (user_id) VALUES ($1)", int64(userID)); err != nil {
		t.Fatalf("create profile %d: %v", userID, err)
	}
}
