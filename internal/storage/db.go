package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	dbpkg "github.com/DaMuG1337/MetricServices/internal/database"
	"github.com/DaMuG1337/MetricServices/internal/models"
	"go.uber.org/zap"
)

const (
	dbWriteMaxAttempts    = 3
	dbWriteAttemptTimeout = 3 * time.Second
)

type DBStorage struct {
	db     *sql.DB
	logger *zap.SugaredLogger
}

func NewDBStorage(db *sql.DB, logger *zap.SugaredLogger) *DBStorage {
	return &DBStorage{
		db:     db,
		logger: logger,
	}
}

func (s *DBStorage) SetGauge(name string, value float64) error {
	err := s.execWithRetry(context.Background(), `
	INSERT INTO metrics (id, type, value)
	VALUES ($1, $2, $3)
	ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, value = EXCLUDED.value, delta = NULL
	`, name, models.Gauge, value)

	if err != nil {
		s.logger.Errorw("ошибка записи gauge", "error", err)
		return err
	}
	return nil
}

func (s *DBStorage) GetGauge(name string) (float64, bool) {
	var value sql.NullFloat64

	err := s.withRetry(context.Background(), "get gauge", func(ctx context.Context) error {
		return s.db.QueryRowContext(ctx,
			`SELECT value FROM metrics WHERE id = $1 AND type = $2`,
			name, models.Gauge).Scan(&value)
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.logger.Errorw("Ошибка получения Gauge", "error", err)
		}
		return 0, false
	}
	if !value.Valid {
		return 0, false
	}
	return value.Float64, true
}

func (s *DBStorage) GetAllGauges() map[string]float64 {
	result := make(map[string]float64)
	err := s.withRetry(context.Background(), "get all gauges", func(ctx context.Context) error {
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, value FROM metrics WHERE type = $1 AND value IS NOT NULL`,
			models.Gauge)
		if err != nil {
			return err
		}
		defer rows.Close()

		attemptResult := make(map[string]float64)
		for rows.Next() {
			var name string
			var value float64
			if err := rows.Scan(&name, &value); err != nil {
				return err
			}
			attemptResult[name] = value
		}
		if err := rows.Err(); err != nil {
			return err
		}

		result = attemptResult
		return nil
	})
	if err != nil {
		s.logger.Errorw("Ошибка получения всех GAUGE", "error", err)
		return map[string]float64{}
	}
	return result
}

func (s *DBStorage) SetCounter(name string, value int64) error {
	err := s.execWithRetry(context.Background(), `
		INSERT INTO metrics (id, type, delta)
	VALUES ($1, $2, $3)
	ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, delta = EXCLUDED.delta, value = NULL
	`, name, models.Counter, value)

	if err != nil {
		s.logger.Errorw("Ошибка установки Counter", "error", err)
		return err
	}
	return nil
}

func (s *DBStorage) GetCounter(name string) (int64, bool) {
	var value sql.NullInt64
	err := s.withRetry(context.Background(), "get counter", func(ctx context.Context) error {
		return s.db.QueryRowContext(ctx,
			`SELECT delta FROM metrics WHERE id = $1 AND type = $2`,
			name, models.Counter).Scan(&value)
	})
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.logger.Errorw("Ошибка получения Counter", "error", err)
		}
		return 0, false
	}
	if !value.Valid {
		return 0, false
	}
	return value.Int64, true
}

func (s *DBStorage) AddCounter(name string, value int64) error {
	_, err := s.db.Exec(`
		INSERT INTO metrics (id, type, delta)
		VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, delta = COALESCE(metrics.delta, 0) + EXCLUDED.delta, value = NULL`,
		name, models.Counter, value)
	if err != nil {
		s.logger.Errorw("Ошибка при сложении Counter", "error", err)
		return err
	}
	return nil
}

func (s *DBStorage) GetAllCounters() map[string]int64 {
	result := make(map[string]int64)
	err := s.withRetry(context.Background(), "get all counters", func(ctx context.Context) error {
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, delta FROM metrics WHERE type = $1 AND delta IS NOT NULL`,
			models.Counter)
		if err != nil {
			return err
		}
		defer rows.Close()

		attemptResult := make(map[string]int64)
		for rows.Next() {
			var name string
			var value int64
			if err := rows.Scan(&name, &value); err != nil {
				return err
			}
			attemptResult[name] = value
		}
		if err := rows.Err(); err != nil {
			return err
		}

		result = attemptResult
		return nil
	})
	if err != nil {
		s.logger.Errorw("Ошибка получения всех COUNTERS", "error", err)
		return map[string]int64{}
	}
	return result
}

func (s *DBStorage) GetAllMetrics() []models.Metrics {
	result := []models.Metrics{}

	gauges := s.GetAllGauges()
	for name, val := range gauges {
		v := val
		result = append(result, models.Metrics{
			ID:    name,
			MType: models.Gauge,
			Value: &v,
		})
	}

	counters := s.GetAllCounters()
	for name, val := range counters {
		v := val
		result = append(result, models.Metrics{
			ID:    name,
			MType: models.Counter,
			Delta: &v,
		})
	}
	return result
}

func (s *DBStorage) UpdateMetrics(ctx context.Context, metrics []models.Metrics) error {
	var lastErr error

	for attempt := 1; attempt <= dbWriteMaxAttempts; attempt++ {
		err, commitStarted := s.updateMetricsOnce(ctx, metrics)
		if err == nil {
			return nil
		}

		lastErr = err
		s.logger.Warnw("ошибка записи батча в БД", "попытка", attempt, "error", err)

		if commitStarted || !dbpkg.IsRetriableDBError(err) || attempt == dbWriteMaxAttempts {
			break
		}

		if err := dbpkg.WaitRetry(ctx, attempt); err != nil {
			lastErr = err
			break
		}
	}

	return lastErr
}

func (s *DBStorage) execWithRetry(ctx context.Context, query string, args ...any) error {
	return s.withRetry(ctx, "exec", func(ctx context.Context) error {
		_, err := s.db.ExecContext(ctx, query, args...)
		return err
	})
}

func (s *DBStorage) updateMetricsOnce(ctx context.Context, metrics []models.Metrics) (error, bool) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.logger.Errorw("Ошибка начала транзакции", "error", err)
		return err, false
	}
	defer tx.Rollback()

	stmtGauge, err := tx.PrepareContext(ctx, `
		INSERT INTO metrics (id, type, value) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, value = EXCLUDED.value, delta = NULL
	`)
	if err != nil {
		s.logger.Errorw("Ошибка подготовки запроса для Gauge", "error", err)
		return err, false
	}
	defer stmtGauge.Close()

	stmtCounter, err := tx.PrepareContext(ctx, `
		INSERT INTO metrics (id, type, delta) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, delta = COALESCE(metrics.delta, 0) + EXCLUDED.delta, value = NULL
	`)
	if err != nil {
		s.logger.Errorw("Ошибка подготовки запроса для Counter", "error", err)
		return err, false
	}
	defer stmtCounter.Close()

	for _, m := range metrics {
		switch m.MType {
		case models.Gauge:
			if m.Value != nil {
				if _, err := stmtGauge.ExecContext(ctx, m.ID, m.MType, *m.Value); err != nil {
					s.logger.Errorw("Ошибка вставки Gauge в батче", "id", m.ID, "error", err)
					return fmt.Errorf("ошибка вставки gauge %s: %w", m.ID, err), false
				}
			}
		case models.Counter:
			if m.Delta != nil {
				if _, err := stmtCounter.ExecContext(ctx, m.ID, m.MType, *m.Delta); err != nil {
					s.logger.Errorw("Ошибка вставки Counter в батче", "id", m.ID, "error", err)
					return fmt.Errorf("ошибка вставки counter %s: %w", m.ID, err), false
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		s.logger.Errorw("Ошибка коммита транзакции", "error", err)
		return err, true
	}

	return nil, false
}

func (s *DBStorage) withRetry(ctx context.Context, operation string, fn func(context.Context) error) error {
	var lastErr error

	for attempt := 1; attempt <= dbWriteMaxAttempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, dbWriteAttemptTimeout)
		err := fn(attemptCtx)
		cancel()

		if err == nil {
			return nil
		}

		lastErr = err

		if !dbpkg.IsRetriableDBError(err) || attempt == dbWriteMaxAttempts {
			break
		}

		s.logger.Warnw("повтор операции с БД", "операция", operation, "попытка", attempt, "error", err)

		if err := dbpkg.WaitRetry(ctx, attempt); err != nil {
			lastErr = err
			break
		}
	}

	return lastErr
}
