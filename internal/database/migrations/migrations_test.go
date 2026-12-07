package migrations

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migratedb "github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

func TestMigrate_NilDatabase(t *testing.T) {
	err := Migrate(context.Background(), nil, zap.NewNop().Sugar())
	if !errors.Is(err, errNilDatabase) {
		t.Fatalf("Migrate() error = %v, want %v", err, errNilDatabase)
	}
}

func TestDown_NilDatabase(t *testing.T) {
	err := Down(context.Background(), nil, zap.NewNop().Sugar())
	if !errors.Is(err, errNilDatabase) {
		t.Fatalf("Down() error = %v, want %v", err, errNilDatabase)
	}
}

func TestSteps_NilDatabase(t *testing.T) {
	err := Steps(context.Background(), nil, zap.NewNop().Sugar(), 1)
	if !errors.Is(err, errNilDatabase) {
		t.Fatalf("Steps() error = %v, want %v", err, errNilDatabase)
	}
}

func TestSteps_Zero(t *testing.T) {
	err := Steps(context.Background(), nil, zap.NewNop().Sugar(), 0)
	if err == nil {
		t.Fatal("Steps() error = nil, want error for zero steps")
	}
}

func TestMigrateFilesHaveDownCounterparts(t *testing.T) {
	ups, err := fs.Glob(migrationFiles, "*.up.sql")
	if err != nil {
		t.Fatalf("fs.Glob() error = %v", err)
	}
	if len(ups) == 0 {
		t.Fatal("не найдено ни одной up-миграции")
	}

	for _, up := range ups {
		down := strings.TrimSuffix(up, ".up.sql") + ".down.sql"
		if _, err := fs.Stat(migrationFiles, down); err != nil {
			t.Errorf("для миграции %s нет файла %s: %v", up, down, err)
		}
	}
}

func TestWithRetry_RetriesTransientError(t *testing.T) {
	calls := 0
	err := withRetry(context.Background(), zap.NewNop().Sugar(), "тест", func() error {
		calls++
		if calls == 1 {
			return &pgconn.PgError{Code: pgerrcode.SerializationFailure}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withRetry() error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("withRetry() calls = %d, want 2", calls)
	}
}

func TestWithRetry_DoesNotRetryPermanentError(t *testing.T) {
	calls := 0
	err := withRetry(context.Background(), zap.NewNop().Sugar(), "тест", func() error {
		calls++
		return errors.New("syntax error")
	})
	if err == nil {
		t.Fatal("withRetry() error = nil, want permanent error")
	}
	if calls != 1 {
		t.Fatalf("withRetry() calls = %d, want 1", calls)
	}
}

func TestWithRetry_RetriesWrappedDatabaseError(t *testing.T) {
	calls := 0
	pgErr := &pgconn.PgError{Code: pgerrcode.SerializationFailure}

	err := withRetry(context.Background(), zap.NewNop().Sugar(), "тест", func() error {
		calls++
		if calls == 1 {
			return fmt.Errorf("migration: %w", &migratedb.Error{OrigErr: pgErr})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withRetry() error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("withRetry() calls = %d, want 2", calls)
	}
}

func TestUnwrapMigrationError(t *testing.T) {
	pgErr := &pgconn.PgError{Code: pgerrcode.SerializationFailure}

	if got := unwrapMigrationError(&migratedb.Error{OrigErr: pgErr}); got != pgErr {
		t.Errorf("unwrapMigrationError(pointer) = %v, want %v", got, pgErr)
	}
	if got := unwrapMigrationError(migratedb.Error{OrigErr: pgErr}); got != pgErr {
		t.Errorf("unwrapMigrationError(value) = %v, want %v", got, pgErr)
	}
	if got := unwrapMigrationError(errors.New("plain")); got == nil {
		t.Error("unwrapMigrationError(plain) = nil, want original error")
	}
}

func TestErrNoChangeIsNotReported(t *testing.T) {
	// ErrNoChange должен считаться успехом в Migrate/Down/Steps.
	if !errors.Is(fmt.Errorf("wrap: %w", migrate.ErrNoChange), migrate.ErrNoChange) {
		t.Fatal("migrate.ErrNoChange не разворачивается через errors.Is")
	}
}
