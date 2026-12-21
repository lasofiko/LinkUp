package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lasofiko/LinkUp/internal/config"
	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	httpCfg, err := config.LoadProfileAPIHTTP()
	if err != nil {
		return fmt.Errorf("load Profile API HTTP config: %w", err)
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required for Profile API")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startupCtx, cancelStartup := context.WithTimeout(ctx, 5*time.Second)
	db, err := postgres.NewDB(startupCtx, databaseURL, postgres.DefaultPoolConfig())
	cancelStartup()
	if err != nil {
		return fmt.Errorf("open Profile API database: %w", err)
	}
	defer func() { _ = db.Close() }()

	server := newProfileAPIServer(httpCfg,
		profilemock.NewHandlerWithSource(postgres.NewProfileRepository(db)))

	listener, err := net.Listen("tcp", httpCfg.Address)
	if err != nil {
		return fmt.Errorf("profile start API: %w", err)
	}

	serverErrors := make(chan error, 1)
	go func() { serverErrors <- server.Serve(listener) }()
	log.Printf("Profile API listening on %s", listener.Addr())

	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("profile API server: %w", err)

	case <-ctx.Done():
		stop()
		log.Println("Shutting down Profile API")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), httpCfg.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return fmt.Errorf("profile API shutdown: %w", err)
		}
		if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("profile API server: %w", err)
		}
		log.Println("Profile API stopped")
		return nil
	}
}

func newProfileAPIServer(cfg config.HTTPConfig, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.Address,
		Handler:           handler,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}
}
