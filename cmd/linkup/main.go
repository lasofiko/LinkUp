package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/lasofiko/LinkUp/internal/config"
	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/matching"
	"github.com/lasofiko/LinkUp/internal/profileclient"
	"github.com/lasofiko/LinkUp/internal/repository/memory"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
	"github.com/lasofiko/LinkUp/internal/usecase"
)

func main() {
	if err := run(); err != nil {
		slog.Error("LinkUp exited with error", slog.Any("error", err))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	// Контекст отменяется по SIGINT/SIGTERM — сигнал к graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	users := memory.NewUserRepository()
	for _, user := range demoUsers {
		if err := users.Create(user); err != nil {
			return fmt.Errorf("seed demo user %d: %w", user.ID, err)
		}
	}
	profiles := memory.NewProfiles(demoProfiles)

	pairStore, closeStore, err := newPairStore(ctx, cfg, logger)
	if err != nil {
		return err
	}
	// Пул PostgreSQL закрывается один раз при выходе из run(),
	// после остановки HTTP-сервера.
	defer closeStore()

	profileClient, err := profileclient.NewClient(
		cfg.ProfileBaseURL,
		&http.Client{Timeout: cfg.ProfileTimeout},
		cfg.ProfileMaxBody,
	)
	if err != nil {
		return fmt.Errorf("create profile API client: %w", err)
	}

	reactService := usecase.NewReactService(users, profileClient, pairStore)
	blockService := usecase.NewBlockService(users, pairStore)
	unlikeService := usecase.NewUnlikeService(users, pairStore)
	discoveryService := usecase.NewPairDiscoveryService(
		matching.NewDiscoveryService(profiles),
		pairStore,
	)

	mux := http.NewServeMux()
	mux.Handle("GET /v1/me/discovery", handler.DiscoveryHandler(discoveryService))
	mux.Handle("PUT /v1/me/likes/{targetID}", handler.LikeHandler(reactService))
	mux.Handle("DELETE /v1/me/likes/{targetID}", handler.UnlikeHandler(unlikeService))
	mux.Handle("GET /v1/me/pairs/{targetID}", handler.PairHandler(pairStore))
	mux.Handle("PUT /v1/me/blocks/{targetID}", handler.BlockHandler(blockService))

	var root http.Handler = mux
	root = handler.IdentityMiddleware(root)
	root = handler.TimeoutMiddleware(cfg.CommandTimeout)(root)
	root = handler.LoggingMiddleware(logger)(root)
	root = handler.RequestIDMiddleware(root)

	server := &http.Server{
		Addr:              cfg.LinkUp.Address,
		Handler:           root,
		ReadHeaderTimeout: cfg.LinkUp.ReadHeaderTimeout,
		ReadTimeout:       cfg.LinkUp.ReadTimeout,
		WriteTimeout:      cfg.LinkUp.WriteTimeout,
		IdleTimeout:       cfg.LinkUp.IdleTimeout,
	}

	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.ListenAndServe()
	}()

	logger.Info("LinkUp listening",
		slog.String("address", cfg.LinkUp.Address),
		slog.String("profile_base_url", cfg.ProfileBaseURL),
		slog.String("store_backend", cfg.Store.Backend),
		slog.Duration("command_timeout", cfg.CommandTimeout),
	)

	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("linkup server: %w", err)

	case <-ctx.Done():
		stop()
		logger.Info("shutdown signal received, draining active requests",
			slog.Duration("grace_period", cfg.LinkUp.ShutdownTimeout),
		)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.LinkUp.ShutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Warn("grace period exceeded, forcing server close", slog.Any("error", err))
			_ = server.Close()
			return fmt.Errorf("linkup graceful shutdown: %w", err)
		}

		if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("linkup server: %w", err)
		}

		logger.Info("LinkUp stopped")
		return nil
	}
}

var demoUsers = []domain.User{
	{ID: 1, Name: "Соня"},
	{ID: 2, Name: "Арина"},
	{ID: 3, Name: "Ваня"},
	{ID: 4, Name: "Оля"},
	{ID: 5, Name: "Demo"},
}

var demoProfiles = []domain.Profile{
	{UserID: 1, City: "Moscow", Interests: []domain.Interest{"Go", "Music"}, Available: true},
	{UserID: 2, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: true},
	{UserID: 3, City: "Moscow", Available: false},
	{UserID: 4, City: "Moscow", Available: true},
	{UserID: 5, City: "Moscow", Available: true},
}

// pairCommands — полный набор операций хранилища пар, нужный серверу:
// чтение/запись состояния (interaction.Store) и команда блокировки.
// Его реализуют и memory.PairStore, и postgres.PairStore.
type pairCommands interface {
	interaction.Store
	usecase.BlockStore
}

// newPairStore возвращает хранилище пар согласно конфигурации:
// in-memory (по умолчанию) или PostgreSQL с применением миграций
// и фикстурой демо-пользователей. closeStore закрывает пул соединений
// при shutdown (для memory — no-op).
func newPairStore(ctx context.Context, cfg config.Config, logger *slog.Logger) (pairCommands, func(), error) {
	if cfg.Store.Backend != "postgres" {
		return memory.NewPairStore(), func() {}, nil
	}

	pool, err := postgres.NewDB(ctx, cfg.Store.DatabaseURL, postgres.PoolConfig{
		MaxOpenConns:    cfg.Store.MaxOpenConns,
		MaxIdleConns:    cfg.Store.MaxIdleConns,
		ConnMaxLifetime: cfg.Store.ConnMaxLifetime,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := postgres.Migrate(ctx, pool, cfg.Store.MigrationsDir); err != nil {
		_ = pool.Close()
		return nil, nil, fmt.Errorf("apply migrations: %w", err)
	}
	if err := postgres.SeedUsers(ctx, pool, demoUsers); err != nil {
		_ = pool.Close()
		return nil, nil, fmt.Errorf("seed users: %w", err)
	}
	logger.Info("postgres pair store ready",
		slog.String("migrations_dir", cfg.Store.MigrationsDir),
	)
	return postgres.NewPairStore(pool), func() { _ = pool.Close() }, nil
}
