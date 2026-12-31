package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DaMuG1337/MetricServices/internal/config"
	"github.com/DaMuG1337/MetricServices/internal/models"
	"github.com/DaMuG1337/MetricServices/internal/sign"
	"go.uber.org/zap"
)

func TestMakeJSONBatchRequest_SignsBodyWithKey(t *testing.T) {
	const key = "my-secret-key"

	var receivedWireBody []byte
	var receivedHash string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// У реального HTTP-сервера Go r.Body НЕ распакован автоматически:
		// здесь лежат ровно те байты, которые пришли по сети (gzip).
		receivedWireBody, _ = io.ReadAll(r.Body)
		receivedHash = r.Header.Get(sign.Header)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := config.ConfigAgent{
		Server: config.ServerConfig{FlagRunAddr: strings.TrimPrefix(srv.URL, "http://")},
		Key:    key,
	}
	metrics := []models.Metrics{{
		ID:    "Alloc",
		MType: models.Gauge,
		Value: floatPtr(123.45),
	}}

	err := makeJSONBatchRequest(metrics, cfg, srv.Client(), zap.NewNop().Sugar())
	if err != nil {
		t.Fatalf("makeJSONBatchRequest: %v", err)
	}

	// Хеш должен быть посчитан именно от байт на проводе (gzip), а не от исходного JSON.
	wantHash := sign.Compute(receivedWireBody, []byte(key))
	if receivedHash != wantHash {
		t.Fatalf("HashSHA256 = %q, want %q (хеш должен быть от сжатого тела, а не от JSON)", receivedHash, wantHash)
	}

	// Проверим, что сжатое тело действительно распаковывается в наши метрики.
	zr, err := gzip.NewReader(bytes.NewReader(receivedWireBody))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer zr.Close()
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	var got []models.Metrics
	if err := json.Unmarshal(plain, &got); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if len(got) != 1 || got[0].ID != "Alloc" || got[0].Value == nil || *got[0].Value != 123.45 {
		t.Fatalf("unexpected metrics: %+v", got)
	}
}

func TestMakeJSONBatchRequest_NoKeyNoHashHeader(t *testing.T) {
	var hashValues []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Header.Values канонизирует имя заголовка и возвращает все его значения (пустой срез, если заголовка нет)
		hashValues = r.Header.Values(sign.Header)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := config.ConfigAgent{
		Server: config.ServerConfig{FlagRunAddr: strings.TrimPrefix(srv.URL, "http://")},
		Key:    "", // ключа нет
	}
	metrics := []models.Metrics{{
		ID:    "PollCount",
		MType: models.Counter,
		Delta: int64Ptr(1),
	}}

	if err := makeJSONBatchRequest(metrics, cfg, srv.Client(), zap.NewNop().Sugar()); err != nil {
		t.Fatalf("makeJSONBatchRequest: %v", err)
	}
	if len(hashValues) != 0 {
		t.Fatalf("HashSHA256 header must be absent without key, got %v", hashValues)
	}
}
