package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/users"
)

type registerRequest struct {
	Email            string `json:"email"`
	Name             string `json:"name"`
	Password         string `json:"password"`
	OrganizationName string `json:"organization_name"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type sessionResponse struct {
	User         userResponse          `json:"user"`
	Organization *organizationResponse `json:"organization,omitempty"`
	Token        string                `json:"token"`
	ExpiresAt    time.Time             `json:"expires_at"`
}

func renderUser(u *users.User) userResponse {
	return userResponse{ID: u.ID, Email: u.Email, Name: u.Name, CreatedAt: u.CreatedAt}
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	session, err := s.deps.Auth.Register(r.Context(), auth.RegisterInput{
		Email:            req.Email,
		Name:             req.Name,
		Password:         req.Password,
		OrganizationName: req.OrganizationName,
	})
	if err != nil {
		respondError(w, r, err)
		return
	}

	s.setSessionCookie(w, session.Token)
	respond(w, http.StatusCreated, s.renderSession(session))
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	session, err := s.deps.Auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		respondError(w, r, err)
		return
	}

	s.setSessionCookie(w, session.Token)
	respond(w, http.StatusOK, s.renderSession(session))
}

func (s *Server) renderSession(session *auth.Session) sessionResponse {
	out := sessionResponse{
		User:      renderUser(session.User),
		Token:     session.Token.Token,
		ExpiresAt: session.Token.ExpiresAt,
	}
	if session.Organization != nil {
		org := renderOrganization(session.Organization, organizations.RoleOwner)
		out.Organization = &org
	}
	return out
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.sessionCookie("", -time.Hour))
	respond(w, http.StatusOK, map[string]any{"logged_out": true})
}

type meResponse struct {
	User          userResponse           `json:"user"`
	Organizations []organizationResponse `json:"organizations"`
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	identity, err := identityFrom(r.Context())
	if err != nil {
		respondError(w, r, err)
		return
	}

	user, memberships, err := s.deps.Auth.Me(r.Context(), identity.UserID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := meResponse{User: renderUser(user), Organizations: make([]organizationResponse, 0, len(memberships))}
	for _, m := range memberships {
		org := m.Organization
		out.Organizations = append(out.Organizations, renderOrganization(&org, m.Role))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token auth.IssuedToken) {
	http.SetCookie(w, s.sessionCookie(token.Token, time.Until(token.ExpiresAt)))
}

func (s *Server) sessionCookie(value string, maxAge time.Duration) *http.Cookie {
	cfg := s.deps.Config.Auth
	return &http.Cookie{
		Name:     cfg.CookieName,
		Value:    value,
		Path:     "/",
		Domain:   cfg.CookieDomain,
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		Secure:   cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

type createAPIKeyRequest struct {
	Name      string `json:"name"`
	ExpiresAt string `json:"expires_at"`
}

type apiKeyResponse struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	CreatedAt  time.Time  `json:"created_at"`

	Key string `json:"key,omitempty"`
}

func renderAPIKey(k *auth.APIKey) apiKeyResponse {
	return apiKeyResponse{
		ID:         k.ID,
		Name:       k.Name,
		Prefix:     k.Prefix,
		LastUsedAt: k.LastUsedAt,
		ExpiresAt:  k.ExpiresAt,
		RevokedAt:  k.RevokedAt,
		CreatedAt:  k.CreatedAt,
	}
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	identity, orgID, err := s.organizationScope(r, organizations.PermManageOrg)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req createAPIKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	var expiresAt *time.Time
	if req.ExpiresAt != "" {
		parsed, err := time.Parse(time.RFC3339, req.ExpiresAt)
		if err != nil {
			respondError(w, r, apperr.Validation("expires_at must be an RFC 3339 instant."))
			return
		}
		if !parsed.After(time.Now()) {
			respondError(w, r, apperr.Validation("expires_at must be in the future."))
			return
		}
		expiresAt = &parsed
	}

	key, plaintext, err := s.deps.APIKeys.Create(r.Context(), orgID, identity.UserID, req.Name, expiresAt)
	if err != nil {
		respondError(w, r, err)
		return
	}

	rendered := renderAPIKey(key)
	rendered.Key = plaintext
	respondWithMeta(w, http.StatusCreated, rendered, map[string]any{
		"notice": "This key is shown only once. Store it securely.",
	})
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	_, orgID, err := s.organizationScope(r, organizations.PermManageOrg)
	if err != nil {
		respondError(w, r, err)
		return
	}

	keys, err := s.deps.APIKeys.List(r.Context(), orgID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := make([]apiKeyResponse, 0, len(keys))
	for i := range keys {
		out = append(out, renderAPIKey(&keys[i]))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	identity, orgID, err := s.organizationScope(r, organizations.PermManageOrg)
	if err != nil {
		respondError(w, r, err)
		return
	}
	keyID, err := pathUUID(r, "key_id")
	if err != nil {
		respondError(w, r, err)
		return
	}

	if err := s.deps.APIKeys.Revoke(r.Context(), orgID, keyID); err != nil {
		respondError(w, r, err)
		return
	}
	s.deps.Audit.Record(r.Context(), auditRevokedKey(orgID, identity.UserID, keyID))
	w.WriteHeader(http.StatusNoContent)
}
