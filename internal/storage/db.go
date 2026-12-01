package storage

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/DaMuG1337/MetricServices/internal/models"
	"go.uber.org/zap"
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
	_, err := s.db.Exec(`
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

	err := s.db.QueryRow(`SELECT value FROM metrics WHERE id = $1 AND type = $2`, name, models.Gauge).Scan(&value)
	if err != nil {
		if err != sql.ErrNoRows {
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
	rows, err := s.db.Query(`SELECT id, value FROM metrics WHERE type = $1 AND value IS NOT NULL`, models.Gauge)
	if err != nil {
		s.logger.Errorw("Ошибка получения всех GAUGE", "error", err)
		return result
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var value float64
		if err := rows.Scan(&name, &value); err != nil {
			s.logger.Errorw("Ошибка чтения всех Gauge", "error", err)
			continue
		}
		result[name] = value
	}
	if err := rows.Err(); err != nil {
		s.logger.Errorw("Ошибка при выполнении запроса", "error", err)
	}
	return result
}

func (s *DBStorage) SetCounter(name string, value int64) error {
	_, err := s.db.Exec(`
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

	err := s.db.QueryRow(`SELECT delta FROM metrics WHERE id = $1 AND type = $2`, name, models.Counter).Scan(&value)
	if err != nil {
		if err != sql.ErrNoRows {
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
	rows, err := s.db.Query(`SELECT id, delta FROM metrics WHERE type = $1 AND delta IS NOT NULL`, models.Counter)
	if err != nil {
		s.logger.Errorw("Ошибка получения всех COUNTERS", "error", err)
		return result
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var value int64
		if err := rows.Scan(&name, &value); err != nil {
			s.logger.Errorw("Ошибка преобразования ВСЕХ Counter", "error", err)
			continue
		}
		result[name] = value
	}
	if err := rows.Err(); err != nil {
		s.logger.Errorw("Ошибка при выполнении запроса", "error", err)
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.logger.Errorw("Ошибка начала транзакции", "error", err)
		return err
	}

	defer tx.Rollback()

	stmtGauge, err := tx.PrepareContext(ctx, `
    INSERT INTO metrics (id, type, value) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, value = EXCLUDED.value, delta = NULL
    `)
	if err != nil {
		s.logger.Errorw("Ошибка подготовки запроса для Gauge", "error", err)
		return err
	}
	defer stmtGauge.Close()

	stmtCounter, err := tx.PrepareContext(ctx, `
      INSERT INTO metrics (id, type, delta) VALUES ($1, $2, $3)
			ON CONFLICT (id) DO UPDATE SET type = EXCLUDED.type, delta = COALESCE(metrics.delta, 0) + EXCLUDED.delta, value = NULL
    `)
	if err != nil {
		s.logger.Errorw("Ошибка подготовки запроса для Counter", "error", err)
		return err
	}
	defer stmtCounter.Close()

	for _, m := range metrics {
		switch m.MType {
		case models.Gauge:
			if m.Value != nil {
				if _, err := stmtGauge.ExecContext(ctx, m.ID, m.MType, *m.Value); err != nil {
					s.logger.Errorw("Ошибка вставки Gauge в батче", "id", m.ID, "error", err)
					return fmt.Errorf("ошибка вставки gauge %s: %w", m.ID, err)
				}
			}
		case models.Counter:
			if m.Delta != nil {
				if _, err := stmtCounter.ExecContext(ctx, m.ID, m.MType, *m.Delta); err != nil {
					s.logger.Errorw("Ошибка вставки Counter в батче", "id", m.ID, "error", err)
					return fmt.Errorf("ошибка вставки counter %s: %w", m.ID, err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		s.logger.Errorw("Ошибка коммита транзакции", "error", err)
		return err
	}
	return nil
}
