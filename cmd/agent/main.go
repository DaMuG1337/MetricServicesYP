package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"runtime"
	"time"

	"github.com/DaMuG1337/MetricServices/internal/config"
	"github.com/DaMuG1337/MetricServices/internal/gzip/compress"
	"github.com/DaMuG1337/MetricServices/internal/logger"
	"github.com/DaMuG1337/MetricServices/internal/models"
	"github.com/DaMuG1337/MetricServices/internal/sign"
	"github.com/hashicorp/go-retryablehttp"
	"go.uber.org/zap"
)

const (
	sendMetricsRetryMax = 3               // 3 повтора после первой попытки
	sendMetricsTimeout  = 5 * time.Second // таймаут одного запроса
)

// newSendClient создаёт HTTP-клиент, который сам повторяет запросы
// при временных сетевых ошибках и 5xx-ответах. Бизнес-логика
// (makeJSONBatchRequest) не знает о количестве попыток.
func newSendClient(transport http.RoundTripper) *http.Client {
	retryClient := retryablehttp.NewClient()
	retryClient.HTTPClient.Transport = transport
	retryClient.HTTPClient.Timeout = sendMetricsTimeout
	retryClient.RetryMax = sendMetricsRetryMax
	retryClient.RetryWaitMin = time.Second
	retryClient.RetryWaitMax = 5 * time.Second
	retryClient.Backoff = func(_ time.Duration, _ time.Duration, attemptNum int, _ *http.Response) time.Duration {
		// delays[attemptNum] — задержка после попытки attemptNum+1
		delays := [3]time.Duration{1 * time.Second, 3 * time.Second, 5 * time.Second}
		if attemptNum < len(delays) {
			return delays[attemptNum]
		}
		return delays[len(delays)-1]
	}
	retryClient.Logger = nil
	return retryClient.StandardClient()
}

// инициализирую метрику с 2 типами
type Metrics struct {
	gauge   map[string]float64
	counter map[string]int64
}

// основная функция агента
func main() {
	m := Metrics{
		gauge:   map[string]float64{},
		counter: map[string]int64{},
	}

	logger, err := logger.New()
	if err != nil {
		log.Fatal("Ошибка запуска логгера", err)
	}
	cfg := config.AgentFlags(logger)
	sendClient := newSendClient(nil)

	var met runtime.MemStats
	pollInterval := cfg.Poll.FlagPollInterval
	reportInterval := cfg.Poll.FlagReportInterval
	pollCount := 0

	for {
		runtime.ReadMemStats(&met)
		addMetric(met, &m)
		pollCount++

		if pollCount%(reportInterval/pollInterval) == 0 {
			rangeMetrics(&m, cfg, sendClient, logger)
		}

		time.Sleep(time.Duration(pollInterval) * time.Second)
	}
}

func addMetric(met runtime.MemStats, m *Metrics) {
	m.counter["PollCount"]++                // увеличиваю на 1 при обновлении метрик
	m.gauge["RandomValue"] = rand.Float64() // что то просто

	m.gauge["Alloc"] = float64(met.Alloc)
	m.gauge["BuckHashSys"] = float64(met.BuckHashSys)
	m.gauge["Frees"] = float64(met.Frees)
	m.gauge["GCCPUFraction"] = float64(met.GCCPUFraction)
	m.gauge["GCSys"] = float64(met.GCSys)
	m.gauge["HeapAlloc"] = float64(met.HeapAlloc)
	m.gauge["HeapIdle"] = float64(met.HeapIdle)
	m.gauge["HeapInuse"] = float64(met.HeapInuse)
	m.gauge["HeapObjects"] = float64(met.HeapObjects)
	m.gauge["HeapReleased"] = float64(met.HeapReleased)
	m.gauge["HeapSys"] = float64(met.HeapSys)
	m.gauge["LastGC"] = float64(met.LastGC)
	m.gauge["Lookups"] = float64(met.Lookups)
	m.gauge["MCacheInuse"] = float64(met.MCacheInuse)
	m.gauge["MCacheSys"] = float64(met.MCacheSys)
	m.gauge["MSpanInuse"] = float64(met.MSpanInuse)
	m.gauge["MSpanSys"] = float64(met.MSpanSys)
	m.gauge["Mallocs"] = float64(met.Mallocs)
	m.gauge["NextGC"] = float64(met.NextGC)
	m.gauge["NumForcedGC"] = float64(met.NumForcedGC)
	m.gauge["NumGC"] = float64(met.NumGC)
	m.gauge["OtherSys"] = float64(met.OtherSys)
	m.gauge["PauseTotalNs"] = float64(met.PauseTotalNs)
	m.gauge["StackInuse"] = float64(met.StackInuse)
	m.gauge["StackSys"] = float64(met.StackSys)
	m.gauge["Sys"] = float64(met.Sys)
	m.gauge["TotalAlloc"] = float64(met.TotalAlloc)
}

func rangeMetrics(m *Metrics, cfg config.ConfigAgent, client *http.Client, logger *zap.SugaredLogger) {
	// 1. Собираем батч
	var batch []models.Metrics

	for name, value := range m.gauge {
		v := value
		batch = append(batch, models.Metrics{
			ID:    name,
			MType: models.Gauge,
			Value: &v,
		})
	}
	for name, value := range m.counter {
		v := value
		batch = append(batch, models.Metrics{
			ID:    name,
			MType: models.Counter,
			Delta: &v,
		})
	}

	// 2. Если батч не пустой — отправляем
	if len(batch) > 0 {
		if err := makeJSONBatchRequest(batch, cfg, client, logger); err != nil {
			logger.Errorw("ошибка отправки батча", "error", err)

			return
		}
	}

	// 3. Сбрасываем счётчик
	m.counter["PollCount"] = 0
}

func makeJSONBatchRequest(metrics []models.Metrics, cfg config.ConfigAgent, client *http.Client, logger *zap.SugaredLogger) error {
	body, err := json.Marshal(metrics)
	if err != nil {
		return fmt.Errorf("сериализация батча: %w", err)
	}

	compressed, err := compress.Compress(body)
	if err != nil {
		return fmt.Errorf("сжатие батча: %w", err)
	}

	url := fmt.Sprintf("http://%s/updates/", cfg.Server.FlagRunAddr)
	start := time.Now()

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(compressed))
	if err != nil {
		return fmt.Errorf("создание запроса: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	if cfg.Key != "" {
		req.Header.Set(sign.Header, sign.Compute(compressed, []byte(cfg.Key)))
	}

	logger.Infow("request",
		"URL", url,
		"Метод", http.MethodPost,
	)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("отправка батча: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			logger.Warnw("Ошибка закрытия тела ответа", "error", closeErr)
		}
	}()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("запрос выполнен с кодом %d", resp.StatusCode)
	}

	logger.Infow("response",
		"Статус", resp.StatusCode,
		"Размер", len(compressed),
		"Время выполнения", time.Since(start),
	)
	return nil
}
