package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testPool возвращает пул к отдельной тестовой БД, применяет миграции
// и очищает таблицы. Если БД недоступна (не поднят docker compose),
// тест пропускается, а не падает. Тесты не используют t.Parallel():
// они работают с общей тестовой БД и сбрасывают её перед сценарием.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	url := os.Getenv("LINKUP_TEST_DATABASE_URL")
	if url == "" {
		url = "postgres://postgres:postgres@localhost:5432/linkup_test?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := NewPool(ctx, url)
	if err != nil {
		t.Skipf("test database is not available: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := Migrate(ctx, pool, "../../../migrations"); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if _, err := pool.Exec(context.Background(),
		"TRUNCATE likes, pair_blocks, matches, users RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("reset tables: %v", err)
	}
	return pool
}

// createUser вставляет пользователя с явным id, чтобы тестовые фикстуры
// совпадали с id в memory-хранилищах (users — якорь внешних ключей).
func createUser(t *testing.T, pool *pgxpool.Pool, id int, name string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		"INSERT INTO users (id, name) VALUES ($1, $2)", int64(id), name); err != nil {
		t.Fatalf("create user %d: %v", id, err)
	}
}
