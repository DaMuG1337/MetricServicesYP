package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DaMuG1337/MetricServices/internal/config"
	"github.com/DaMuG1337/MetricServices/internal/models"
	"go.uber.org/zap"
)

func floatPtr(f float64) *float64 {
	return &f
}

func int64Ptr(a int64) *int64 {
	return &a
}

func TestMakeJSONRequest_Success(t *testing.T) {
	tests := []struct {
		name    string
		metrics models.Metrics
	}{
		{
			name: "gauge positive",
			metrics: models.Metrics{
				ID:    "Alloc",
				MType: models.Gauge,
				Value: floatPtr(123.45),
			},
		},
		{
			name: "gauge zero",
			metrics: models.Metrics{
				ID:    "Alloc",
				MType: models.Gauge,
				Value: floatPtr(0),
			},
		},
		{
			name: "gauge negative",
			metrics: models.Metrics{
				ID:    "Alloc",
				MType: models.Gauge,
				Value: floatPtr(-42.5),
			},
		},
		{
			name: "counter positive",
			metrics: models.Metrics{
				ID:    "PollCount",
				MType: models.Counter,
				Delta: int64Ptr(5),
			},
		},
		{
			name: "counter zero",
			metrics: models.Metrics{
				ID:    "PollCount",
				MType: models.Counter,
				Delta: int64Ptr(0),
			},
		},
		{
			name: "counter large",
			metrics: models.Metrics{
				ID:    "PollCount",
				MType: models.Counter,
				Delta: int64Ptr(1_000_000),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var receivedBody []byte
			var receivedContentType string
			var receivedContentEncoding string
			var receivedMethod string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				receivedMethod = r.Method
				receivedContentType = r.Header.Get("Content-Type")
				receivedContentEncoding = r.Header.Get("Content-Encoding")
				receivedBody, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			addr := strings.TrimPrefix(srv.URL, "http://")
			cfg := config.ConfigAgent{
				Server: config.ServerConfig{FlagRunAddr: addr},
			}

			logger := zap.NewNop().Sugar()
			// Отправляем батч из одного элемента
			err := makeJSONBatchRequest([]models.Metrics{tt.metrics}, cfg, newSendClient(nil), logger)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if receivedMethod != http.MethodPost {
				t.Errorf("method = %s, want POST", receivedMethod)
			}
			if receivedContentType != "application/json" {
				t.Errorf("content-type = %s, want application/json", receivedContentType)
			}
			if receivedContentEncoding != "gzip" {
				t.Errorf("content-encoding = %s, want gzip", receivedContentEncoding)
			}

			zr, err := gzip.NewReader(bytes.NewReader(receivedBody))
			if err != nil {
				t.Fatalf("failed to create gzip reader: %v", err)
			}
			defer zr.Close()

			decompressed, err := io.ReadAll(zr)
			if err != nil {
				t.Fatalf("failed to decompress: %v", err)
			}

			// Десериализуем в СРЕЗ, так как мы отправляли срез
			var got []models.Metrics
			if err := json.Unmarshal(decompressed, &got); err != nil {
				t.Fatalf("invalid json: %v", err)
			}

			if len(got) != 1 {
				t.Fatalf("expected 1 metric, got %d", len(got))
			}

			// Сравниваем первый элемент
			if got[0].ID != tt.metrics.ID || got[0].MType != tt.metrics.MType {
				t.Errorf("id/type = %s/%s, want %s/%s", got[0].ID, got[0].MType, tt.metrics.ID, tt.metrics.MType)
			}
			if tt.metrics.Value != nil && (got[0].Value == nil || *got[0].Value != *tt.metrics.Value) {
				t.Errorf("value = %v, want %v", got[0].Value, tt.metrics.Value)
			}
			if tt.metrics.Delta != nil && (got[0].Delta == nil || *got[0].Delta != *tt.metrics.Delta) {
				t.Errorf("delta = %v, want %v", got[0].Delta, tt.metrics.Delta)
			}
		})
	}
}

func TestMakeJSONBatchRequest_RetriesTransientStatus(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := config.ConfigAgent{
		Server: config.ServerConfig{
			FlagRunAddr: strings.TrimPrefix(srv.URL, "http://"),
		},
	}
	metrics := []models.Metrics{{
		ID:    "Alloc",
		MType: models.Gauge,
		Value: floatPtr(123.45),
	}}

	if err := makeJSONBatchRequest(metrics, cfg, newSendClient(nil), zap.NewNop().Sugar()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
}

func TestMakeJSONBatchRequest_DoesNotRetryPermanentStatus(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	cfg := config.ConfigAgent{
		Server: config.ServerConfig{
			FlagRunAddr: strings.TrimPrefix(srv.URL, "http://"),
		},
	}
	metrics := []models.Metrics{{
		ID:    "Alloc",
		MType: models.Gauge,
		Value: floatPtr(1),
	}}

	if err := makeJSONBatchRequest(metrics, cfg, newSendClient(nil), zap.NewNop().Sugar()); err == nil {
		t.Fatal("expected error for 400 status")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}
func TestRangeMetrics_KeepsPollCountWhenSendingFails(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := config.ConfigAgent{
		Server: config.ServerConfig{
			FlagRunAddr: strings.TrimPrefix(srv.URL, "http://"),
		},
	}
	m := &Metrics{
		gauge:   map[string]float64{},
		counter: map[string]int64{"PollCount": 7},
	}

	rangeMetrics(m, cfg, newSendClient(nil), zap.NewNop().Sugar())

	if got := calls.Load(); got != sendMetricsRetryMax+1 {
		t.Fatalf("calls = %d, want %d", got, sendMetricsRetryMax+1)
	}
	if got := m.counter["PollCount"]; got != 7 {
		t.Fatalf("PollCount = %d, want 7", got)
	}
}
