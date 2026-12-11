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
	"time"

	"github.com/lasofiko/LinkUp/internal/config"
	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/handler"
	"github.com/lasofiko/LinkUp/internal/interaction"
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

	app, err := newApp(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer func() {
		if err := app.close(); err != nil {
			logger.Warn("cleanup completed with errors", slog.Any("error", err))
		}
	}()

	server := &http.Server{
		Addr:              cfg.LinkUp.Address,
		Handler:           app.handler,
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

		if err := shutdown(server, app.admission, cfg.LinkUp.ShutdownTimeout); err != nil {
			logger.Warn("grace period exceeded, forcing server close", slog.Any("error", err))
			return fmt.Errorf("linkup graceful shutdown: %w", err)
		}

		if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("linkup server: %w", err)
		}

		logger.Info("LinkUp stopped")
		return nil
	}
}

func shutdown(server *http.Server, admission *handler.Admission, timeout time.Duration) error {
	admission.Drain()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
		return err
	}
	return nil
}

var demoUsers = []domain.User{
	{ID: 1, Name: "Соня"},
	{ID: 2, Name: "Арина"},
	{ID: 3, Name: "Ваня"},
	{ID: 4, Name: "Оля"},
	{ID: 5, Name: "Demo"},
}

var demoProfiles = []domain.Profile{
	{UserID: 1, City: "Moscow", Interests: []domain.Interest{"Go", "Music"}, Available: true, Version: 1},
	{UserID: 2, City: "Moscow", Interests: []domain.Interest{"Go"}, Available: true, Version: 1},
	{UserID: 3, City: "Moscow", Available: false, Version: 1},
	{UserID: 4, City: "Moscow", Interests: []domain.Interest{"Chess"}, Available: true, Version: 1},
	{UserID: 5, City: "Moscow", Interests: []domain.Interest{"Chess"}, Available: true, Version: 1},
}

// pairCommands — полный набор операций хранилища пар, нужный серверу:
// чтение/запись состояния, атомарный Update и команда блокировки.
// Его реализуют и memory.PairStore, и postgres.PairStore.
type pairCommands interface {
	interaction.Store
	interaction.Commander
	usecase.BlockStore
}
