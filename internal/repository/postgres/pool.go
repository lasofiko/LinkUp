package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// PoolConfig — настройки пула соединений database/sql.
type PoolConfig struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// DefaultPoolConfig возвращает настройки пула по умолчанию.
func DefaultPoolConfig() PoolConfig {
	return PoolConfig{
		MaxOpenConns:    10,
		MaxIdleConns:    5,
		ConnMaxLifetime: 30 * time.Minute,
	}
}

// OpenDB валидирует настройки пула и создаёт *sql.DB без обращения к БД.
// Вызывающий код обязан закрыть пул (самостоятельно или через cleanup-стек).
func OpenDB(databaseURL string, poolConfig PoolConfig) (*sql.DB, error) {
	if poolConfig.MaxOpenConns <= 0 {
		return nil, fmt.Errorf("pool MaxOpenConns must be positive, got %d", poolConfig.MaxOpenConns)
	}
	if poolConfig.MaxIdleConns <= 0 || poolConfig.MaxIdleConns > poolConfig.MaxOpenConns {
		return nil, fmt.Errorf("pool MaxIdleConns must be in (0, MaxOpenConns], got %d", poolConfig.MaxIdleConns)
	}
	if poolConfig.ConnMaxLifetime <= 0 {
		return nil, fmt.Errorf("pool ConnMaxLifetime must be positive, got %s", poolConfig.ConnMaxLifetime)
	}

	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, redactError(fmt.Errorf("open database: %w", err), databaseURL)
	}
	db.SetMaxOpenConns(poolConfig.MaxOpenConns)
	db.SetMaxIdleConns(poolConfig.MaxIdleConns)
	db.SetConnMaxLifetime(poolConfig.ConnMaxLifetime)
	return db, nil
}

// NewDB создаёт переиспользуемый пул соединений database/sql поверх
// драйвера pgx и сразу проверяет доступность БД. Пул один на процесс,
// потокобезопасен; все репозитории работают через него. Закрывается
// один раз при shutdown (Close владельца пула в cmd/linkup).
func NewDB(ctx context.Context, databaseURL string, poolConfig PoolConfig) (*sql.DB, error) {
	db, err := OpenDB(databaseURL, poolConfig)
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, redactError(fmt.Errorf("ping database: %w", err), databaseURL)
	}
	return db, nil
}

// WaitForDB ждёт доступности PostgreSQL в пределах budget. Соединения
// проверяются через PingContext; ошибки БД в лог/ответ не возвращают
// пароль из DSN.
func WaitForDB(ctx context.Context, db *sql.DB, budget, interval time.Duration) error {
	if budget <= 0 {
		return fmt.Errorf("db wait budget must be positive, got %s", budget)
	}
	if interval <= 0 {
		return fmt.Errorf("db wait interval must be positive, got %s", interval)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	var lastErr error
	for {
		probeCtx, probeCancel := context.WithTimeout(ctx, min(interval, time.Second))
		lastErr = db.PingContext(probeCtx)
		probeCancel()
		if lastErr == nil {
			return nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if lastErr != nil {
				return fmt.Errorf("wait for database: %w", errors.Join(ctx.Err(), lastErr))
			}
			return fmt.Errorf("wait for database: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

var keywordPasswordRE = regexp.MustCompile(`(?i)\b(password|pass|passwd)\s*=\s*('[^']*'|"[^"]*"|\S+)`)

// RedactDSN убирает пароль из строки подключения PostgreSQL (как URL,
// так и keyword-формата host=... password=...).
func RedactDSN(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		if u.User != nil {
			if _, ok := u.User.Password(); ok {
				u.User = url.User(u.User.Username())
			}
		}
		return u.String()
	}
	return keywordPasswordRE.ReplaceAllString(raw, "${1}=[REDACTED]")
}

// redactError убирает пароль из текста ошибки: драйвер может включать
// DSN в сообщение об ошибке разбора конфигурации или подключения.
func redactError(err error, rawDSN string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if redacted := RedactDSN(rawDSN); redacted != rawDSN {
		msg = strings.ReplaceAll(msg, rawDSN, redacted)
	}
	var passwords []string
	if u, parseErr := url.Parse(rawDSN); parseErr == nil && u.User != nil {
		if pass, ok := u.User.Password(); ok && pass != "" {
			passwords = append(passwords, pass)
		}
	}
	for _, match := range keywordPasswordRE.FindAllStringSubmatch(rawDSN, -1) {
		pass := match[2]
		if len(pass) >= 2 && (pass[0] == '\'' || pass[0] == '"') {
			pass = pass[1 : len(pass)-1]
		}
		if pass != "" {
			passwords = append(passwords, pass)
		}
	}
	for _, pass := range passwords {
		msg = strings.ReplaceAll(msg, pass, "[REDACTED]")
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}
