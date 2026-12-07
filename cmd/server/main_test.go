package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/DaMuG1337/MetricServices/internal/handler"
	"github.com/DaMuG1337/MetricServices/internal/storage"
	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"
)

// Вспомогательная функция для создания App с пустым логгером (чтобы не засорять вывод тестов)а
func newTestApp(s handler.Storage) *handler.App {
	// zap.NewNop() создаёт "пустой" логгер, который ничего не пишет
	nopLogger := zap.NewNop().Sugar()
	return handler.NewApp(s, nil, nopLogger)
}

func TestApp_postMetrics(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		path     string
		wantCode int
	}{
		{" Test 1: Проверочка gauge", http.MethodPost, "/update/gauge/testGauge/123.45", http.StatusOK},
		{" Test 2: Проверочка counter", http.MethodPost, "/update/counter/testCounter/10", http.StatusOK},
		{" Test 3: Мисс метод", http.MethodGet, "/update/gauge/testGauge/123.45", http.StatusMethodNotAllowed},
		{" Test 4: Неверный формат пути", http.MethodPost, "/invalid/path/format", http.StatusNotFound},
		{" Test 5: Пустое имя метрики", http.MethodPost, "/update/gauge//123.45", http.StatusNotFound},
		{" Test 6: Неверное значение gauge", http.MethodPost, "/update/gauge/testGauge/invalidValue", http.StatusBadRequest},
		{" Test 7: Неверное значение counter", http.MethodPost, "/update/counter/testCounter/invalidValue", http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := storage.NewMemStorage("", false)
			if err != nil {
				t.Fatal(err)
			}
			app := newTestApp(st)

			r := chi.NewRouter()
			r.Post("/update/{type}/{name}/{value}", app.PostMetrics)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path, nil)
			r.ServeHTTP(w, req)

			if w.Code != tt.wantCode {
				t.Errorf("Не так = %v, Надо бы так %v", w.Code, tt.wantCode)
			}
		})
	}
}

func TestApp_getMetrics(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		wantCode  int
		wantValue string
	}{
		{"Первая проверка", http.MethodGet, "/value/gauge/Alloc", http.StatusOK, "123"},
		{"Вторая проверка", http.MethodGet, "/value/counter/PollCount", http.StatusOK, "42"},
		{"Третья попытка", http.MethodPost, "/value/gauge/Alloc", http.StatusMethodNotAllowed, ""},
		{"Четвёртая проверка", http.MethodGet, "/value/gauge/bobo", http.StatusNotFound, "Метрика по имени не найдена\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := storage.NewMemStorage("", false)
			if err != nil {
				t.Fatal(err)
			}
			st.SetGauge("Alloc", 123)
			st.SetCounter("PollCount", 42)
			app := newTestApp(st)

			r := chi.NewRouter()
			r.Get("/value/{type}/{name}", app.GetMetrics)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path, nil)
			r.ServeHTTP(w, req)

			if w.Code != tt.wantCode {
				t.Errorf("Ожидался статус %d, получен %d", tt.wantCode, w.Code)
				return
			}
			if w.Body.String() != tt.wantValue {
				t.Errorf("Ожидалось тело %q, получено %q", tt.wantValue, w.Body.String())
			}
		})
	}
}

func TestApp_postJSONMetrics(t *testing.T) {
	tests := []struct {
		name         string
		method       string
		body         string
		expectedCode int
	}{
		{"Первая проверка", http.MethodPost, `{"id": "Alloc", "type": "gauge", "value": 123}`, http.StatusOK},
		{"valid counter", http.MethodPost, `{"id":"PollCount","type":"counter","delta":5}`, http.StatusOK},
		{"invalid json", http.MethodPost, `{invalid`, http.StatusBadRequest},
		{"empty id", http.MethodPost, `{"id":"","type":"gauge","value":123}`, http.StatusNotFound},
		{"nil value", http.MethodPost, `{"id":"Alloc","type":"gauge"}`, http.StatusBadRequest},
		{"nil delta", http.MethodPost, `{"id":"PollCount","type":"counter"}`, http.StatusBadRequest},
		{"unknown type", http.MethodPost, `{"id":"Alloc","type":"unknown","value":123}`, http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := storage.NewMemStorage("", false)
			if err != nil {
				t.Fatal(err)
			}
			app := newTestApp(st)

			r := chi.NewRouter()
			r.Post("/update", app.PostMetricsJSON)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, "/update", strings.NewReader(tt.body))
			r.ServeHTTP(w, req)

			if w.Code != tt.expectedCode {
				t.Errorf("code = %d, want %d", w.Code, tt.expectedCode)
			}
		})
	}
}

func TestApp_getJSONMetrics(t *testing.T) {
	tests := []struct {
		name         string
		method       string
		body         string
		setup        func(s handler.Storage)
		expectedCode int
		expectedBody string
	}{
		{
			name:   "valid gauge",
			method: http.MethodPost,
			body:   `{"id":"Alloc","type":"gauge"}`,
			setup: func(s handler.Storage) {
				s.SetGauge("Alloc", 123.45)
			},
			expectedCode: http.StatusOK,
			expectedBody: `{"id":"Alloc","type":"gauge","value":123.45}`,
		},
		{
			name:   "valid counter",
			method: http.MethodPost,
			body:   `{"id":"PollCount","type":"counter"}`,
			setup: func(s handler.Storage) {
				s.AddCounter("PollCount", 5)
			},
			expectedCode: http.StatusOK,
			expectedBody: `{"id":"PollCount","type":"counter","delta":5}`,
		},
		{
			name:         "metric not found",
			method:       http.MethodPost,
			body:         `{"id":"Unknown","type":"gauge"}`,
			setup:        func(s handler.Storage) {},
			expectedCode: http.StatusNotFound,
			expectedBody: "",
		},
		{
			name:         "invalid json",
			method:       http.MethodPost,
			body:         `{invalid`,
			setup:        func(s handler.Storage) {},
			expectedCode: http.StatusBadRequest,
			expectedBody: "",
		},
		{
			name:         "empty id",
			method:       http.MethodPost,
			body:         `{"id":"","type":"gauge"}`,
			setup:        func(s handler.Storage) {},
			expectedCode: http.StatusNotFound,
			expectedBody: "",
		},
		{
			name:         "unknown type",
			method:       http.MethodPost,
			body:         `{"id":"Alloc","type":"unknown"}`,
			setup:        func(s handler.Storage) {},
			expectedCode: http.StatusBadRequest,
			expectedBody: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := storage.NewMemStorage("", false)
			if err != nil {
				t.Fatal(err)
			}
			tt.setup(st)

			app := newTestApp(st)

			r := chi.NewRouter()
			r.Post("/value", app.GetMetricsJSON)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, "/value", strings.NewReader(tt.body))
			r.ServeHTTP(w, req)

			if w.Code != tt.expectedCode {
				t.Errorf("code = %d, want %d", w.Code, tt.expectedCode)
			}
			if tt.expectedBody != "" && strings.TrimSpace(w.Body.String()) != tt.expectedBody {
				t.Errorf("body = %q, want %q", w.Body.String(), tt.expectedBody)
			}
		})
	}
}

func TestApp_CheckDB(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatalf("Ошибка создания sqlmock: %v", err)
	}
	defer db.Close()

	// Создаем App БЕЗ базы (передаём nil в storage)
	app := newTestApp(nil)

	t.Run("База не сконфигурирована", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		w := httptest.NewRecorder()

		app.CheckDB(nil, false)(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("код = %d, ожидался %d", w.Code, http.StatusOK)
		}
	})

	t.Run("База сконфигурирована, но не подключена", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		w := httptest.NewRecorder()

		app.CheckDB(nil, true)(w, req)

		if w.Code != http.StatusInternalServerError {
			t.Errorf("код = %d, ожидался %d", w.Code, http.StatusInternalServerError)
		}
	})

	tests := []struct {
		name        string
		mockPingErr error
		wantCode    int
	}{
		{"База доступна", nil, http.StatusOK},
		{"База недоступна", sqlmock.ErrCancelled, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.mockPingErr != nil {
				mock.ExpectPing().WillReturnError(tt.mockPingErr)
			} else {
				mock.ExpectPing().WillReturnError(nil)
			}

			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			w := httptest.NewRecorder()

			app.CheckDB(db, true)(w, req)

			if w.Code != tt.wantCode {
				t.Errorf("код = %d, ожидался %d", w.Code, tt.wantCode)
			}
		})
	}
}
