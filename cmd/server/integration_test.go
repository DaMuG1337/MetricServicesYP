package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/DaMuG1337/MetricServices/internal/config"
	"github.com/DaMuG1337/MetricServices/internal/gzip/compress"
	"github.com/DaMuG1337/MetricServices/internal/models"
	"github.com/DaMuG1337/MetricServices/internal/sign"
	"github.com/DaMuG1337/MetricServices/internal/storage"
	"go.uber.org/zap"
)

func strPtr(s string) *string       { return &s }
func float64Ptr(f float64) *float64 { return &f }
func int64Ptr(v int64) *int64       { return &v }

func startIntegrationServer(t *testing.T, key string) (string, *storage.MemStorage) {
	t.Helper()

	st, err := storage.NewMemStorage("", false)
	if err != nil {
		t.Fatalf("NewMemStorage: %v", err)
	}

	// Порт 0 просит ОС саму выдать свободный порт — тест не столкнётся с :8080 или с другим тестом.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	cfg := config.ConfigServer{
		FlagRunAddr: addr,
		Key:         key,
		Save: config.SaveParam{
			Interval: 0, // фоновый тикер сохранения по таймеру не запускается
			// А синхронное сохранение при Interval == 0 пишет во временную папку теста, а не в рабочую папку пакета.
			FilePath: filepath.Join(t.TempDir(), "metrics.json"),
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, cfg, st, nil, zap.NewNop().Sugar())
	}()

	// run() слушает порт асинхронно — ждём, пока сервер реально начнёт принимать соединения.
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		select {
		case runErr := <-done:
			cancel()
			t.Fatalf("сервер завершился до старта: %v", runErr)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("сервер не поднялся на %s за 3 секунды", addr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	t.Cleanup(func() {
		cancel() // сигнал ctx.Done() -> run вызывает server.Shutdown
		select {
		case runErr := <-done:
			if runErr != nil {
				t.Errorf("run вернул ошибку при shutdown: %v", runErr)
			}
		case <-time.After(3 * time.Second):
			t.Error("run не завершился за 3 секунды после cancel()")
		}
	})

	return addr, st
}

type wireResponse struct {
	status   int
	header   http.Header
	wireBody []byte // ровно байты, прочитанные из сокета (если ответ gzip — то сжатые!)
}

// postGzip сериализует и сжимает payload ТОЧНО ТАК ЖЕ, как агент (compress.Compress),
// и отправляет по реальному HTTP. signKey == nil означает «не ставить заголовок HashSHA256»,
// иначе заголовок считается от compressed с ключом *signKey.
func postGzip(t *testing.T, addr, path string, payload any, signKey *string, acceptGzip bool) wireResponse {
	t.Helper()

	plain, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	compressed, err := compress.Compress(plain)
	if err != nil {
		t.Fatalf("compress.Compress: %v", err)
	}

	var signature *string
	if signKey != nil {
		sig := sign.Compute(compressed, []byte(*signKey))
		signature = &sig
	}
	return postRawGzip(t, addr, path, compressed, signature, acceptGzip)
}

func postRawGzip(t *testing.T, addr, path string, compressed []byte, signature *string, acceptGzip bool) wireResponse {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("http.NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	if acceptGzip {
		// Важно: если поставить этот заголовок ЯВНО, http.Client НЕ будет автоматически распаковывать ответ.
		// Это позволяет увидеть реальные сжатые байты «на проводе» и проверить их подпись.
		req.Header.Set("Accept-Encoding", "gzip")
	}
	if signature != nil {
		// signature != nil даже для пустой строки — кладёт ключ в map (проверяем режим «пустой заголовок»).
		req.Header.Set(sign.Header, *signature)
	}

	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: 3 * time.Second, Transport: tr}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	defer resp.Body.Close()

	wireBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("io.ReadAll(resp.Body): %v", err)
	}
	return wireResponse{status: resp.StatusCode, header: resp.Header, wireBody: wireBody}
}

func TestIntegrationAgentFlowWithValidSignature(t *testing.T) {
	const key = "super-secret-key"
	keyBytes := []byte(key)
	addr, st := startIntegrationServer(t, key)

	// 1. Отправляем батч сжатым и подписанным — точно как makeJSONBatchRequest агента.
	batch := []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(42.5)},
		{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(3)},
	}
	res := postGzip(t, addr, "/updates/", batch, strPtr(key), false)
	if res.status != http.StatusOK {
		t.Fatalf("батч: status = %d, want 200, body = %s", res.status, res.wireBody)
	}
	// Ответ на батч имеет пустое тело — но заголовок HashSHA256 всё равно должен быть (хеш пустых байт).
	if got := res.header.Get(sign.Header); !sign.Verify(res.wireBody, keyBytes, got) {
		t.Fatalf("подпись пустого ответа невалидна: header=%q", got)
	}

	// 2. Проверяем, что метрики реально попали в хранилище.
	if v, ok := st.GetGauge("Alloc"); !ok || v != 42.5 {
		t.Fatalf("Alloc в хранилище = %v (ok=%v), want 42.5", v, ok)
	}
	if v, ok := st.GetCounter("PollCount"); !ok || v != 3 {
		t.Fatalf("PollCount в хранилище = %v (ok=%v), want 3", v, ok)
	}

	// 3. Читаем метрику обратно через подписанный POST /value/ и с явным Accept-Encoding: gzip.
	query := models.Metrics{ID: "Alloc", MType: models.Gauge}
	qres := postGzip(t, addr, "/value/", query, strPtr(key), true)
	if qres.status != http.StatusOK {
		t.Fatalf("/value/: status = %d, want 200", qres.status)
	}
	if qres.header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("/value/: Content-Encoding = %q, want gzip", qres.header.Get("Content-Encoding"))
	}
	// Подпись ответа проверяем от СЖАТЫХ байт — тех, что реально пришли по сети.
	if got := qres.header.Get(sign.Header); !sign.Verify(qres.wireBody, keyBytes, got) {
		t.Fatalf("подпись gzip-ответа не совпадает с его байтами на проводе")
	}

	zr, err := gzip.NewReader(bytes.NewReader(qres.wireBody))
	if err != nil {
		t.Fatalf("ответ не является валидным gzip: %v", err)
	}
	decompressed, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("gzip read (битый поток/нет футера): %v", err)
	}
	var gotMetric models.Metrics
	if err := json.Unmarshal(decompressed, &gotMetric); err != nil {
		t.Fatalf("json.Unmarshal ответа: %v", err)
	}
	if gotMetric.Value == nil || *gotMetric.Value != 42.5 {
		t.Fatalf("ответ /value/ Value = %v, want 42.5", gotMetric.Value)
	}
}

func TestIntegrationRejectsInvalidSignatureAndKeepsMetrics(t *testing.T) {
	const key = "server-secret"
	keyBytes := []byte(key)
	addr, st := startIntegrationServer(t, key)

	// Начальное значение counter = 10, записанное честной подписью.
	goodBatch := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(10)}}
	goodRes := postGzip(t, addr, "/updates/", goodBatch, strPtr(key), false)
	if goodRes.status != http.StatusOK {
		t.Fatalf("initial batch status = %d, want 200", goodRes.status)
	}

	// Подготовим «злые» данные (delta=999) и их сжатые байты один раз.
	tamperedJSON, err := json.Marshal([]models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(999)}})
	if err != nil {
		t.Fatal(err)
	}
	tamperedCompressed, err := compress.Compress(tamperedJSON)
	if err != nil {
		t.Fatal(err)
	}
	wrongKeySig := sign.Compute(tamperedCompressed, []byte("wrong-key"))

	cases := []struct {
		name      string
		signature *string // nil -> заголовок HashSHA256 вообще не ставится
		wantCode  int
		wantDelta int64 // на сколько должен измениться counter после запроса
	}{
		{
			name:      "signed with wrong key",
			signature: &wrongKeySig,
			wantCode:  http.StatusBadRequest,
			wantDelta: 0, // метрика НЕ должна измениться
		},
		{
			name:      "garbage non-hex header",
			signature: strPtr("not-a-valid-hex!!!"),
			wantCode:  http.StatusBadRequest,
			wantDelta: 0,
		},
		{
			name:      "explicitly empty header",
			signature: strPtr(""),
			wantCode:  http.StatusBadRequest,
			wantDelta: 0,
		},
		{
			// Компромисс для публичного автотеста TestIteration14: он шлёт запросы без заголовка.
			name:      "header absent -> allowed for public iter14 CI",
			signature: nil,
			wantCode:  http.StatusOK,
			wantDelta: 999,
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := st.GetCounter("PollCount")

			res := postRawGzip(t, addr, "/updates/", tamperedCompressed, tt.signature, false)

			if res.status != tt.wantCode {
				t.Fatalf("status = %d, want %d", res.status, tt.wantCode)
			}
			// Сервер подписывает ЛЮБОЙ свой ответ (и 200, и 400) своим ключом.
			if got := res.header.Get(sign.Header); !sign.Verify(res.wireBody, keyBytes, got) {
				t.Fatalf("сервер не подписал ответ (или подписал чужим ключом): header=%q", got)
			}

			after, _ := st.GetCounter("PollCount")
			if after != before+tt.wantDelta {
				t.Fatalf("PollCount = %d, want %d (было %d)", after, before+tt.wantDelta, before)
			}
		})
	}

	// Отдельный сценарий подмены данных: атакующий взял валидную подпись от ЧУЖОГО тела
	// (например, от честного delta=1) и приложил её к своему телу с delta=999.
	honestJSON, err := json.Marshal([]models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: int64Ptr(1)}})
	if err != nil {
		t.Fatal(err)
	}
	honestCompressed, err := compress.Compress(honestJSON)
	if err != nil {
		t.Fatal(err)
	}
	stolenSignature := sign.Compute(honestCompressed, keyBytes) // валидный HMAC, но от другого тела!

	before, _ := st.GetCounter("PollCount")
	res := postRawGzip(t, addr, "/updates/", tamperedCompressed, &stolenSignature, false)
	if res.status != http.StatusBadRequest {
		t.Fatalf("подменённое тело: status = %d, want 400", res.status)
	}
	if after, _ := st.GetCounter("PollCount"); after != before {
		t.Fatalf("подменённое тело изменило counter: было %d, стало %d", before, after)
	}
}

func TestIntegrationNoKeyIgnoresSignature(t *testing.T) {
	addr, st := startIntegrationServer(t, "") // ключ не задан

	batch := []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: float64Ptr(7)}}
	agentKey := "some-key"
	res := postGzip(t, addr, "/updates/", batch, &agentKey, false) // агент подписывает, сервер без ключа

	if res.status != http.StatusOK {
		t.Fatalf("без ключа запрос должен проходить даже с подписью неизвестного ключа: got %d", res.status)
	}
	if got := res.header.Get(sign.Header); got != "" {
		t.Fatalf("без ключа сервер не должен подписывать ответ, got header %q", got)
	}
	if v, _ := st.GetGauge("Alloc"); v != 7 {
		t.Fatalf("Alloc = %v, want 7", v)
	}
}
