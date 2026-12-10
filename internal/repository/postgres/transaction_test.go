package postgres

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lasofiko/LinkUp/internal/domain"
	"github.com/lasofiko/LinkUp/internal/interaction"
	"github.com/lasofiko/LinkUp/internal/repository"
)

func TestTransactionErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		commit bool
		want   error
	}{
		{&pgconn.PgError{Code: "40001"}, false, domain.ErrTransactionRetryable},
		{&pgconn.PgError{Code: "40P01"}, true, domain.ErrTransactionRetryable},
		{io.EOF, true, domain.ErrCommitUnconfirmed},
		{&pgconn.PgError{Code: "40003"}, true, domain.ErrCommitUnconfirmed},
		{pgx.ErrTxCommitRollback, true, pgx.ErrTxCommitRollback},
		{io.EOF, false, io.EOF},
	} {
		if got := transactionError(tc.err, tc.commit); !errors.Is(got, tc.want) {
			t.Fatalf("transactionError(%v,%v)=%v, want %v", tc.err, tc.commit, got, tc.want)
		}
	}
}

// Real PostgreSQL rejects the SQL statement with a retryable SQLSTATE.
func TestPGTransactionRetryable(t *testing.T) {
	f := newPGFixture(t, 1, 2)
	ctx := context.Background()
	if _, err := f.db.ExecContext(ctx, `CREATE FUNCTION fail_retryable_like() RETURNS trigger AS $$
	BEGIN RAISE EXCEPTION 'retry transaction' USING ERRCODE = '40001'; END; $$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := f.db.ExecContext(context.Background(), "DROP TRIGGER IF EXISTS fail_retryable_like ON reactions"); err != nil {
			t.Error(err)
		}
		if _, err := f.db.ExecContext(context.Background(), "DROP FUNCTION IF EXISTS fail_retryable_like()"); err != nil {
			t.Error(err)
		}
	})
	if _, err := f.db.ExecContext(ctx, `CREATE TRIGGER fail_retryable_like BEFORE INSERT ON reactions
		FOR EACH ROW EXECUTE FUNCTION fail_retryable_like()`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.react.React(ctx, 1, 2); !errors.Is(err, repository.ErrTemporary) {
		t.Fatalf("expected transaction_retryable: %v", err)
	}
	if f.mustLoad(t) != (interaction.State{}) {
		t.Fatal("failed SQL statement changed the pair")
	}
}
