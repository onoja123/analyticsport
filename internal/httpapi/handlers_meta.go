package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/storage"
)

type HealthChecker struct {
	Version string
	Checks  map[string]func(context.Context) error
}

const readinessTimeout = 3 * time.Second

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	respond(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.deps.Health.Version,
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
	defer cancel()

	type outcome struct {
		name string
		err  error
	}

	results := make([]outcome, len(s.deps.Health.Checks))
	var wg sync.WaitGroup
	i := 0
	for name, check := range s.deps.Health.Checks {
		results[i] = outcome{name: name}
		wg.Add(1)
		go func(idx int, fn func(context.Context) error) {
			defer wg.Done()
			results[idx].err = fn(ctx)
		}(i, check)
		i++
	}
	wg.Wait()

	details := make(map[string]string, len(results))
	ready := true
	for _, result := range results {
		switch {
		case result.err == nil:
			details[result.name] = "ok"
		case errors.Is(result.err, storage.ErrDisabled):

			details[result.name] = "disabled"
		default:
			details[result.name] = result.err.Error()
			ready = false
		}
	}

	status := http.StatusOK
	if !ready {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, envelope{Data: map[string]any{
		"ready":   ready,
		"version": s.deps.Health.Version,
		"checks":  details,
	}})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	respondError(w, r, apperr.New(apperr.CodeNotFound, http.StatusNotFound,
		"No route matches this path."))
}

func (s *Server) handleMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	respondError(w, r, apperr.New(apperr.CodeInvalidRequest, http.StatusMethodNotAllowed,
		"That method is not allowed on this path."))
}
