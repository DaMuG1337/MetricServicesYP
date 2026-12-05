package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

func TestIsRetriableDBError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "bad conn", err: driver.ErrBadConn, want: true},
		{name: "connection done", err: sql.ErrConnDone, want: true},
		{name: "eof", err: io.EOF, want: true},
		{name: "unexpected eof", err: io.ErrUnexpectedEOF, want: true},
		{name: "deadline exceeded", err: context.DeadlineExceeded, want: true},
		{name: "context canceled", err: context.Canceled, want: false},
		{name: "wrapped bad conn", err: fmt.Errorf("ping: %w", driver.ErrBadConn), want: true},
		{
			name: "network op error",
			err: &net.OpError{
				Op:  "dial",
				Net: "tcp",
				Err: errors.New("connection refused"),
			},
			want: true,
		},
		{name: "dns timeout", err: &net.DNSError{IsTimeout: true}, want: true},
		{name: "dns temporary", err: &net.DNSError{IsTemporary: true}, want: true},
		{name: "dns not found", err: &net.DNSError{IsNotFound: true}, want: true},
		{name: "postgres serialization", err: &pgconn.PgError{Code: pgerrcode.SerializationFailure}, want: true},
		{name: "postgres deadlock", err: &pgconn.PgError{Code: pgerrcode.DeadlockDetected}, want: true},
		{name: "postgres admin shutdown", err: &pgconn.PgError{Code: pgerrcode.AdminShutdown}, want: true},
		{name: "postgres crash shutdown", err: &pgconn.PgError{Code: pgerrcode.CrashShutdown}, want: true},
		{name: "postgres cannot connect now", err: &pgconn.PgError{Code: pgerrcode.CannotConnectNow}, want: true},
		{name: "postgres too many connections", err: &pgconn.PgError{Code: pgerrcode.TooManyConnections}, want: true},
		{name: "postgres connection exception", err: &pgconn.PgError{Code: pgerrcode.ConnectionFailure}, want: true},
		{name: "postgres auth failed", err: &pgconn.PgError{Code: pgerrcode.InvalidPassword}, want: false},
		{name: "postgres unique violation", err: &pgconn.PgError{Code: pgerrcode.UniqueViolation}, want: false},
		{name: "ordinary", err: errors.New("syntax error"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isRetriableDBError(tt.err); got != tt.want {
				t.Fatalf("isRetriableDBError() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWaitRetry(t *testing.T) {
	t.Run("returns error when context is canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := waitRetry(ctx, 1); !errors.Is(err, context.Canceled) {
			t.Fatalf("waitRetry() error = %v, want context.Canceled", err)
		}
	})

	t.Run("returns deadline when context expires before delay", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()

		if err := waitRetry(ctx, 5); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waitRetry() error = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestNewBD_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	database, err := NewBD(ctx, "postgres://user:pass@127.0.0.1:1/test?sslmode=disable", zap.NewNop().Sugar())
	if database != nil {
		database.Close()
		t.Fatal("NewBD() returned non-nil database on canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("NewBD() error = %v, want context.Canceled", err)
	}
}
