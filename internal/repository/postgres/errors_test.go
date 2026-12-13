package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/repository"
)

func TestMapError(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name          string
		err           error
		wantTemporary bool
		wantSame      bool
	}{
		{"nil", nil, false, true},
		{"serialization failure", &pgconn.PgError{Code: "40001"}, true, false},
		{"deadlock", &pgconn.PgError{Code: "40P01"}, true, false},
		{"lock not available", &pgconn.PgError{Code: "55P03"}, true, false},
		{"too many connections", &pgconn.PgError{Code: "53300"}, true, false},
		{"wrapped pg temporary", fmt.Errorf("exec: %w", &pgconn.PgError{Code: "40001"}), true, false},
		{"unique violation stays domain", &pgconn.PgError{Code: "23505"}, false, true},
		{"check violation stays domain", &pgconn.PgError{Code: "23514"}, false, true},
		{"network error", &net.DNSError{IsTimeout: true}, true, false},
		{"unexpected EOF", io.ErrUnexpectedEOF, true, false},
		{"connection done", sql.ErrConnDone, true, false},
		{"bad driver connection", driver.ErrBadConn, true, false},
		{"context canceled passes through", context.Canceled, false, true},
		{"context deadline passes through", context.DeadlineExceeded, false, true},
		{"unknown error passes through", errors.New("boom"), false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mapError(tt.err)
			if tt.err == nil {
				if got != nil {
					t.Fatalf("mapError(nil) = %v", got)
				}
				return
			}
			if repository.IsTemporary(got) != tt.wantTemporary {
				t.Fatalf("IsTemporary(%v) = %v, want %v", got, !tt.wantTemporary, tt.wantTemporary)
			}
			if tt.wantSame && !errors.Is(got, tt.err) {
				t.Fatalf("mapError(%v) = %v, want the same error", tt.err, got)
			}
			if !tt.wantSame && !errors.Is(got, tt.err) {
				t.Fatalf("mapError must keep the original error in the chain: %v", got)
			}
		})
	}
}

func TestMapCommitError(t *testing.T) {
	t.Parallel()

	if got := mapCommitError(context.Background(), nil); got != nil {
		t.Fatalf("mapCommitError(nil) = %v", got)
	}

	// database/sql подтвердил, что транзакция уже завершена.
	if got := mapCommitError(context.Background(), sql.ErrTxDone); !errors.Is(got, sql.ErrTxDone) ||
		!repository.IsAborted(got) || repository.IsCommitUnknown(got) {
		t.Fatalf("ErrTxDone must be confirmed rollback, not commit-unknown: %v", got)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := mapCommitError(canceledCtx, io.EOF); !repository.IsCommitUnknown(got) ||
		!errors.Is(got, io.EOF) || repository.IsAborted(got) {
		t.Fatalf("a canceled context cannot confirm rollback after COMMIT loses its response: %v", got)
	}
	for _, err := range []error{
		context.Canceled,
		fmt.Errorf("driver timed out awaiting COMMIT: %w", context.DeadlineExceeded),
	} {
		if got := mapCommitError(canceledCtx, err); !repository.IsCommitUnknown(got) || repository.IsAborted(got) {
			t.Fatalf("cancellation while awaiting COMMIT must stay unknown: %v", got)
		}
	}
	for _, err := range []error{context.DeadlineExceeded, beforeSendError{context.Canceled}} {
		if got := mapCommitError(canceledCtx, err); !repository.IsAborted(got) || repository.IsCommitUnknown(got) {
			t.Fatalf("known cancellation before sending COMMIT must be an abort: %v", got)
		}
	}
	for _, err := range []error{driver.ErrBadConn, beforeSendError{io.EOF}} {
		if got := mapCommitError(context.Background(), err); !repository.IsTemporary(got) || repository.IsCommitUnknown(got) {
			t.Fatalf("connection failure before sending COMMIT must be retryable: %v", got)
		}
	}
	for _, code := range []string{"40001", "40P01"} {
		if got := mapCommitError(context.Background(), &pgconn.PgError{Code: code}); !repository.IsTemporary(got) || repository.IsCommitUnknown(got) {
			t.Fatalf("COMMIT SQLSTATE %s must be retryable: %v", code, got)
		}
	}

	// Активный контекст + ошибка соединения при COMMIT: исход неизвестен.
	for _, err := range []error{io.EOF, &net.DNSError{IsTimeout: true}, errors.New("connection reset")} {
		got := mapCommitError(context.Background(), fmt.Errorf("commit: %w", err))
		if !repository.IsCommitUnknown(got) || repository.IsAborted(got) {
			t.Fatalf("IsCommitUnknown(%v) = false, want true", got)
		}
		if !errors.Is(got, err) {
			t.Fatalf("mapCommitError must keep the original error in the chain: %v", got)
		}
		if got := mapError(got); repository.IsTemporary(got) {
			t.Fatalf("commit outcome unknown must stay non-retryable after wrapping: %v", got)
		}
	}
}

type beforeSendError struct{ error }

func (e beforeSendError) Unwrap() error   { return e.error }
func (beforeSendError) SafeToRetry() bool { return true }

func TestMapErrorSQLStates(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"08006", "08001", "57P01", "57P03", "40001", "40P01", "55P03", "53300"} {
		if got := mapError(&pgconn.PgError{Code: code}); !repository.IsTemporary(got) {
			t.Fatalf("SQLSTATE %s must be temporary, got %v", code, got)
		}
	}
	for _, code := range []string{"23505", "23503", "23514"} {
		if got := mapError(&pgconn.PgError{Code: code}); repository.IsTemporary(got) {
			t.Fatalf("integrity SQLSTATE %s must pass through, got %v", code, got)
		}
	}

	constraintErr := &pgconn.PgError{Code: "23514", ConstraintName: "profiles_version_positive"}
	if got := repository.SQLState(constraintErr); got != "23514" {
		t.Fatalf("SQLState = %q", got)
	}
	if got := repository.Constraint(constraintErr); got != "profiles_version_positive" {
		t.Fatalf("Constraint = %q", got)
	}
}
