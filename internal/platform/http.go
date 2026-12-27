package platform

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type ctxKey struct{}

// RequestID is the correlation ID that follows a request across services and events.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func Error(w http.ResponseWriter, status int, msg string) {
	if status == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
		w.Header().Set("Retry-After", "1")
	}
	JSON(w, status, map[string]string{"error": msg})
}

func Decode(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

// ID accepts either a JSON string or a JSON number.
type ID string

func (i *ID) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*i = ID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*i = ID(n.String())
	return nil
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(s int) { r.status = s; r.ResponseWriter.WriteHeader(s) }

// Middleware adds the correlation ID, metrics and one log line per failed or slow request.
// Successful requests are sampled to keep logging from becoming the bottleneck under load.
func Middleware(service string, next http.Handler) http.Handler {
	logAll := Env("LOG_ALL_REQUESTS", "") == "true"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			writeMetrics(w)
			return
		}
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 64 {
			id = NewID("req")
			r.Header.Set("X-Request-ID", id)
		}
		if w.Header().Get("X-Request-ID") == "" {
			w.Header().Set("X-Request-ID", id)
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, id))
		rec := &recorder{ResponseWriter: w, status: 200}
		start := time.Now()
		next.ServeHTTP(rec, r)
		d := time.Since(start)
		route := r.Pattern
		if route == "" {
			route = "other"
		}
		observe(service, route, rec.status, d.Seconds())
		failed := rec.status >= 500
		if logAll || failed || d > 500*time.Millisecond || strings.HasPrefix(id, "trace") {
			level := slog.LevelInfo
			if failed {
				level = slog.LevelError
			}
			slog.Log(r.Context(), level, "request", "request_id", id, "method", r.Method,
				"path", r.URL.Path, "status", rec.status, "ms", d.Milliseconds())
		}
	})
}

// Serve runs until ctx is cancelled, then drains in-flight requests.
func Serve(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}
}
