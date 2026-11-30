package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"time"

	"go.uber.org/zap"
)

//go:embed *.up.sql
var migrationFiles embed.FS

func Migrate(database *sql.DB, logger *zap.SugaredLogger) error {
	if database == nil {
		logger.Errorw("База данных пустая")
		return fmt.Errorf("database is nil")
	}

	dir, err := migrationFiles.ReadDir(".")
	if err != nil {
		logger.Errorw("ошибка чтения файлов миграции", "error", err)
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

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
