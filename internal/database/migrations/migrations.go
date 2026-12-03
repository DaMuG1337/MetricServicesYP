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
	migrateMaxAttempts    = 5
	migrateAttemptTimeout = 15 * time.Second
)

//go:embed *.up.sql
var migrationFiles embed.FS

func Migrate(ctx context.Context, database *sql.DB, logger *zap.SugaredLogger) error {
	if database == nil {
		logger.Errorw("База данных пустая")
		return fmt.Errorf("database is nil")
	}

	dir, err := migrationFiles.ReadDir(".")
	if err != nil {
		logger.Errorw("ошибка чтения файлов миграции", "error", err)
		return err
	}

	var lastErr error

	for attempt := 1; attempt <= migrateMaxAttempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, migrateAttemptTimeout)
		err := migrateOnce(attemptCtx, database, dir, logger)
		cancel()

		if err == nil {
			return nil
		}

		lastErr = err
		logger.Warnw("ошибка применения миграций", "попытка", attempt, "error", err)

		if !db.IsRetriableDBError(err) || attempt == migrateMaxAttempts {
			break
		}

		if err := db.WaitRetry(ctx, attempt); err != nil {
			lastErr = err
			break
		}
	}

	return lastErr
}

func migrateOnce(ctx context.Context, database *sql.DB, dir []fs.DirEntry, logger *zap.SugaredLogger) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		logger.Errorw("ошибка начала транзакции", "error", err)
		return err
	}
	defer tx.Rollback()

	for _, entry := range dir {
		file, err := migrationFiles.ReadFile(entry.Name())
		if err != nil {
			logger.Errorw("Ошибка чтения файла", "error", err)
			return err
		}
		if _, err := tx.ExecContext(ctx, string(file)); err != nil {
			logger.Errorw("ошибка выполнения миграции", "error", err)
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		logger.Errorw("ошибка коммита транзакции", "error", err)
		return err
	}
	return nil
}
