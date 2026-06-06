package observability

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
)

// Capturer is the small interface used by the API panic recovery middleware.
type Capturer interface {
	Capture(ctx context.Context, event Event) error
}

// RecoveryMiddleware captures panics before returning a generic 500 response.
func RecoveryMiddleware(logger *slog.Logger, capturer Capturer) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					return
				}

				stack := Stack()
				if capturer != nil {
					if err := capturer.Capture(r.Context(), Event{
						Message: "api panic",
						Error:   recovered,
						Stack:   stack,
						Tags: map[string]string{
							"method": r.Method,
							"path":   r.URL.Path,
						},
					}); err != nil {
						logger.WarnContext(r.Context(), "glitchtip_capture_failed", "error", err)
					}
				}

				logger.ErrorContext(r.Context(), "api_panic_recovered", "panic", fmt.Sprint(recovered))
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}()

			next.ServeHTTP(w, r)
		})
	}
}
