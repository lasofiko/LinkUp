package config

import (
	"testing"
	"time"
)

func TestLoadStoreDefaults(t *testing.T) {
	t.Setenv("LINKUP_STORE", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("MIGRATIONS_DIR", "")
	t.Setenv("DB_MAX_OPEN_CONNS", "")
	t.Setenv("DB_MAX_IDLE_CONNS", "")
	t.Setenv("DB_CONN_MAX_LIFETIME", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Store.Backend != "memory" {
		t.Errorf("Store.Backend=%q, want memory", cfg.Store.Backend)
	}
	if cfg.Store.DatabaseURL == "" {
		t.Error("Store.DatabaseURL must have a default")
	}
	if cfg.Store.MigrationsDir != "migrations" {
		t.Errorf("Store.MigrationsDir=%q", cfg.Store.MigrationsDir)
	}
	if cfg.Store.MaxOpenConns != 10 || cfg.Store.MaxIdleConns != 5 {
		t.Errorf("pool conns: open=%d idle=%d, want 10/5", cfg.Store.MaxOpenConns, cfg.Store.MaxIdleConns)
	}
	if cfg.Store.ConnMaxLifetime != 30*time.Minute {
		t.Errorf("Store.ConnMaxLifetime=%s, want 30m", cfg.Store.ConnMaxLifetime)
	}
}

func TestLoadStorePostgres(t *testing.T) {
	t.Setenv("LINKUP_STORE", "postgres")
	t.Setenv("DATABASE_URL", "postgres://example:5432/db")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Store.Backend != "postgres" || cfg.Store.DatabaseURL != "postgres://example:5432/db" {
		t.Errorf("Store: %+v", cfg.Store)
	}
}

func TestLoadStorePoolSettings(t *testing.T) {
	t.Setenv("DB_MAX_OPEN_CONNS", "25")
	t.Setenv("DB_MAX_IDLE_CONNS", "7")
	t.Setenv("DB_CONN_MAX_LIFETIME", "5m")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Store.MaxOpenConns != 25 || cfg.Store.MaxIdleConns != 7 {
		t.Errorf("pool conns: open=%d idle=%d, want 25/7", cfg.Store.MaxOpenConns, cfg.Store.MaxIdleConns)
	}
	if cfg.Store.ConnMaxLifetime != 5*time.Minute {
		t.Errorf("Store.ConnMaxLifetime=%s, want 5m", cfg.Store.ConnMaxLifetime)
	}
}

func TestLoadStoreRejectsUnknownBackend(t *testing.T) {
	t.Setenv("LINKUP_STORE", "redis")

	if _, err := Load(); err == nil {
		t.Fatal("expected error for unknown backend")
	}
}

func TestLoadStoreRejectsInvalidPoolSettings(t *testing.T) {
	for _, tt := range []struct {
		key   string
		value string
	}{
		{"DB_MAX_OPEN_CONNS", "0"},
		{"DB_MAX_OPEN_CONNS", "many"},
		{"DB_MAX_IDLE_CONNS", "-1"},
		{"DB_CONN_MAX_LIFETIME", "0s"},
		{"DB_CONN_MAX_LIFETIME", "soon"},
	} {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			t.Setenv(tt.key, tt.value)
			if _, err := Load(); err == nil {
				t.Fatalf("expected error for %s=%s", tt.key, tt.value)
			}
		})
	}
}
