package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/exports"
)

type exportResponse struct {
	ID           uuid.UUID          `json:"id"`
	ProjectID    uuid.UUID          `json:"project_id"`
	Format       exports.Format     `json:"format"`
	Dataset      exports.Dataset    `json:"dataset"`
	DateFrom     string             `json:"date_from"`
	DateTo       string             `json:"date_to"`
	Metrics      []analytics.Metric `json:"metrics"`
	Status       exports.Status     `json:"status"`
	RowCount     int64              `json:"row_count"`
	ByteSize     int64              `json:"byte_size"`
	Filename     string             `json:"filename"`
	DownloadURL  string             `json:"download_url,omitempty"`
	ErrorCode    string             `json:"error_code,omitempty"`
	ErrorMessage string             `json:"error_message,omitempty"`
	ExpiresAt    *time.Time         `json:"expires_at"`
	CompletedAt  *time.Time         `json:"completed_at"`
	CreatedAt    time.Time          `json:"created_at"`
}

func renderExport(e *exports.Export) exportResponse {
	out := exportResponse{
		ID:           e.ID,
		ProjectID:    e.ProjectID,
		Format:       e.Format,
		Dataset:      e.Dataset,
		DateFrom:     analytics.FormatDate(e.DateFrom),
		DateTo:       analytics.FormatDate(e.DateTo),
		Metrics:      e.Metrics,
		Status:       e.Status,
		RowCount:     e.RowCount,
		ByteSize:     e.ByteSize,
		Filename:     e.Filename(),
		ErrorCode:    e.ErrorCode,
		ErrorMessage: e.ErrorMessage,
		ExpiresAt:    e.ExpiresAt,
		CompletedAt:  e.CompletedAt,
		CreatedAt:    e.CreatedAt,
	}
	if e.Status == exports.StatusCompleted {
		out.DownloadURL = APIPrefix + "/projects/" + e.ProjectID.String() + "/exports/" + e.ID.String() + "/download"
	}
	if out.Metrics == nil {
		out.Metrics = []analytics.Metric{}
	}
	return out
}

type createExportRequest struct {
	Format   string   `json:"format"`
	Dataset  string   `json:"dataset"`
	DateFrom string   `json:"date_from"`
	DateTo   string   `json:"date_to"`
	Metrics  []string `json:"metrics"`
}

func (s *Server) handleCreateExport(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req createExportRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	export, err := s.deps.Exports.Create(r.Context(), identity.UserID, projectID, exports.CreateInput{
		Format:   req.Format,
		Dataset:  req.Dataset,
		DateFrom: req.DateFrom,
		DateTo:   req.DateTo,
		Metrics:  req.Metrics,
	})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusAccepted, renderExport(export), map[string]any{
		"note": "Exports are generated in the background. Poll this export until its status is completed, then download it.",
	})
}

func (s *Server) handleListExports(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	params, err := paginationParams(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	page, err := s.deps.Exports.List(r.Context(), identity.UserID, projectID, params)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondPage(w, page, renderExport)
}

func (s *Server) handleGetExport(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	exportID, err := pathUUID(r, "export_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	export, err := s.deps.Exports.Get(r.Context(), identity.UserID, projectID, exportID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, renderExport(export))
}

func (s *Server) handleDownloadExport(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	exportID, err := pathUUID(r, "export_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	download, err := s.deps.Exports.Download(r.Context(), identity.UserID, projectID, exportID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	if download.RedirectURL != "" {
		http.Redirect(w, r, download.RedirectURL, http.StatusFound)
		return
	}

	h := w.Header()
	h.Set("Content-Type", download.ContentType)
	h.Set("Content-Disposition", "attachment; filename=\""+download.Filename+"\"")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(download.Content)
}
