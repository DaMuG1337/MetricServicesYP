package sign

import (
	"bytes"
	"io"
	"net/http"
)

// bufferedWriter накапливает статус, заголовки и тело ответа в памяти,
// не отправляя их в реальное соединение до flushTo.
type bufferedWriter struct {
	header http.Header
	buf    bytes.Buffer
	status int
}

func newBufferedWriter() *bufferedWriter {
	return &bufferedWriter{header: make(http.Header)}
}

func (bw *bufferedWriter) Header() http.Header {
	return bw.header
}

func (bw *bufferedWriter) WriteHeader(status int) {
	if bw.status != 0 {
		return
	}
	bw.status = status
}

func (bw *bufferedWriter) Write(p []byte) (int, error) {
	if bw.status == 0 {
		bw.status = http.StatusOK
	}
	return bw.buf.Write(p)
}

func (bw *bufferedWriter) flushTo(w http.ResponseWriter, key []byte) {
	// 1. Копируем заголовки хендлера в настоящий ResponseWriter (например, Content-Type и Content-Encoding).
	dst := w.Header()
	for k, values := range bw.header {
		dst[k] = append([]string(nil), values...)
	}

	// 2. Подписываем фактическое тело ответа — даже если оно пустое.
	dst.Set(Header, Compute(bw.buf.Bytes(), key))

	// 3. Отправляем статус, а затем тело. После WriteHeader заголовки уже не изменить!
	status := bw.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(bw.buf.Bytes())
}

// Middleware проверяет подпись входящего тела и подписывает ответ при заданном ключе.
func Middleware(key string) func(http.Handler) http.Handler {
	keyBytes := []byte(key)

	return func(next http.Handler) http.Handler {
		// Ключ пустой — подпись отключена, отдаём next без обёрток вообще.
		if len(keyBytes) == 0 {
			return next
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bw := newBufferedWriter()
			defer bw.flushTo(w, keyBytes) // выполнится на ЛЮБОМ выходе из функции: и 200, и 400

			// Проверяем подпись, если клиент прислал заголовок HashSHA256.
			if _, exists := r.Header[http.CanonicalHeaderKey(Header)]; exists {
				body, err := io.ReadAll(r.Body)
				_ = r.Body.Close()
				if err != nil {
					http.Error(bw, "не удалось прочитать тело запроса", http.StatusBadRequest)
					return
				}
				if !Verify(body, keyBytes, r.Header.Get(Header)) {
					http.Error(bw, "неверная подпись HashSHA256", http.StatusBadRequest)
					return
				}
				// Возвращаем хендлеру возможность прочитать тело с начала.
				r.Body = io.NopCloser(bytes.NewReader(body))
			}

			next.ServeHTTP(bw, r)
		})
	}
}
