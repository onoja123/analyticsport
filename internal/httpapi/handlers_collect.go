package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/tracking"
)

const (
	collectMaxBodyBytes = 64 << 10
	csvMultipartMemory  = 8 << 20
)

type collectRequest struct {
	tracking.IncomingEvent
	Events []tracking.IncomingEvent `json:"events,omitempty"`
}

func (s *Server) handleCollect(w http.ResponseWriter, r *http.Request) {
	var req collectRequest
	if err := decodeCollectBody(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	events := req.Events
	trackingID := req.ProjectID
	if len(events) == 0 {
		events = []tracking.IncomingEvent{req.IncomingEvent}
	} else if trackingID == "" {
		trackingID = events[0].ProjectID
	}
	if trackingID == "" {
		respondError(w, r, apperr.Validation("project_id is required."))
		return
	}

	client := s.deps.Extractor.Extract(r)
	result, err := s.deps.Tracking.Collect(r.Context(), trackingID, events, client)
	if err != nil {
		respondError(w, r, err)
		return
	}

	rejected := make(map[string]int, len(result.Rejected))
	for _, rejection := range result.Rejected {
		rejected[rejection.Code]++
	}
	RecordCollected(result.Accepted, rejected)

	if result.Accepted == len(events) && len(result.Warnings) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	respond(w, http.StatusAccepted, result)
}

func decodeCollectBody(r *http.Request, dst *collectRequest) error {
	mediaType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	switch strings.TrimSpace(mediaType) {
	case "", "application/json", "text/plain":
	default:
		return apperr.New(apperr.CodeUnsupportedMedia, http.StatusUnsupportedMediaType,
			"The request body must be JSON.")
	}

	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return apperr.New(apperr.CodePayloadTooLarge, http.StatusRequestEntityTooLarge,
				"The event payload is too large.")
		}
		return apperr.Invalid("The event payload is not valid JSON.")
	}
	return nil
}

func (s *Server) handleCollectPixel(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("e")
	if raw == "" {
		writePixel(w)
		return
	}

	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		writePixel(w)
		return
	}

	var event tracking.IncomingEvent
	if err := json.Unmarshal(decoded, &event); err != nil {
		writePixel(w)
		return
	}
	if event.ProjectID == "" {
		writePixel(w)
		return
	}

	client := s.deps.Extractor.Extract(r)

	if _, err := s.deps.Tracking.Collect(r.Context(), event.ProjectID, []tracking.IncomingEvent{event}, client); err != nil {
		respondPixelError(w, r, err)
		return
	}
	writePixel(w)
}

var transparentGIF = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00, 0x80, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x21, 0xf9, 0x04, 0x01, 0x00, 0x00, 0x00,
	0x00, 0x2c, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x02, 0x02,
	0x44, 0x01, 0x00, 0x3b,
}

func writePixel(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "image/gif")
	h.Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	h.Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(transparentGIF)
}

func respondPixelError(w http.ResponseWriter, r *http.Request, err error) {
	if apperr.Is(err, apperr.CodeRateLimited) {
		respondError(w, r, err)
		return
	}
	writePixel(w)
}
