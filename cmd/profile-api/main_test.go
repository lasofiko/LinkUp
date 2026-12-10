package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/lasofiko/LinkUp/internal/config"
)

func TestNewProfileAPIServerUsesHTTPConfig(t *testing.T) {
	cfg := config.HTTPConfig{
		Address:           "127.0.0.1:18081",
		ReadHeaderTimeout: 700 * time.Millisecond,
		ReadTimeout:       3 * time.Second,
		WriteTimeout:      4 * time.Second,
		IdleTimeout:       45 * time.Second,
		ShutdownTimeout:   9 * time.Second,
	}
	h := http.NewServeMux()
	server := newProfileAPIServer(cfg, h)

	if server.Addr != cfg.Address ||
		server.Handler != h ||
		server.ReadHeaderTimeout != cfg.ReadHeaderTimeout ||
		server.ReadTimeout != cfg.ReadTimeout ||
		server.WriteTimeout != cfg.WriteTimeout ||
		server.IdleTimeout != cfg.IdleTimeout {
		t.Fatalf("HTTP server did not use configured settings: %+v", server)
	}
}
