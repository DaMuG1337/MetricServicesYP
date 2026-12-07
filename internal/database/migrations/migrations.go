package migrations

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	db "github.com/DaMuG1337/MetricServices/internal/database"
	"github.com/golang-migrate/migrate/v4"
	migratedb "github.com/golang-migrate/migrate/v4/database"
	migratepg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"go.uber.org/zap"
)

//go:embed *.sql
var migrationFiles embed.FS

var errNilDatabase = errors.New("database is nil")

const migrateStatementTimeout = 15 * time.Second

// Migrate применяет все недостающие up-миграции.
func Migrate(ctx context.Context, database *sql.DB, logger *zap.SugaredLogger) error {
	if database == nil {
		return errNilDatabase
	}

	return withRetry(ctx, logger, "применение миграций", func() error {
		return withMigrator(ctx, database, func(m *migrate.Migrate) error {
			err := m.Up()
			if errors.Is(err, migrate.ErrNoChange) {
				return nil
			}
			return err
		})
	})
}

// Down откатывает все применённые миграции.
func Down(ctx context.Context, database *sql.DB, logger *zap.SugaredLogger) error {
	if database == nil {
		return errNilDatabase
	}

	return withRetry(ctx, logger, "откат миграций", func() error {
		return withMigrator(ctx, database, func(m *migrate.Migrate) error {
			err := m.Down()
			if errors.Is(err, migrate.ErrNoChange) {
				return nil
			}
			return err
		})
	})
}

// Steps применяет n миграций вверх (n > 0) или откатывает n миграций вниз (n < 0).
func Steps(ctx context.Context, database *sql.DB, logger *zap.SugaredLogger, n int) error {
	if n == 0 {
		return errors.New("количество шагов миграции не может быть 0")
	}
	if database == nil {
		return errNilDatabase
	}

	return withRetry(ctx, logger, "шаг миграций", func() error {
		return withMigrator(ctx, database, func(m *migrate.Migrate) error {
			err := m.Steps(n)
			if errors.Is(err, migrate.ErrNoChange) {
				return nil
			}
			return err
		})
	})
}

// withMigrator создаёт migrator на отдельном соединении, чтобы m.Close()
// не закрывал переданный пул *sql.DB.
func withMigrator(ctx context.Context, database *sql.DB, fn func(*migrate.Migrate) error) error {
	conn, err := database.Conn(ctx)
	if err != nil {
		return fmt.Errorf("получение соединения для миграций: %w", err)
	}

	dbDriver, err := migratepg.WithConnection(ctx, conn, &migratepg.Config{
		StatementTimeout: migrateStatementTimeout,
	})
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("инициализация драйвера миграций: %w", err)
	}

	sourceDriver, err := iofs.New(migrationFiles, ".")
	if err != nil {
		_ = dbDriver.Close()
		return fmt.Errorf("инициализация источника миграций: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", sourceDriver, "postgres", dbDriver)
	if err != nil {
		_ = dbDriver.Close()
		_ = sourceDriver.Close()
		return fmt.Errorf("создание мигратора: %w", err)
	}
	defer func() {
		// source/iofs.Close() — no-op, а postgres driver закрывает только
		// соединение, полученное через database.Conn, не весь пул.
		_, _ = m.Close()
	}()

	return fn(m)
}

func withRetry(ctx context.Context, logger *zap.SugaredLogger, operation string, fn func() error) error {
	var lastErr error

	for attempt := 1; attempt <= db.MaxAttempts; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}

		lastErr = err

		if !isRetriableMigrationError(err) || attempt == db.MaxAttempts {
			break
		}

		logger.Warnw("ошибка миграции", "операция", operation, "попытка", attempt, "error", err)

		if err := db.WaitRetry(ctx, attempt); err != nil {
			lastErr = err
			break
		}
	}

	return lastErr
}

// isRetriableMigrationError разворачивает database.Error от golang-migrate,
// у которого нет Unwrap, и передаёт исходную ошибку в общую проверку.
func isRetriableMigrationError(err error) bool {
	return db.IsRetriableDBError(unwrapMigrationError(err))
}

func unwrapMigrationError(err error) error {
	var ptr *migratedb.Error
	if errors.As(err, &ptr) && ptr.OrigErr != nil {
		return ptr.OrigErr
	}

	var value migratedb.Error
	if errors.As(err, &value) && value.OrigErr != nil {
		return value.OrigErr
	}

	return err
}
