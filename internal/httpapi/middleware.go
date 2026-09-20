package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/ratelimit"
	"github.com/onoja123/analyticsport/pkg/crypto"
	"github.com/onoja123/analyticsport/pkg/logger"
)

func chiURLParam(r *http.Request, name string) string { return chi.URLParam(r, name) }

type contextKey int

const identityKey contextKey = iota

const requestIDHeader = "X-Request-ID"

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.Header.Get(requestIDHeader))
		if id == "" || len(id) > 128 {
			id = uuid.NewString()
		}
		w.Header().Set(requestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(logger.WithField(r.Context(), logger.FieldRequestID, id)))
	})
}

func injectLogger(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(logger.Into(r.Context(), log)))
		})
	}
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		wrapped := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		next.ServeHTTP(wrapped, r)

		ctx := r.Context()
		attrs := []any{
			slog.String("method", r.Method),
			slog.String("path", routePattern(r)),
			slog.Int("status", wrapped.Status()),
			slog.Int("bytes", wrapped.BytesWritten()),
			slog.Duration("duration", time.Since(start)),
		}
		switch {
		case wrapped.Status() >= http.StatusInternalServerError:
			logger.From(ctx).ErrorContext(ctx, "request", attrs...)
		case wrapped.Status() >= http.StatusBadRequest:
			logger.From(ctx).InfoContext(ctx, "request", attrs...)
		default:
			logger.From(ctx).InfoContext(ctx, "request", attrs...)
		}
	})
}

func routePattern(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pattern := rctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return r.URL.Path
}

func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			if recovered == http.ErrAbortHandler {
				panic(recovered)
			}
			ctx := r.Context()
			logger.From(ctx).ErrorContext(ctx, "handler panicked",
				slog.Any("panic", recovered),
				slog.String("stack", string(debug.Stack())))
			respondError(w, r, apperr.Internal(fmt.Errorf("panic: %v", recovered)))
		}()
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("Permissions-Policy", "interest-cohort=()")
		next.ServeHTTP(w, r)
	})
}

func hsts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func limitBody(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}

func dashboardCORS(allowedOrigins []string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		allowed[strings.TrimRight(origin, "/")] = struct{}{}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := strings.TrimRight(r.Header.Get("Origin"), "/")
			if origin != "" {
				if _, ok := allowed[origin]; ok {
					h := w.Header()
					h.Set("Access-Control-Allow-Origin", origin)
					h.Set("Access-Control-Allow-Credentials", "true")
					h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, "+requestIDHeader)
					h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
					h.Set("Access-Control-Max-Age", "600")
					h.Add("Vary", "Origin")
				}
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func collectCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Headers", "Content-Type")
		h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		h.Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type authenticator struct {
	tokens  *auth.TokenIssuer
	apiKeys *auth.APIKeyStore
	cookie  string
}

func (a *authenticator) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, err := a.identify(r)
		if err != nil {
			respondError(w, r, err)
			return
		}

		ctx := context.WithValue(r.Context(), identityKey, identity)
		ctx = logger.WithField(ctx, logger.FieldUserID, identity.UserID.String())
		if identity.OrganizationID != nil {
			ctx = logger.WithField(ctx, logger.FieldOrganizationID, identity.OrganizationID.String())
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

const apiKeyScheme = "ApiKey "

func (a *authenticator) identify(r *http.Request) (*auth.Identity, error) {
	header := r.Header.Get("Authorization")

	switch {
	case strings.HasPrefix(header, apiKeyScheme):
		key, err := a.apiKeys.Authenticate(r.Context(), strings.TrimSpace(header[len(apiKeyScheme):]))
		if err != nil {
			return nil, err
		}
		return &auth.Identity{
			UserID:         key.UserID,
			APIKeyID:       &key.ID,
			OrganizationID: &key.OrganizationID,
		}, nil

	case strings.HasPrefix(header, "Bearer "):
		userID, _, err := a.tokens.Verify(strings.TrimSpace(header[len("Bearer "):]))
		if err != nil {
			return nil, err
		}
		return &auth.Identity{UserID: userID}, nil
	}

	cookie, err := r.Cookie(a.cookie)
	if err != nil || cookie.Value == "" {
		return nil, apperr.Unauthorized("Authentication is required.")
	}
	userID, _, err := a.tokens.Verify(cookie.Value)
	if err != nil {
		return nil, err
	}
	return &auth.Identity{UserID: userID}, nil
}

func identityFrom(ctx context.Context) (*auth.Identity, error) {
	identity, ok := ctx.Value(identityKey).(*auth.Identity)
	if !ok || identity == nil {
		return nil, apperr.Unauthorized("Authentication is required.")
	}
	return identity, nil
}

func rateLimit(limiter *ratelimit.Limiter, name string, limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := name + ":" + crypto.HashHex(clientAddress(r))[:16]
			result, err := limiter.Allow(r.Context(), key, limit, window)
			if err != nil {
				respondError(w, r, apperr.New(apperr.CodeUnavailable, http.StatusServiceUnavailable,
					"Rate limiting is unavailable; try again shortly.").WithCause(err))
				return
			}

			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(result.Limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(result.Remaining))
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(result.ResetAt.Unix(), 10))

			if !result.Allowed {
				w.Header().Set("Retry-After", strconv.Itoa(int(result.RetryAfter.Seconds())+1))
				respondError(w, r, apperr.New(apperr.CodeRateLimited, http.StatusTooManyRequests,
					"Too many requests. Try again shortly."))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func clientAddress(r *http.Request) string {
	host, _, err := splitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func splitHostPort(addr string) (string, string, error) {
	idx := strings.LastIndex(addr, ":")
	if idx < 0 {
		return addr, "", fmt.Errorf("no port in %q", addr)
	}
	return addr[:idx], addr[idx+1:], nil
}
