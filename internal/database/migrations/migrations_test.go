package migrations

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

func TestMigrate_NilDatabase(t *testing.T) {
	err := Migrate(context.Background(), nil, zap.NewNop().Sugar())
	if err == nil {
		t.Fatal("Migrate() error = nil, want error for nil database")
	}
}

func TestMigrate_Success(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer database.Close()

	dir := migrationEntries(t)

	mock.ExpectBegin()
	expectMigrationExecs(mock, dir)
	mock.ExpectCommit()

	if err := Migrate(context.Background(), database, zap.NewNop().Sugar()); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestMigrate_RetriesTransientBeginError(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer database.Close()

	dir := migrationEntries(t)

	mock.ExpectBegin().WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectBegin()
	expectMigrationExecs(mock, dir)
	mock.ExpectCommit()

	if err := Migrate(context.Background(), database, zap.NewNop().Sugar()); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestMigrate_RetriesTransientExecErrorAndRollsBack(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer database.Close()

	dir := migrationEntries(t)
	if len(dir) == 0 {
		t.Fatal("no migration files found")
	}

	mock.ExpectBegin()
	mock.ExpectExec("(?s).*").WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectRollback()

	mock.ExpectBegin()
	expectMigrationExecs(mock, dir)
	mock.ExpectCommit()

	if err := Migrate(context.Background(), database, zap.NewNop().Sugar()); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestMigrate_DoesNotRetryPermanentError(t *testing.T) {
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer database.Close()

	mock.ExpectBegin().WillReturnError(errors.New("syntax error"))

	err = Migrate(context.Background(), database, zap.NewNop().Sugar())
	if err == nil {
		t.Fatal("Migrate() error = nil, want permanent error")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func migrationEntries(t *testing.T) []fs.DirEntry {
	t.Helper()

	dir, err := migrationFiles.ReadDir(".")
	if err != nil {
		t.Fatalf("migrationFiles.ReadDir() error = %v", err)
	}
	return dir
}

func expectMigrationExecs(mock sqlmock.Sqlmock, dir []fs.DirEntry) {
	for range dir {
		mock.ExpectExec("(?s).*").WillReturnResult(sqlmock.NewResult(0, 0))
	}
}
