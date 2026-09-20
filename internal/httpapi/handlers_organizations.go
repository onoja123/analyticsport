package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/organizations"
)

type organizationResponse struct {
	ID        uuid.UUID          `json:"id"`
	Name      string             `json:"name"`
	Slug      string             `json:"slug"`
	Role      organizations.Role `json:"role,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
}

func renderOrganization(org *organizations.Organization, role organizations.Role) organizationResponse {
	return organizationResponse{ID: org.ID, Name: org.Name, Slug: org.Slug, Role: role, CreatedAt: org.CreatedAt}
}

type createOrganizationRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

func (s *Server) handleCreateOrganization(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req createOrganizationRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	org, err := s.deps.Organizations.Create(r.Context(), identity.UserID,
		organizations.CreateInput{Name: req.Name, Slug: req.Slug})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusCreated, renderOrganization(org, organizations.RoleOwner))
}

func (s *Server) handleListOrganizations(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}

	memberships, err := s.deps.Organizations.ListForUser(r.Context(), identity.UserID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := make([]organizationResponse, 0, len(memberships))
	for _, m := range memberships {
		org := m.Organization
		out = append(out, renderOrganization(&org, m.Role))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) handleGetOrganization(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}
	orgID, err := pathUUID(r, "organization_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	org, role, err := s.deps.Organizations.Get(r.Context(), identity.UserID, orgID)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, renderOrganization(org, role))
}

type memberResponse struct {
	UserID    uuid.UUID          `json:"user_id"`
	Email     string             `json:"email"`
	Name      string             `json:"name"`
	Role      organizations.Role `json:"role"`
	CreatedAt time.Time          `json:"created_at"`
}

func renderMember(m organizations.Member) memberResponse {
	return memberResponse{UserID: m.UserID, Email: m.Email, Name: m.Name, Role: m.Role, CreatedAt: m.CreatedAt}
}

func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}
	orgID, err := pathUUID(r, "organization_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	members, err := s.deps.Organizations.ListMembers(r.Context(), identity.UserID, orgID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := make([]memberResponse, 0, len(members))
	for _, m := range members {
		out = append(out, renderMember(m))
	}
	respond(w, http.StatusOK, out)
}

type addMemberRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func (s *Server) handleAddMember(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}
	orgID, err := pathUUID(r, "organization_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req addMemberRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}
	role, err := organizations.ParseRole(req.Role)
	if err != nil {
		respondError(w, r, err)
		return
	}

	member, err := s.deps.Organizations.AddMember(r.Context(), identity.UserID, orgID,
		organizations.AddMemberInput{Email: req.Email, Role: role})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusCreated, renderMember(*member))
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}
	orgID, err := pathUUID(r, "organization_id")
	if err != nil {
		respondError(w, r, err)
		return
	}
	targetID, err := pathUUID(r, "user_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	if err := s.deps.Organizations.RemoveMember(r.Context(), identity.UserID, orgID, targetID); err != nil {
		respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) organizationScope(r *http.Request, permission organizations.Permission) (*auth.Identity, uuid.UUID, error) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		return nil, uuid.Nil, err
	}
	orgID, err := pathUUID(r, "organization_id")
	if err != nil {
		return nil, uuid.Nil, err
	}
	if _, err := s.deps.Organizations.RequirePermission(r.Context(), identity.UserID, orgID, permission); err != nil {
		return nil, uuid.Nil, err
	}
	return identity, orgID, nil
}

type auditLogResponse struct {
	ID           uuid.UUID      `json:"id"`
	Action       audit.Action   `json:"action"`
	UserID       *uuid.UUID     `json:"user_id"`
	ResourceType string         `json:"resource_type"`
	ResourceID   *uuid.UUID     `json:"resource_id"`
	RequestID    string         `json:"request_id"`
	Metadata     map[string]any `json:"metadata"`
	CreatedAt    time.Time      `json:"created_at"`
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	_, orgID, err := s.organizationScope(r, organizations.PermViewAudit)
	if err != nil {
		respondError(w, r, err)
		return
	}
	params, err := paginationParams(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	filter := audit.ListFilter{OrganizationID: orgID, Action: r.URL.Query().Get("action")}
	if raw := r.URL.Query().Get("resource_id"); raw != "" {
		parsed, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			respondError(w, r, apperrInvalidUUID("resource_id"))
			return
		}
		filter.ResourceID = &parsed
	}

	page, err := s.deps.Audit.List(r.Context(), filter, params)
	if err != nil {
		respondError(w, r, err)
		return
	}

	respondPage(w, page, func(e audit.Entry) auditLogResponse {
		return auditLogResponse{
			ID:           e.ID,
			Action:       e.Action,
			UserID:       e.UserID,
			ResourceType: e.ResourceType,
			ResourceID:   e.ResourceID,
			RequestID:    e.RequestID,
			Metadata:     e.Metadata,
			CreatedAt:    e.CreatedAt,
		}
	})
}

func (s *Server) handleOrganizationUsage(w http.ResponseWriter, r *http.Request) {
	_, orgID, err := s.organizationScope(r, organizations.PermViewAudit)
	if err != nil {
		respondError(w, r, err)
		return
	}

	dateRange, err := analytics.NewDateRange(
		r.URL.Query().Get("from"), r.URL.Query().Get("to"), time.UTC, time.Now().UTC())
	if err != nil {
		respondError(w, r, err)
		return
	}

	summary, err := s.deps.Usage.Summary(r.Context(), orgID, dateRange.From, dateRange.To)
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, summary)
}

func auditRevokedKey(orgID, userID, keyID uuid.UUID) audit.Record {
	return audit.Record{
		OrganizationID: &orgID,
		UserID:         &userID,
		Action:         audit.ActionAPIKeyRevoked,
		ResourceType:   "api_key",
		ResourceID:     &keyID,
	}
}
