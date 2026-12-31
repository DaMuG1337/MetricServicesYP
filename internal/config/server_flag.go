package config

import (
	"flag"
	"os"
	"strconv"

	"go.uber.org/zap"
)

type ConfigServer struct {
	FlagRunAddr string
	Save        SaveParam
	DSN         string
	Key         string
}

type SaveParam struct {
	Interval int
	FilePath string
	LoadFile bool
}

func ServerFlags(logger *zap.SugaredLogger) ConfigServer {
	return parseServerFlags(logger, os.Args[1:])
}

func parseServerFlags(logger *zap.SugaredLogger, args []string) ConfigServer {
	var c ConfigServer
	c.FlagRunAddr = "localhost:8080"
	c.Save.Interval = 300
	c.Save.FilePath = "metrics.json"
	c.Save.LoadFile = false

	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	fs.StringVar(&c.FlagRunAddr, "a", "localhost:8080", "address and port to run server")
	fs.IntVar(&c.Save.Interval, "i", 300, "interval save to file")
	fs.StringVar(&c.Save.FilePath, "f", "metrics.json", "file name save to metrics")
	fs.BoolVar(&c.Save.LoadFile, "r", false, "load old metrics")
	fs.StringVar(&c.DSN, "d", "", "DSN for database connection")
	fs.StringVar(&c.Key, "k", "", "HMAC-SHA256 secret key")

	if err := fs.Parse(args); err != nil {
		logger.Infof("ошибка разбора флагов сервера: %v", err)
	}

	if v, ok := os.LookupEnv("ADDRESS"); ok {
		c.FlagRunAddr = v
	}
	if v, ok := os.LookupEnv("STORE_INTERVAL"); ok {
		if b, err := strconv.Atoi(v); err == nil {
			c.Save.Interval = b
		} else {
			logger.Infof("невалидный STORE_INTERVAL=%q: %v", v, err)
		}
	}
	if v, ok := os.LookupEnv("FILE_STORAGE_PATH"); ok {
		c.Save.FilePath = v
	}
	if v, ok := os.LookupEnv("RESTORE"); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			c.Save.LoadFile = b
		} else {
			logger.Infof("невалидный RESTORE=%q: %v", v, err)
		}
	}
	if v, ok := os.LookupEnv("DATABASE_DSN"); ok {
		c.DSN = v
	}
	if v := os.Getenv("KEY"); v != "" {
		c.Key = v
	}

	return c
}
