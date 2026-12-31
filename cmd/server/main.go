package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/DaMuG1337/MetricServices/internal/config"
	db "github.com/DaMuG1337/MetricServices/internal/database"
	"github.com/DaMuG1337/MetricServices/internal/database/migrations"
	filesave "github.com/DaMuG1337/MetricServices/internal/file_save"
	"github.com/DaMuG1337/MetricServices/internal/gzip"
	"github.com/DaMuG1337/MetricServices/internal/handler"
	logpkg "github.com/DaMuG1337/MetricServices/internal/logger"
	"github.com/DaMuG1337/MetricServices/internal/sign"
	"github.com/DaMuG1337/MetricServices/internal/storage"
	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"
)

const shutdownTimeout = 10 * time.Second

func main() {
	logger, err := logpkg.New()
	if err != nil {
		log.Fatal(err)
	}

	cfg := config.ServerFlags(logger)

	var metricsStorage handler.Storage
	var database *sql.DB

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.DSN != "" {
		database, err = db.NewBD(ctx, cfg.DSN, logger)
		if err != nil {
			logger.Errorw("не удалось подключиться к БД", "error", err)
		} else {
			if err := migrations.Migrate(ctx, database, logger); err != nil {
				logger.Errorw("ошибка применения миграций", "error", err)
				database.Close()
				database = nil
			} else {
				metricsStorage = storage.NewDBStorage(database, logger)
				defer database.Close()
			}
		}
	}
	if metricsStorage == nil {
		metricsStorage, err = storage.NewMemStorage(cfg.Save.FilePath, cfg.Save.LoadFile)
		if err != nil {
			logger.Errorw("Ошибка конструктора метрик", "error", err)
		} else if cfg.Save.LoadFile {
			logger.Infow("Метрики загружены из файла", "path", cfg.Save.FilePath)
		}
	}

	if err := run(ctx, cfg, metricsStorage, database, logger); err != nil {
		logger.Fatalw("Ошибка запуска сервера", "error", err)
	}
}

func run(ctx context.Context, cfg config.ConfigServer, metricsStorage handler.Storage, database *sql.DB, logger *zap.SugaredLogger) error {
	var onUpdate func()
	if database == nil {
		onUpdate = filesave.SyncSaveFile(cfg.Save.FilePath, cfg.Save.Interval, metricsStorage, logger)
	}
	if database == nil && cfg.Save.Interval > 0 {
		go filesave.RunSaveMetrics(ctx, cfg.Save.FilePath, cfg.Save.Interval, metricsStorage, logger)
	}
	app := handler.NewApp(metricsStorage, onUpdate, logger)
	r := chi.NewRouter()

	r.Use(logpkg.LogResponse(logger))
	if cfg.Key != "" {
		r.Use(sign.Middleware(cfg.Key))
	}
	r.Use(gzip.GzipMiddleware)

	r.Post("/update/{type}/{name}/{value}", app.PostMetrics)
	r.Post("/update", app.PostMetricsJSON)
	r.Post("/update/", app.PostMetricsJSON)
	r.Post("/value", app.GetMetricsJSON)
	r.Post("/value/", app.GetMetricsJSON)
	r.Get("/value/{type}/{name}", app.GetMetrics)
	r.Get("/", app.GetAllMetrics)
	r.Get("/ping", app.CheckDB(database, cfg.DSN != ""))
	r.Post("/updates/", app.UpdateMetrics)
	r.Post("/updates", app.UpdateMetrics)

	server := &http.Server{
		Addr:    cfg.FlagRunAddr,
		Handler: r,
	}

	serverErr := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return fmt.Errorf("остановка сервера: %w", err)
		}
		return nil
	}
}
