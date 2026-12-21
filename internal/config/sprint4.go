package config

import (
	"fmt"
	"time"
)

// StoreConfig — выбор хранилища состояния пар (лайки, блокировки, match).
// memory — in-memory store для локальной разработки и демо;
// postgres — PostgreSQL с миграциями и пулом соединений.
type StoreConfig struct {
	Backend       string
	DatabaseURL   string
	MigrationsDir string

	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

func loadStore() (StoreConfig, error) {
	backend := envString("LINKUP_STORE", "memory")
	switch backend {
	case "memory", "postgres":
	default:
		return StoreConfig{}, fmt.Errorf("LINKUP_STORE: want memory or postgres, got %q", backend)
	}

	maxOpenConns, err := envInt("DB_MAX_OPEN_CONNS", 10)
	if err != nil {
		return StoreConfig{}, err
	}
	maxIdleConns, err := envInt("DB_MAX_IDLE_CONNS", 5)
	if err != nil {
		return StoreConfig{}, err
	}
	connMaxLifetime, err := envDuration("DB_CONN_MAX_LIFETIME", 30*time.Minute)
	if err != nil {
		return StoreConfig{}, err
	}

	return StoreConfig{
		Backend:         backend,
		DatabaseURL:     envString("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/linkup?sslmode=disable"),
		MigrationsDir:   envString("MIGRATIONS_DIR", "migrations"),
		MaxOpenConns:    maxOpenConns,
		MaxIdleConns:    maxIdleConns,
		ConnMaxLifetime: connMaxLifetime,
	}, nil
}
