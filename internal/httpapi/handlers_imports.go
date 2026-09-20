package httpapi

import (
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/imports"
	"github.com/onoja123/analyticsport/internal/providers"
)

type importResponse struct {
	ID                uuid.UUID               `json:"id"`
	ProjectID         uuid.UUID               `json:"project_id"`
	Provider          providers.Name          `json:"provider"`
	Kind              imports.Kind            `json:"kind"`
	SourceProjectID   string                  `json:"source_project_id,omitempty"`
	SourceProjectName string                  `json:"source_project_name,omitempty"`
	Status            imports.Status          `json:"status"`
	Progress          imports.Progress        `json:"progress"`
	DateFrom          string                  `json:"date_from,omitempty"`
	DateTo            string                  `json:"date_to,omitempty"`
	Dimensions        []analytics.Dimension   `json:"dimensions"`
	Reconciliation    *imports.Reconciliation `json:"reconciliation,omitempty"`
	Warnings          []string                `json:"warnings,omitempty"`
	ErrorCode         string                  `json:"error_code,omitempty"`
	ErrorMessage      string                  `json:"error_message,omitempty"`
	StartedAt         *time.Time              `json:"started_at"`
	CompletedAt       *time.Time              `json:"completed_at"`
	CreatedAt         time.Time               `json:"created_at"`
}

func renderImport(i *imports.Import) importResponse {
	out := importResponse{
		ID:                i.ID,
		ProjectID:         i.ProjectID,
		Provider:          i.Provider,
		Kind:              i.Kind,
		SourceProjectID:   i.SourceProjectID,
		SourceProjectName: i.SourceProjectName,
		Status:            i.Status,
		Progress:          i.Progress(),
		Dimensions:        i.Dimensions,
		Reconciliation:    i.Reconciliation,
		Warnings:          i.Warnings,
		ErrorCode:         i.ErrorCode,
		ErrorMessage:      i.ErrorMessage,
		StartedAt:         i.StartedAt,
		CompletedAt:       i.CompletedAt,
		CreatedAt:         i.CreatedAt,
	}
	if i.DateFrom != nil {
		out.DateFrom = analytics.FormatDate(*i.DateFrom)
	}
	if i.DateTo != nil {
		out.DateTo = analytics.FormatDate(*i.DateTo)
	}
	if out.Dimensions == nil {
		out.Dimensions = []analytics.Dimension{}
	}
	return out
}

type createImportRequest struct {
	Provider        string   `json:"provider"`
	SourceProjectID string   `json:"source_project_id"`
	DateFrom        string   `json:"date_from"`
	DateTo          string   `json:"date_to"`
	Dimensions      []string `json:"dimensions"`
}

func (s *Server) handleCreateImport(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req createImportRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	imp, err := s.deps.Imports.Create(r.Context(), identity.UserID, projectID, imports.CreateInput{
		Provider:        req.Provider,
		SourceProjectID: req.SourceProjectID,
		DateFrom:        req.DateFrom,
		DateTo:          req.DateTo,
		Dimensions:      req.Dimensions,
	})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusAccepted, renderImport(imp), map[string]any{
		"progress_stream": fmt.Sprintf("%s/projects/%s/imports/%s/events", APIPrefix, projectID, imp.ID),
	})
}

const csvFormField = "file"

func (s *Server) handleCreateCSVImport(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	if err := r.ParseMultipartForm(csvMultipartMemory); err != nil {
		respondError(w, r, apperr.New(apperr.CodeInvalidCSV, http.StatusBadRequest,
			"The request must be a multipart form with a \"file\" field.").WithCause(err))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, header, err := r.FormFile(csvFormField)
	if err != nil {
		respondError(w, r, apperr.New(apperr.CodeInvalidCSV, http.StatusBadRequest,
			"A CSV file must be uploaded in the \"file\" field."))
		return
	}
	defer file.Close()

	result, err := s.deps.Imports.CreateFromCSV(r.Context(), identity.UserID, projectID, imports.CSVInput{
		Filename:    header.Filename,
		ContentType: header.Header.Get("Content-Type"),
		Body:        file,
	})
	if err != nil {
		respondError(w, r, err)
		return
	}

	respondWithMeta(w, http.StatusAccepted, renderImport(result.Import), map[string]any{
		"report":          result.Report,
		"progress_stream": fmt.Sprintf("%s/projects/%s/imports/%s/events", APIPrefix, projectID, result.Import.ID),
	})
}

func (s *Server) handleListImports(w http.ResponseWriter, r *http.Request) {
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

	page, err := s.deps.Imports.List(r.Context(), identity.UserID, projectID, params)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondPage(w, page, renderImport)
}

func (s *Server) handleGetImport(w http.ResponseWriter, r *http.Request) {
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

	imp, err := s.deps.Imports.Get(r.Context(), identity.UserID, projectID, importID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, renderImport(imp))
}

func (s *Server) handleReconcileImport(w http.ResponseWriter, r *http.Request) {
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

	imp, err := s.deps.Imports.Reconcile(r.Context(), identity.UserID, projectID, importID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusAccepted, renderImport(imp), map[string]any{
		"note": "Reconciliation runs in the background. Read the import again to see the refreshed result.",
	})
}

func (s *Server) handleCancelImport(w http.ResponseWriter, r *http.Request) {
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

	imp, err := s.deps.Imports.Cancel(r.Context(), identity.UserID, projectID, importID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusOK, renderImport(imp), map[string]any{
		"note": "A running import stops after the slice it is currently writing, so the data already imported stays consistent.",
	})
}
