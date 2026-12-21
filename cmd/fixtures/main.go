// fixtures загружает детерминированный набор фикстур приёмки в БД.
// Отдельная команда: backend не заполняет данные автоматически при старте.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/lasofiko/LinkUp/internal/demodata"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fixtures failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	var timeout time.Duration
	var demoOnly bool
	flag.DurationVar(&timeout, "timeout", 30*time.Second, "общий бюджет ожидания БД и загрузки фикстур")
	flag.BoolVar(&demoOnly, "demo-only", false, "загрузить только демопользователей и профили")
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
	if err := postgres.CheckSchema(ctx, db); err != nil {
		return fmt.Errorf("schema check: %w", err)
	}
	if err := postgres.SeedUsers(ctx, db, demodata.Users); err != nil {
		return err
	}
	if err := postgres.SeedProfiles(ctx, db, demodata.Profiles); err != nil {
		return err
	}
	if demoOnly {
		slog.Info("demo users and profiles loaded")
		return nil
	}
	if err := postgres.SeedFixtures(ctx, db); err != nil {
		return err
	}
	slog.Info("acceptance fixtures loaded", slog.Int("anchor_user_id", postgres.FixtureSuitableID))
	return nil
}
