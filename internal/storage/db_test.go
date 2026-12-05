package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/DaMuG1337/MetricServices/internal/models"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

func TestUpdateMetrics_Success(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectBegin()
	gaugeStmt, counterStmt := expectUpdateMetricsStatements(mock)
	gaugeStmt.ExpectExec().
		WithArgs("Alloc", models.Gauge, 1.5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	counterStmt.ExpectExec().
		WithArgs("PollCount", models.Counter, int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := s.UpdateMetrics(context.Background(), []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(1.5)},
		{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(2)},
	})
	if err != nil {
		t.Fatalf("UpdateMetrics() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateMetrics_RetriesTransientBeginError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectBegin().WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})

	mock.ExpectBegin()
	gaugeStmt, counterStmt := expectUpdateMetricsStatements(mock)
	gaugeStmt.ExpectExec().
		WithArgs("Alloc", models.Gauge, 1.5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	counterStmt.ExpectExec().
		WithArgs("PollCount", models.Counter, int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := s.UpdateMetrics(context.Background(), []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(1.5)},
		{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(2)},
	})
	if err != nil {
		t.Fatalf("UpdateMetrics() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateMetrics_RetriesTransientExecErrorAndRollsBack(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectBegin()
	gaugeStmt, _ := expectUpdateMetricsStatements(mock)
	gaugeStmt.ExpectExec().
		WithArgs("Alloc", models.Gauge, 1.5).
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectRollback()

	mock.ExpectBegin()
	gaugeStmt, counterStmt := expectUpdateMetricsStatements(mock)
	gaugeStmt.ExpectExec().
		WithArgs("Alloc", models.Gauge, 1.5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	counterStmt.ExpectExec().
		WithArgs("PollCount", models.Counter, int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := s.UpdateMetrics(context.Background(), []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(1.5)},
		{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(2)},
	})
	if err != nil {
		t.Fatalf("UpdateMetrics() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateMetricsOnce_CommitErrorSetsCommitStarted(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectBegin()
	gaugeStmt, _ := expectUpdateMetricsStatements(mock)
	gaugeStmt.ExpectExec().
		WithArgs("Alloc", models.Gauge, 1.5).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit().WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})

	err, commitStarted := s.updateMetricsOnce(context.Background(), []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(1.5)},
	})
	if err == nil {
		t.Fatal("updateMetricsOnce() error = nil, want error")
	}
	if !commitStarted {
		t.Fatal("updateMetricsOnce() commitStarted = false, want true")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.SerializationFailure {
		t.Fatalf("updateMetricsOnce() error = %v, want PostgreSQL error 40001", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpdateMetrics_DoesNotRetryPermanentError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectBegin().WillReturnError(&pgconn.PgError{Code: pgerrcode.InvalidPassword})

	err := s.UpdateMetrics(context.Background(), []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(1.5)},
	})
	if err == nil {
		t.Fatal("UpdateMetrics() error = nil, want permanent error")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.InvalidPassword {
		t.Fatalf("UpdateMetrics() error = %v, want PostgreSQL error 28P01", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestSetGauge_RetriesTransientError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectExec("(?s)INSERT INTO metrics.*value").
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectExec("(?s)INSERT INTO metrics.*value").
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := s.SetGauge("Alloc", 1.5); err != nil {
		t.Fatalf("SetGauge() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestSetGauge_DoesNotRetryPermanentError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectExec("(?s)INSERT INTO metrics.*value").
		WillReturnError(&pgconn.PgError{Code: pgerrcode.InvalidPassword})

	err := s.SetGauge("Alloc", 1.5)
	if err == nil {
		t.Fatal("SetGauge() error = nil, want permanent error")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.InvalidPassword {
		t.Fatalf("SetGauge() error = %v, want PostgreSQL error 28P01", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestAddCounter_RetriesTransientError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectExec("(?s)INSERT INTO metrics.*delta").
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectExec("(?s)INSERT INTO metrics.*delta").
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := s.AddCounter("PollCount", 2); err != nil {
		t.Fatalf("AddCounter() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestAddCounter_DoesNotRetryPermanentError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectExec("(?s)INSERT INTO metrics.*delta").
		WillReturnError(&pgconn.PgError{Code: pgerrcode.InvalidPassword})

	err := s.AddCounter("PollCount", 2)
	if err == nil {
		t.Fatal("AddCounter() error = nil, want permanent error")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.InvalidPassword {
		t.Fatalf("AddCounter() error = %v, want PostgreSQL error 28P01", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetGauge_RetriesTransientError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectQuery("(?s)SELECT value FROM metrics.*type").
		WithArgs("Alloc", models.Gauge).
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectQuery("(?s)SELECT value FROM metrics.*type").
		WithArgs("Alloc", models.Gauge).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(1.5))

	value, ok := s.GetGauge("Alloc")
	if !ok {
		t.Fatal("GetGauge() ok = false, want true")
	}
	if value != 1.5 {
		t.Fatalf("GetGauge() value = %v, want 1.5", value)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetGauge_DoesNotRetryNoRows(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectQuery("(?s)SELECT value FROM metrics.*type").
		WithArgs("Alloc", models.Gauge).
		WillReturnRows(sqlmock.NewRows([]string{"value"}))

	value, ok := s.GetGauge("Alloc")
	if ok {
		t.Fatal("GetGauge() ok = true, want false")
	}
	if value != 0 {
		t.Fatalf("GetGauge() value = %v, want 0", value)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetGauge_DoesNotRetryPermanentError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectQuery("(?s)SELECT value FROM metrics.*type").
		WithArgs("Alloc", models.Gauge).
		WillReturnError(&pgconn.PgError{Code: pgerrcode.InvalidPassword})

	value, ok := s.GetGauge("Alloc")
	if ok {
		t.Fatal("GetGauge() ok = true, want false")
	}
	if value != 0 {
		t.Fatalf("GetGauge() value = %v, want 0", value)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetCounter_RetriesTransientError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectQuery("(?s)SELECT delta FROM metrics.*type").
		WithArgs("PollCount", models.Counter).
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectQuery("(?s)SELECT delta FROM metrics.*type").
		WithArgs("PollCount", models.Counter).
		WillReturnRows(sqlmock.NewRows([]string{"delta"}).AddRow(int64(7)))

	value, ok := s.GetCounter("PollCount")
	if !ok {
		t.Fatal("GetCounter() ok = false, want true")
	}
	if value != 7 {
		t.Fatalf("GetCounter() value = %v, want 7", value)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetAllGauges_RetriesTransientQueryError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectQuery("(?s)SELECT id, value FROM metrics.*type").
		WithArgs(models.Gauge).
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectQuery("(?s)SELECT id, value FROM metrics.*type").
		WithArgs(models.Gauge).
		WillReturnRows(sqlmock.NewRows([]string{"id", "value"}).
			AddRow("Alloc", 1.5).
			AddRow("HeapAlloc", 2.5))

	got := s.GetAllGauges()
	if len(got) != 2 {
		t.Fatalf("GetAllGauges() len = %d, want 2", len(got))
	}
	if got["Alloc"] != 1.5 || got["HeapAlloc"] != 2.5 {
		t.Fatalf("GetAllGauges() = %v, want Alloc=1.5 HeapAlloc=2.5", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestGetAllCounters_RetriesTransientQueryError(t *testing.T) {
	s, mock := newTestDBStorage(t)

	mock.ExpectQuery("(?s)SELECT id, delta FROM metrics.*type").
		WithArgs(models.Counter).
		WillReturnError(&pgconn.PgError{Code: pgerrcode.SerializationFailure})
	mock.ExpectQuery("(?s)SELECT id, delta FROM metrics.*type").
		WithArgs(models.Counter).
		WillReturnRows(sqlmock.NewRows([]string{"id", "delta"}).
			AddRow("PollCount", int64(7)).
			AddRow("Errors", int64(1)))

	got := s.GetAllCounters()
	if len(got) != 2 {
		t.Fatalf("GetAllCounters() len = %d, want 2", len(got))
	}
	if got["PollCount"] != 7 || got["Errors"] != 1 {
		t.Fatalf("GetAllCounters() = %v, want PollCount=7 Errors=1", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func newTestDBStorage(t *testing.T) (*DBStorage, sqlmock.Sqlmock) {
	t.Helper()

	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	t.Cleanup(func() {
		database.Close()
	})

	return NewDBStorage(database, zap.NewNop().Sugar()), mock
}

func expectUpdateMetricsStatements(mock sqlmock.Sqlmock) (*sqlmock.ExpectedPrepare, *sqlmock.ExpectedPrepare) {
	gaugeStmt := mock.ExpectPrepare("(?s)INSERT INTO metrics.*value")
	counterStmt := mock.ExpectPrepare("(?s)INSERT INTO metrics.*delta")
	return gaugeStmt, counterStmt
}

func float64Ptr(value float64) *float64 {
	return &value
}

func int64Ptr(value int64) *int64 {
	return &value
}
