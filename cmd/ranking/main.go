package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lasofiko/LinkUp/internal/ranking"
	pb "github.com/lasofiko/LinkUp/internal/ranking/pb"
	"google.golang.org/grpc"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	addr := os.Getenv("RANKING_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8082"
	}
	timeout := 5 * time.Second
	if raw := os.Getenv("RANKING_SHUTDOWN_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return fmt.Errorf("invalid RANKING_SHUTDOWN_TIMEOUT %q", raw)
		}
		timeout = d
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen ranking: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := grpc.NewServer(grpc.MaxRecvMsgSize(64 << 10))
	pb.RegisterRankingServer(server, ranking.Service{})
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	log.Printf("ranking gRPC listening on %s", listener.Addr())
	select {
	case err := <-served:
		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}
		return fmt.Errorf("ranking serve: %w", err)
	case <-ctx.Done():
		// A separate deadline is needed because signal canceled the parent context.
		graceful := make(chan struct{})
		go func() { server.GracefulStop(); close(graceful) }()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-graceful:
		case <-timer.C:
			server.Stop()
			<-graceful
		}
		if err := <-served; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return fmt.Errorf("ranking serve during shutdown: %w", err)
		}
		return nil
	}
}
