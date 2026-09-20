package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/projects"
)

type projectResponse struct {
	ID             uuid.UUID             `json:"id"`
	OrganizationID uuid.UUID             `json:"organization_id"`
	Name           string                `json:"name"`
	Slug           string                `json:"slug"`
	TrackingID     string                `json:"tracking_id"`
	Timezone       string                `json:"timezone"`
	TrackingMode   projects.TrackingMode `json:"tracking_mode"`
	BotFiltering   bool                  `json:"bot_filtering"`
	EnforceDomains bool                  `json:"enforce_domains"`
	RetentionDays  *int                  `json:"retention_days"`
	FirstEventAt   *time.Time            `json:"first_event_at"`
	LastEventAt    *time.Time            `json:"last_event_at"`
	Snippet        snippetResponse       `json:"snippet"`
	CreatedAt      time.Time             `json:"created_at"`
	UpdatedAt      time.Time             `json:"updated_at"`
}

type snippetResponse struct {
	ScriptURL  string `json:"script_url"`
	CollectURL string `json:"collect_url"`
	TrackingID string `json:"tracking_id"`
	HTML       string `json:"html"`
}

func (s *Server) renderProject(p *projects.Project) projectResponse {
	snippet := s.deps.Projects.Snippet(p)
	return projectResponse{
		ID:             p.ID,
		OrganizationID: p.OrganizationID,
		Name:           p.Name,
		Slug:           p.Slug,
		TrackingID:     p.TrackingID,
		Timezone:       p.Timezone,
		TrackingMode:   p.TrackingMode,
		BotFiltering:   p.BotFiltering,
		EnforceDomains: p.EnforceDomains,
		RetentionDays:  p.RetentionDays,
		FirstEventAt:   p.FirstEventAt,
		LastEventAt:    p.LastEventAt,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
		Snippet: snippetResponse{
			ScriptURL:  snippet.ScriptURL,
			CollectURL: snippet.CollectURL,
			TrackingID: snippet.TrackingID,
			HTML:       snippet.HTML,
		},
	}
}

type createProjectRequest struct {
	OrganizationID string `json:"organization_id"`
	Name           string `json:"name"`
	Slug           string `json:"slug"`
	Timezone       string `json:"timezone"`
	TrackingMode   string `json:"tracking_mode"`
	RetentionDays  *int   `json:"retention_days"`
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req createProjectRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}
	orgID, err := uuid.Parse(req.OrganizationID)
	if err != nil {
		respondError(w, r, apperrInvalidUUID("organization_id"))
		return
	}

	project, err := s.deps.Projects.Create(r.Context(), identity.UserID, projects.CreateInput{
		OrganizationID: orgID,
		Name:           req.Name,
		Slug:           req.Slug,
		Timezone:       req.Timezone,
		TrackingMode:   req.TrackingMode,
		RetentionDays:  req.RetentionDays,
	})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusCreated, s.renderProject(project))
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}

	var orgID *uuid.UUID
	if raw := r.URL.Query().Get("organization_id"); raw != "" {
		parsed, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			respondError(w, r, apperrInvalidUUID("organization_id"))
			return
		}
		orgID = &parsed
	}

	list, err := s.deps.Projects.List(r.Context(), identity.UserID, orgID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := make([]projectResponse, 0, len(list))
	for _, p := range list {
		out = append(out, s.renderProject(p))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	access, err := s.deps.Projects.Get(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusOK, s.renderProject(access.Project), map[string]any{"role": access.Role})
}

type updateProjectRequest struct {
	Name           *string `json:"name"`
	Timezone       *string `json:"timezone"`
	TrackingMode   *string `json:"tracking_mode"`
	BotFiltering   *bool   `json:"bot_filtering"`
	EnforceDomains *bool   `json:"enforce_domains"`
	RetentionDays  *int    `json:"retention_days"`

	ClearRetention bool `json:"clear_retention"`
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req updateProjectRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	input := projects.UpdateInput{
		Name:           req.Name,
		Timezone:       req.Timezone,
		TrackingMode:   req.TrackingMode,
		BotFiltering:   req.BotFiltering,
		EnforceDomains: req.EnforceDomains,
	}
	switch {
	case req.ClearRetention:
		var none *int
		input.RetentionDays = &none
	case req.RetentionDays != nil:
		input.RetentionDays = &req.RetentionDays
	}

	before, err := s.deps.Projects.Get(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	project, err := s.deps.Projects.Update(r.Context(), identity.UserID, projectID, input)
	if err != nil {
		respondError(w, r, err)
		return
	}

	s.deps.Tracking.Invalidate(before.Project.TrackingID)

	respond(w, http.StatusOK, s.renderProject(project))
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	access, err := s.deps.Projects.Get(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	if err := s.deps.Projects.Delete(r.Context(), identity.UserID, projectID); err != nil {
		respondError(w, r, err)
		return
	}
	s.deps.Tracking.Invalidate(access.Project.TrackingID)
	w.WriteHeader(http.StatusNoContent)
}

type domainResponse struct {
	ID                uuid.UUID  `json:"id"`
	Domain            string     `json:"domain"`
	Verified          bool       `json:"verified"`
	VerificationToken string     `json:"verification_token"`
	VerifiedAt        *time.Time `json:"verified_at"`
	CreatedAt         time.Time  `json:"created_at"`
}

func renderDomain(d projects.Domain) domainResponse {
	return domainResponse{
		ID:                d.ID,
		Domain:            d.Domain,
		Verified:          d.Verified,
		VerificationToken: d.VerificationToken,
		VerifiedAt:        d.VerifiedAt,
		CreatedAt:         d.CreatedAt,
	}
}

type addDomainRequest struct {
	Domain string `json:"domain"`
}

func (s *Server) handleAddDomain(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req addDomainRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	domain, err := s.deps.Projects.AddDomain(r.Context(), identity.UserID, projectID, req.Domain)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusCreated, renderDomain(*domain), map[string]any{
		"verification": "The domain is verified automatically once AnalyticsPort receives a tracked event from it.",
	})
}

func (s *Server) handleListDomains(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	domains, err := s.deps.Projects.ListDomains(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := make([]domainResponse, 0, len(domains))
	for _, d := range domains {
		out = append(out, renderDomain(d))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) handleDeleteDomain(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}
	domainID, err := pathUUID(r, "domain_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	if err := s.deps.Projects.DeleteDomain(r.Context(), identity.UserID, projectID, domainID); err != nil {
		respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTrackingStatus(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	access, err := s.deps.Projects.Get(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	status := s.deps.Projects.TrackingStatusFor(access.Project, time.Now().UTC())
	snippet := s.deps.Projects.Snippet(access.Project)
	respond(w, http.StatusOK, map[string]any{
		"status":         status.Status,
		"first_event_at": status.FirstEventAt,
		"last_event_at":  status.LastEventAt,
		"snippet": snippetResponse{
			ScriptURL:  snippet.ScriptURL,
			CollectURL: snippet.CollectURL,
			TrackingID: snippet.TrackingID,
			HTML:       snippet.HTML,
		},
	})
}

func (s *Server) projectScope(r *http.Request) (identity *identityRef, projectID uuid.UUID, err error) {
	resolved, err := identityFrom(r.Context())
	if err != nil {
		return nil, uuid.Nil, err
	}
	projectID, err = pathUUID(r, "project_id")
	if err != nil {
		return nil, uuid.Nil, err
	}
	return &identityRef{UserID: resolved.UserID}, projectID, nil
}

type identityRef struct {
	UserID uuid.UUID
}
