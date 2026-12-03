package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.uber.org/zap"
)

const (
	dbConnectMaxAttempts = 5
	dbPingTimeout        = 2 * time.Second
	dbRetryBaseDelay     = 500 * time.Millisecond
	dbRetryMaxDelay      = 5 * time.Second
)

func NewBD(ctx context.Context, dsn string, logger *zap.SugaredLogger) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		logger.Errorw("Ошибка открытия БД", "error", err)
		return nil, err
	}

	var lastErr error

	for attempt := 1; attempt <= dbConnectMaxAttempts; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, dbPingTimeout)
		err := db.PingContext(pingCtx)
		cancel()

		if err == nil {
			return db, nil
		}

		lastErr = err
		logger.Warnw("БД пока недоступна", "попытка", attempt, "error", err)

		if !isRetriableDBError(err) || attempt == dbConnectMaxAttempts {
			break
		}

		if err := waitRetry(ctx, attempt); err != nil {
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

	delay := dbRetryBaseDelay * time.Duration(1<<(attempt-1))
	if delay > dbRetryMaxDelay {
		delay = dbRetryMaxDelay
	}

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
		case "40001", "40P01", "57P01", "57P02", "57P03", "53300":
			return true
		}
		return strings.HasPrefix(pgErr.Code, "08")
	}

	return false
}

func IsRetriableDBError(err error) bool {
	return isRetriableDBError(err)
}

func WaitRetry(ctx context.Context, attempt int) error {
	return waitRetry(ctx, attempt)
}
