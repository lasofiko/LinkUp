package postgres

import (
	"context"
	"database/sql"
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

	if got := mapCommitError(nil); got != nil {
		t.Fatalf("mapCommitError(nil) = %v", got)
	}

	if got := mapCommitError(sql.ErrTxDone); !errors.Is(got, sql.ErrTxDone) || repository.IsCommitUnknown(got) {
		t.Fatalf("ErrTxDone must pass through without commit-unknown: %v", got)
	}

	for _, err := range []error{io.EOF, &net.DNSError{IsTimeout: true}, errors.New("connection reset")} {
		got := mapCommitError(fmt.Errorf("commit: %w", err))
		if !repository.IsCommitUnknown(got) {
			t.Fatalf("IsCommitUnknown(%v) = false, want true", got)
		}
		if !errors.Is(got, err) {
			t.Fatalf("mapCommitError must keep the original error in the chain: %v", got)
		}
		if repository.IsTemporary(got) {
			t.Fatalf("commit outcome unknown must not be classified as temporary: %v", got)
		}
	}
}
