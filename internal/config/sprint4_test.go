package config

import "testing"

func TestLoadStoreDefaults(t *testing.T) {
	t.Setenv("LINKUP_STORE", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("MIGRATIONS_DIR", "")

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

func TestLoadStoreRejectsUnknownBackend(t *testing.T) {
	t.Setenv("LINKUP_STORE", "redis")

	if _, err := Load(); err == nil {
		t.Fatal("expected error for unknown backend")
	}
}
