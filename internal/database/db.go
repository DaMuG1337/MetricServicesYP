package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.uber.org/zap"
)

const (
	// MaxAttempts — первая попытка и три дополнительных повтора.
	MaxAttempts   = 4
	dbPingTimeout = 2 * time.Second
)

// RetryDelays — задержки после первой, второй и третьей неудачных попыток.
var RetryDelays = [3]time.Duration{1 * time.Second, 3 * time.Second, 5 * time.Second}

func NewBD(ctx context.Context, dsn string, logger *zap.SugaredLogger) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}

	var lastErr error

	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, dbPingTimeout)
		err := db.PingContext(pingCtx)
		cancel()

		if err == nil {
			return db, nil
		}

		lastErr = err

		if !isRetriableDBError(err) || attempt == MaxAttempts {
			break
		}

		logger.Warnw("БД пока недоступна", "попытка", attempt, "error", err)

		if err := waitRetry(ctx, attempt); err != nil {
			lastErr = err
			break
		}
	}

	db.Close()
	return nil, lastErr
}

func waitRetry(ctx context.Context, attempt int) error {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(RetryDelays) {
		attempt = len(RetryDelays)
	}

	delay := RetryDelays[attempt-1]

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isRetriableDBError(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsTimeout || dnsErr.IsTemporary || dnsErr.IsNotFound
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case pgerrcode.SerializationFailure,
			pgerrcode.DeadlockDetected,
			pgerrcode.AdminShutdown,
			pgerrcode.CrashShutdown,
			pgerrcode.CannotConnectNow,
			pgerrcode.TooManyConnections:
			return true
		}
		return pgerrcode.IsConnectionException(pgErr.Code)
	}

	return false
}

func IsRetriableDBError(err error) bool {
	return isRetriableDBError(err)
}

func WaitRetry(ctx context.Context, attempt int) error {
	return waitRetry(ctx, attempt)
}
