// Package server assembles the HTTP surfaces: the public listener with its
// middleware chain and the private admin listener.
package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"

	"github.com/siddharthadhyani/gatehouse/internal/logging"
)

// Middleware wraps a handler. The chain is applied left to right, so the first
// middleware in the list sees the request first and the response last.
type Middleware func(http.Handler) http.Handler

// Chain composes middleware around h. Keeping this trivial and explicit means
// the order in main is the order in the stack trace, which is the only
// documentation that stays true.
func Chain(h http.Handler, mw ...Middleware) http.Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

// requestIDPattern is deliberately strict: an inbound ID is echoed to the
// client and written to logs, so it must not carry control characters or be
// unbounded in length.
var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID adopts an inbound X-Request-Id when it is well formed and generates
// one otherwise. The ID is put in the context and echoed on the response so a
// client can quote it in a support ticket.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !requestIDPattern.MatchString(id) {
			id = logging.NewRequestID()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(logging.WithRequestID(r.Context(), id)))
	})
}

// Recover turns a panic in any handler into a 500 instead of killing the
// connection with no response. The stack goes to the log, never to the client.
func Recover(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				rec := recover()
				if rec == nil {
					return
				}
				logger.ErrorContext(r.Context(), "panic recovered",
					slog.String("request_id", logging.RequestID(r.Context())),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Any("panic", rec),
					slog.String("stack", string(debug.Stack())))
				writeProblem(w, http.StatusInternalServerError, "internal_error",
					"the gateway failed to handle this request", logging.RequestID(r.Context()))
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// writeProblem emits the same JSON error shape as the proxy so clients only
// ever parse one error format.
func writeProblem(w http.ResponseWriter, status int, code, message, reqID string) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":       code,
			"message":    message,
			"request_id": reqID,
		},
	})
}
