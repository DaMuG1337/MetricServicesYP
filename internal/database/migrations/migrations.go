package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"time"

	db "github.com/DaMuG1337/MetricServices/internal/database"
	"go.uber.org/zap"
)

const (
	migrateAttemptTimeout = 15 * time.Second
)

//go:embed *.up.sql
var migrationFiles embed.FS

func Migrate(ctx context.Context, database *sql.DB, logger *zap.SugaredLogger) error {
	if database == nil {
		return fmt.Errorf("database is nil")
	}

	dir, err := migrationFiles.ReadDir(".")
	if err != nil {
		return fmt.Errorf("чтение файлов миграции: %w", err)
	}

	var lastErr error

	for attempt := 1; attempt <= db.MaxAttempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, migrateAttemptTimeout)
		err := migrateOnce(attemptCtx, database, dir)
		cancel()

		if err == nil {
			return nil
		}

		lastErr = err

		if !db.IsRetriableDBError(err) || attempt == db.MaxAttempts {
			break
		}

		logger.Warnw("ошибка применения миграций", "попытка", attempt, "error", err)

		if err := db.WaitRetry(ctx, attempt); err != nil {
			lastErr = err
			break
		}
	}

	return lastErr
}

func migrateOnce(ctx context.Context, database *sql.DB, dir []fs.DirEntry) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("начало транзакции миграции: %w", err)
	}
	defer tx.Rollback()

	for _, entry := range dir {
		file, err := migrationFiles.ReadFile(entry.Name())
		if err != nil {
			return fmt.Errorf("чтение файла %s: %w", entry.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, string(file)); err != nil {
			return fmt.Errorf("выполнение миграции %s: %w", entry.Name(), err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("коммит транзакции миграции: %w", err)
	}
	return nil
}
