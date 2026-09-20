package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/migrationflow"
	"github.com/onoja123/analyticsport/internal/providers"
)

type migrationResponse struct {
	ID                  uuid.UUID            `json:"id"`
	ProjectID           uuid.UUID            `json:"project_id"`
	SourceProvider      providers.Name       `json:"source_provider"`
	DestinationProvider providers.Name       `json:"destination_provider"`
	MigrationAt         *time.Time           `json:"migration_at"`
	Status              migrationflow.Status `json:"status"`
	ImportID            *uuid.UUID           `json:"import_id"`
	TrackingVerifiedAt  *time.Time           `json:"tracking_verified_at"`
	Notes               string               `json:"notes,omitempty"`
	CreatedAt           time.Time            `json:"created_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
}

func renderMigration(m *migrationflow.Migration) migrationResponse {
	return migrationResponse{
		ID:                  m.ID,
		ProjectID:           m.ProjectID,
		SourceProvider:      m.SourceProvider,
		DestinationProvider: m.DestinationProvider,
		MigrationAt:         m.MigrationAt,
		Status:              m.Status,
		ImportID:            m.ImportID,
		TrackingVerifiedAt:  m.TrackingVerifiedAt,
		Notes:               m.Notes,
		CreatedAt:           m.CreatedAt,
		UpdatedAt:           m.UpdatedAt,
	}
}

type createMigrationRequest struct {
	SourceProvider      string `json:"source_provider"`
	DestinationProvider string `json:"destination_provider"`
	MigrationAt         string `json:"migration_at"`
	Notes               string `json:"notes"`
}

func (s *Server) handleCreateMigration(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req createMigrationRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	migration, err := s.deps.Migrations.Create(r.Context(), identity.UserID, projectID,
		migrationflow.CreateInput{
			SourceProvider:      req.SourceProvider,
			DestinationProvider: req.DestinationProvider,
			MigrationAt:         req.MigrationAt,
			Notes:               req.Notes,
		})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusCreated, renderMigration(migration))
}

func (s *Server) handleListMigrations(w http.ResponseWriter, r *http.Request) {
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

	page, err := s.deps.Migrations.List(r.Context(), identity.UserID, projectID, params)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondPage(w, page, renderMigration)
}

func (s *Server) handleCurrentMigration(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	migration, err := s.deps.Migrations.Current(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	if migration == nil {
		respond(w, http.StatusOK, nil)
		return
	}
	respond(w, http.StatusOK, renderMigration(migration))
}

func (s *Server) handleGetMigration(w http.ResponseWriter, r *http.Request) {
	identity, projectID, migrationID, err := s.migrationScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	migration, err := s.deps.Migrations.Get(r.Context(), identity.UserID, projectID, migrationID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, renderMigration(migration))
}

type updateMigrationRequest struct {
	Status              *string `json:"status"`
	MigrationAt         *string `json:"migration_at"`
	DestinationProvider *string `json:"destination_provider"`
	ImportID            *string `json:"import_id"`
	Notes               *string `json:"notes"`
}

func (s *Server) handleUpdateMigration(w http.ResponseWriter, r *http.Request) {
	identity, projectID, migrationID, err := s.migrationScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req updateMigrationRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	migration, err := s.deps.Migrations.Update(r.Context(), identity.UserID, projectID, migrationID,
		migrationflow.UpdateInput{
			Status:              req.Status,
			MigrationAt:         req.MigrationAt,
			DestinationProvider: req.DestinationProvider,
			ImportID:            req.ImportID,
			Notes:               req.Notes,
		})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, renderMigration(migration))
}

func (s *Server) handleVerifyTracking(w http.ResponseWriter, r *http.Request) {
	identity, projectID, migrationID, err := s.migrationScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	migration, status, err := s.deps.Migrations.VerifyTracking(r.Context(), identity.UserID, projectID, migrationID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusOK, renderMigration(migration), map[string]any{
		"tracking": status,
	})
}

func (s *Server) handleMigrationReport(w http.ResponseWriter, r *http.Request) {
	identity, projectID, migrationID, err := s.migrationScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	report, err := s.deps.Migrations.Report(r.Context(), identity.UserID, projectID, migrationID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, report)
}

func (s *Server) migrationScope(r *http.Request) (*identityRef, uuid.UUID, uuid.UUID, error) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}
	migrationID, err := pathUUID(r, "migration_id")
	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}
	return identity, projectID, migrationID, nil
}
