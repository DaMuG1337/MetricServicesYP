package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	db "github.com/DaMuG1337/MetricServices/internal/database"
	"github.com/DaMuG1337/MetricServices/internal/database/migrations"
	logpkg "github.com/DaMuG1337/MetricServices/internal/logger"
	"go.uber.org/zap"
)

func main() {
	logger, err := logpkg.New()
	if err != nil {
		log.Fatal(err)
	}

	dsn := flag.String("d", os.Getenv("DATABASE_DSN"), "DSN для подключения к PostgreSQL")
	timeout := flag.Duration("timeout", 30*time.Second, "таймаут выполнения команды")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "использование: migrate [-d DSN] [-timeout 30s] up|down|steps <n>")
		flag.PrintDefaults()
	}
	flag.Parse()

	if err := run(flag.Args(), *dsn, *timeout, logger); err != nil {
		logger.Fatalw("ошибка миграции", "error", err)
	}
}

func run(args []string, dsn string, timeout time.Duration, logger *zap.SugaredLogger) error {
	if len(args) == 0 {
		return fmt.Errorf("не указана команда: up, down или steps")
	}
	if dsn == "" {
		return fmt.Errorf("не задан DSN: используйте -d или DATABASE_DSN")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	database, err := db.NewBD(ctx, dsn, logger)
	if err != nil {
		return fmt.Errorf("подключение к БД: %w", err)
	}
	defer database.Close()

	switch args[0] {
	case "up":
		err = migrations.Migrate(ctx, database, logger)
	case "down":
		err = migrations.Down(ctx, database, logger)
	case "steps":
		if len(args) < 2 {
			return fmt.Errorf("для команды steps нужно указать количество шагов")
		}
		n, convErr := strconv.Atoi(args[1])
		if convErr != nil {
			return fmt.Errorf("некорректное количество шагов %q: %w", args[1], convErr)
		}
		err = migrations.Steps(ctx, database, logger, n)
	default:
		return fmt.Errorf("неизвестная команда %q: доступны up, down, steps", args[0])
	}

	if err != nil {
		return err
	}

	logger.Infow("миграции выполнены", "команда", args[0])
	return nil
}
