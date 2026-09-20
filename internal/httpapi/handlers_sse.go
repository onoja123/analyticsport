package httpapi

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/pkg/logger"
)

const (
	sseInterval  = 2 * time.Second
	sseHeartbeat = 20 * time.Second

	sseMaxDuration = 30 * time.Minute
)

func (s *Server) handleImportEvents(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	importID, err := pathUUID(r, "import_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	current, err := s.deps.Imports.Get(r.Context(), identity.UserID, projectID, importID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		respondError(w, r, apperr.New(apperr.CodeUnavailable, http.StatusInternalServerError,
			"Streaming is not supported by this server."))
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache, no-transform")
	header.Set("Connection", "keep-alive")

	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if rc := http.NewResponseController(w); rc != nil {
		if err := rc.SetWriteDeadline(time.Time{}); err != nil {
			logger.From(r.Context()).DebugContext(r.Context(), "clear sse write deadline",
				slog.String("error", err.Error()))
		}
	}

	ctx := r.Context()
	stream := &sseStream{w: w, flusher: flusher}

	if err := stream.send("progress", renderImport(current)); err != nil {
		return
	}
	if current.Status.Terminal() {
		_ = stream.send("done", renderImport(current))
		return
	}

	ticker := time.NewTicker(sseInterval)
	defer ticker.Stop()
	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()
	deadline := time.NewTimer(sseMaxDuration)
	defer deadline.Stop()

	store := s.deps.Imports.Store()
	last := renderImport(current)

	for {
		select {
		case <-ctx.Done():
			return

		case <-deadline.C:
			_ = stream.send("timeout", map[string]string{
				"message": "The progress stream was closed after 30 minutes. Reconnect to continue watching.",
			})
			return

		case <-heartbeat.C:
			if err := stream.comment("keep-alive"); err != nil {
				return
			}

		case <-ticker.C:
			imp, err := store.ByProjectAndID(ctx, projectID, importID)
			if err != nil {
				_ = stream.send("error", map[string]string{"message": apperr.From(err).Message})
				return
			}

			next := renderImport(imp)
			if !sameProgress(last, next) {
				if err := stream.send("progress", next); err != nil {
					return
				}
				last = next
			}
			if imp.Status.Terminal() {
				_ = stream.send("done", next)
				return
			}
		}
	}
}

func sameProgress(a, b importResponse) bool {
	return a.Status == b.Status &&
		a.Progress == b.Progress &&
		len(a.Warnings) == len(b.Warnings)
}

type sseStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func (s *sseStream) send(event string, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode sse payload: %w", err)
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, encoded); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

func (s *sseStream) comment(text string) error {
	if _, err := fmt.Fprintf(s.w, ": %s\n\n", text); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}
