package httpapi

import (
	"bytes"
	"net/http"
	"time"

	"github.com/onoja123/analyticsport/tracker"
)

const trackerCacheSeconds = 3600

func (s *Server) handleTrackerScript(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "application/javascript; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=3600, stale-while-revalidate=86400")
	h.Set("ETag", tracker.ETag)
	h.Set("X-Content-Type-Options", "nosniff")

	if match := r.Header.Get("If-None-Match"); match == tracker.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	http.ServeContent(w, r, "analyticsport.js", trackerModTime, bytes.NewReader(tracker.Script))
}

var trackerModTime = time.Now().UTC()
