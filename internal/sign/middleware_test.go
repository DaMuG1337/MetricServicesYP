package sign_test

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gzipmw "github.com/DaMuG1337/MetricServices/internal/gzip"
	"github.com/DaMuG1337/MetricServices/internal/sign"
)

func TestMiddlewareDisabledWithoutKey(t *testing.T) {
	h := sign.Middleware("")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(`{"id":"Alloc"}`))
	req.Header.Set(sign.Header, "wrong-signature")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get(sign.Header); got != "" {
		t.Fatalf("HashSHA256 = %q, want empty when key is not set", got)
	}
}

func TestMiddlewareValidRequestAndResponseSignature(t *testing.T) {
	const key = "secret"
	body := `{"id":"Alloc","type":"gauge","value":42}`

	h := sign.Middleware(key)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("handler ReadAll: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gotBody) // эхо: доказываем, что хендлер прочитал тело, а не EOF
	}))

	req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(body))
	req.Header.Set(sign.Header, sign.Compute([]byte(body), []byte(key)))
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != body {
		t.Fatalf("handler got body %q, want %q (r.Body не восстановили?)", rec.Body.String(), body)
	}
	wantRespHash := sign.Compute(rec.Body.Bytes(), []byte(key))
	if got := rec.Header().Get(sign.Header); got != wantRespHash {
		t.Fatalf("response HashSHA256 = %q, want %q", got, wantRespHash)
	}
}

func TestMiddlewareRejectsBadSignatureBeforeHandler(t *testing.T) {
	const key = "secret"
	body := `{"id":"Alloc","type":"gauge","value":42}`

	called := false // тест одногорутинный, sync/atomic здесь не нужен
	h := sign.Middleware(key)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name string
		sig  string
	}{
		{"wrong hash", sign.Compute([]byte("other body"), []byte(key))},
		{"garbage hex", "not-a-hex"},
		{"explicitly empty header", ""},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			called = false
			req := httptest.NewRequest(http.MethodPost, "/update", strings.NewReader(body))
			// Set кладёт ключ в map даже для пустого значения
			req.Header.Set(sign.Header, tt.sig)
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			if called {
				t.Fatal("handler was called for invalid signature — данные не отброшены!")
			}
			if got := rec.Header().Get(sign.Header); got == "" {
				t.Fatal("ответ 400 тоже должен подписываться сервером")
			}
		})
	}
}

func TestMiddlewareUnsignedRequestAndEmptyResponse(t *testing.T) {
	const key = "secret"

	h := sign.Middleware(key)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Заголовок HashSHA256 вообще не передаём — пропускаем для публичного автотеста
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	want := sign.Compute(nil, []byte(key))
	if got := rec.Header().Get(sign.Header); got != want {
		t.Fatalf("empty body HashSHA256 = %q, want %q", got, want)
	}
}

func TestMiddlewareWithGzip(t *testing.T) {
	const key = "secret"
	jsonBody := `{"id":"Alloc","type":"gauge","value":42}`

	// Сжимаем JSON в gzip — это то, что реально уйдёт по сети
	var compressedReq bytes.Buffer
	zw := gzip.NewWriter(&compressedReq)
	_, _ = zw.Write([]byte(jsonBody))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	wireBytes := compressedReq.Bytes()

	appHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := io.ReadAll(r.Body) // GzipMiddleware уже распаковал поток
		if err != nil {
			t.Errorf("read decompressed body: %v", err)
		}
		if string(got) != jsonBody {
			t.Errorf("handler received %q, want %q", got, jsonBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(jsonBody))
	})

	// Порядок как в cmd/server/main.go: sign.Middleware снаружи Gzip
	h := sign.Middleware(key)(gzipmw.GzipMiddleware(appHandler))

	req := httptest.NewRequest(http.MethodPost, "/updates/", bytes.NewReader(wireBytes))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(sign.Header, sign.Compute(wireBytes, []byte(key)))
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", rec.Header().Get("Content-Encoding"))
	}

	// Подпись ответа должна совпадать с хешем от РЕАЛЬНЫХ байт тела ответа (сжатых)
	if got, want := rec.Header().Get(sign.Header), sign.Compute(rec.Body.Bytes(), []byte(key)); got != want {
		t.Fatalf("response HashSHA256 = %q, want %q (hash от байт сжатого ответа)", got, want)
	}

	// И сжатый ответ должен быть целостным gzip-потоком (футер дописан ДО хеширования!)
	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("response is not valid gzip: %v", err)
	}
	decompressed, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip body: %v (футер gzip не был дописан до подсчёта хеша?)", err)
	}
	_ = zr.Close()
	if string(decompressed) != jsonBody {
		t.Fatalf("decompressed body = %q", decompressed)
	}
}
