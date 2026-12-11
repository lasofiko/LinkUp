// migrate применяет SQL-миграции (-check только проверяет наличие схемы).
// Отдельная команда: backend не применяет миграции автоматически при старте.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func main() {
	if err := run(); err != nil {
		slog.Error("migrate failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	var dir string
	var check bool
	var timeout time.Duration
	flag.StringVar(&dir, "dir", envOr("MIGRATIONS_DIR", "migrations"), "каталог с SQL-миграциями")
	flag.BoolVar(&check, "check", false, "только проверить наличие схемы, не применять миграции")
	flag.DurationVar(&timeout, "timeout", 30*time.Second, "общий бюджет ожидания БД и миграций")
	flag.Parse()

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	db, err := postgres.OpenDB(databaseURL, postgres.DefaultPoolConfig())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if err := postgres.WaitForDB(ctx, db, timeout, 500*time.Millisecond); err != nil {
		return err
	}

	if check {
		if err := postgres.CheckSchema(ctx, db); err != nil {
			return fmt.Errorf("schema check: %w", err)
		}
		slog.Info("schema is present")
		return nil
	}

	if err := postgres.Migrate(ctx, db, dir); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	slog.Info("migrations applied", slog.String("dir", dir))
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
