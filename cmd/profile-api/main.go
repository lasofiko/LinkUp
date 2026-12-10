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

	"github.com/lasofiko/LinkUp/internal/profilemock"
	"github.com/lasofiko/LinkUp/internal/repository/postgres"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	address := os.Getenv("PROFILE_API_ADDR")
	if address == "" {
		address = "127.0.0.1:8081"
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

	server := &http.Server{
		Addr:              address,
		Handler:           profilemock.NewHandlerWithSource(postgres.NewProfileRepository(db)),
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	listener, err := net.Listen("tcp", address)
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
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
