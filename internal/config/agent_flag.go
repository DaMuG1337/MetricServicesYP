package config

import (
	"flag"
	"os"
	"strconv"

	"go.uber.org/zap"
)

type ConfigAgent struct {
	Server ServerConfig
	Poll   PollConfig
	Key    string
}

type ServerConfig struct {
	FlagRunAddr string
}

type PollConfig struct {
	FlagReportInterval int
	FlagPollInterval   int
}

func AgentFlags(logger *zap.SugaredLogger) ConfigAgent {
	return parseAgentFlags(logger, os.Args[1:])
}

func parseAgentFlags(logger *zap.SugaredLogger, args []string) ConfigAgent {
	var c ConfigAgent
	c.Server.FlagRunAddr = "localhost:8080"
	c.Poll.FlagReportInterval = 10
	c.Poll.FlagPollInterval = 2

	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.StringVar(&c.Server.FlagRunAddr, "a", "localhost:8080", "address and port to run server")
	fs.IntVar(&c.Poll.FlagReportInterval, "r", 10, "report interval in seconds")
	fs.IntVar(&c.Poll.FlagPollInterval, "p", 2, "poll interval in seconds")
	fs.StringVar(&c.Key, "k", "", "HMAC-SHA256 secret key")

	if err := fs.Parse(args); err != nil {
		logger.Infof("ошибка разбора флагов агента: %v", err)
	}

	if v, ok := os.LookupEnv("ADDRESS"); ok {
		c.Server.FlagRunAddr = v
	}
	if v, ok := os.LookupEnv("REPORT_INTERVAL"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			c.Poll.FlagReportInterval = n
		} else {
			logger.Infof("невалидный REPORT_INTERVAL=%q: %v", v, err)
		}
	}
	if v, ok := os.LookupEnv("POLL_INTERVAL"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			c.Poll.FlagPollInterval = n
		} else {
			logger.Infof("невалидный POLL_INTERVAL=%q: %v", v, err)
		}
	}
	if v := os.Getenv("KEY"); v != "" {
		c.Key = v
	}

	if c.Poll.FlagPollInterval <= 0 {
		logger.Infof("невалидный POLL_INTERVAL=%d, используется значение по умолчанию 2", c.Poll.FlagPollInterval)
		c.Poll.FlagPollInterval = 2
	}
	if c.Poll.FlagReportInterval <= 0 {
		logger.Infof("невалидный REPORT_INTERVAL=%d, используется значение по умолчанию 10", c.Poll.FlagReportInterval)
		c.Poll.FlagReportInterval = 10
	}
	if c.Poll.FlagReportInterval < c.Poll.FlagPollInterval {
		logger.Infof("REPORT_INTERVAL=%d меньше POLL_INTERVAL=%d, используется POLL_INTERVAL", c.Poll.FlagReportInterval, c.Poll.FlagPollInterval)
		c.Poll.FlagReportInterval = c.Poll.FlagPollInterval
	}
	return c
}
