package config

import "fmt"

// StoreConfig — выбор хранилища состояния пар (лайки, блокировки, match).
// memory — in-memory store для локальной разработки и демо;
// postgres — PostgreSQL с миграциями и пулом соединений.
type StoreConfig struct {
	Backend       string
	DatabaseURL   string
	MigrationsDir string
}

func loadStore() (StoreConfig, error) {
	backend := envString("LINKUP_STORE", "memory")
	switch backend {
	case "memory", "postgres":
	default:
		return StoreConfig{}, fmt.Errorf("LINKUP_STORE: want memory or postgres, got %q", backend)
	}

	return StoreConfig{
		Backend:       backend,
		DatabaseURL:   envString("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/linkup?sslmode=disable"),
		MigrationsDir: envString("MIGRATIONS_DIR", "migrations"),
	}, nil
}
