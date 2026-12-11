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
		if err := app.close(); err != nil {
			return errors.Join(fmt.Errorf("linkup server: %w", err), err)
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("linkup server: %w", err)

	case <-ctx.Done():
		stop()
		logger.Info("shutdown signal received, draining active requests",
			slog.Duration("grace_period", cfg.LinkUp.ShutdownTimeout),
		)

		// Shutdown имеет собственный контекст (сигнал уже отменён).
		if err := shutdown(server, app, serverErrors, cfg.LinkUp.ShutdownTimeout); err != nil {
			logger.Warn("shutdown forced or completed with errors", slog.Any("error", err))
			return fmt.Errorf("linkup graceful shutdown: %w", err)
		}

		logger.Info("LinkUp stopped")
		return nil
	}
}

// shutdown выполняет упорядоченную остановку:
//  1. drain admission — новые запросы не принимаются, очередь отменяется;
//  2. ожидание активных handlers до timeout (по умолчанию 10s);
//  3. при истечении срока — принудительная отмена (server.Close);
//  4. ожидание фактического выхода HTTP-сервера;
//  5. остановка фонового monitor;
//  6. закрытие клиентов и пула БД.
func shutdown(server *http.Server, app *appRuntime, serverErrCh <-chan error, timeout time.Duration) error {
	app.admission.Drain()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var shutdownErr error
	if err := server.Shutdown(ctx); err != nil {
		shutdownErr = err
		// Принудительная отмена соединений не ждёт выхода handler-горутин:
		// дожидаемся их через Admission.Wait() перед закрытием зависимостей.
		_ = server.Close()
	}
	app.admission.Wait()
	if serverErrCh != nil {
		select {
		case err := <-serverErrCh:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				shutdownErr = errors.Join(shutdownErr, fmt.Errorf("http server exit: %w", err))
			}
		default:
		}
	}
	if err := app.stopMonitor(); err != nil {
		shutdownErr = errors.Join(shutdownErr, fmt.Errorf("stop monitor: %w", err))
	}
	if err := app.close(); err != nil {
		shutdownErr = errors.Join(shutdownErr, fmt.Errorf("close resources: %w", err))
	}
	return shutdownErr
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
