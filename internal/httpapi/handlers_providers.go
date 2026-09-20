package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/providers"
)

type providerResponse struct {
	providers.Capabilities

	SupportedMetrics []string `json:"supported_metrics"`
}

func renderProvider(p providers.Provider) providerResponse {
	capabilities := p.Capabilities()
	metrics := make([]string, 0, len(capabilities.Metrics))
	for _, metric := range capabilities.SupportedMetrics() {
		metrics = append(metrics, string(metric))
	}
	return providerResponse{Capabilities: capabilities, SupportedMetrics: metrics}
}

func (s *Server) handleListProviders(w http.ResponseWriter, r *http.Request) {
	registry := s.deps.Providers.Registry()
	out := make([]providerResponse, 0)
	for _, provider := range registry.All() {
		out = append(out, renderProvider(provider))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) handleProviderCapabilities(w http.ResponseWriter, r *http.Request) {
	registry := s.deps.Providers.Registry()
	out := make([]providerResponse, 0)
	for _, provider := range registry.All() {
		out = append(out, renderProvider(provider))
	}
	respond(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *Server) handleGetProvider(w http.ResponseWriter, r *http.Request) {
	provider, err := s.deps.Providers.Registry().Get(providers.Name(chi.URLParam(r, "provider")))
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusOK, renderProvider(provider))
}

type connectionResponse struct {
	ID                uuid.UUID                  `json:"id"`
	Provider          providers.Name             `json:"provider"`
	AccountIdentifier string                     `json:"account_identifier"`
	Status            providers.ConnectionStatus `json:"status"`
	LastError         string                     `json:"last_error,omitempty"`
	LastVerifiedAt    *time.Time                 `json:"last_verified_at"`
	TokenExpiresAt    *time.Time                 `json:"token_expires_at"`
	CreatedAt         time.Time                  `json:"created_at"`
	UpdatedAt         time.Time                  `json:"updated_at"`
}

func renderConnection(c *providers.StoredConnection) connectionResponse {
	return connectionResponse{
		ID:                c.ID,
		Provider:          c.Provider,
		AccountIdentifier: c.AccountIdentifier,
		Status:            c.Status,
		LastError:         c.LastError,
		LastVerifiedAt:    c.LastVerifiedAt,
		TokenExpiresAt:    c.TokenExpiresAt,
		CreatedAt:         c.CreatedAt,
		UpdatedAt:         c.UpdatedAt,
	}
}

type connectRequest struct {
	Token       string            `json:"token"`
	Code        string            `json:"code"`
	State       string            `json:"state"`
	RedirectURI string            `json:"redirect_uri"`
	Metadata    map[string]string `json:"metadata"`
}

func (s *Server) handleConnectProvider(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	var req connectRequest
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, r, err)
		return
	}

	connection, err := s.deps.Providers.Connect(r.Context(), identity.UserID, projectID,
		providers.Name(chi.URLParam(r, "provider")), providers.ConnectInput{
			Token:       req.Token,
			OAuthCode:   req.Code,
			OAuthState:  req.State,
			RedirectURI: req.RedirectURI,
			Metadata:    req.Metadata,
		})
	if err != nil {
		respondError(w, r, err)
		return
	}
	respond(w, http.StatusCreated, renderConnection(connection))
}

func (s *Server) handleDisconnectProvider(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	if err := s.deps.Providers.Disconnect(r.Context(), identity.UserID, projectID,
		providers.Name(chi.URLParam(r, "provider"))); err != nil {
		respondError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListConnections(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	connections, err := s.deps.Providers.ListConnections(r.Context(), identity.UserID, projectID)
	if err != nil {
		respondError(w, r, err)
		return
	}

	out := make([]connectionResponse, 0, len(connections))
	for _, c := range connections {
		out = append(out, renderConnection(c))
	}
	respond(w, http.StatusOK, out)
}

func (s *Server) handleListRemoteProjects(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	remote, err := s.deps.Providers.ListRemoteProjects(r.Context(), identity.UserID, projectID,
		providers.Name(chi.URLParam(r, "provider")))
	if err != nil {
		respondError(w, r, err)
		return
	}
	if remote == nil {
		remote = []providers.RemoteProject{}
	}
	respond(w, http.StatusOK, remote)
}

func (s *Server) handleStartOAuth(w http.ResponseWriter, r *http.Request) {
	identity, projectID, err := s.projectScope(r)
	if err != nil {
		respondError(w, r, err)
		return
	}

	url, err := s.deps.Providers.AuthorizeURL(r.Context(), identity.UserID, projectID,
		providers.Name(chi.URLParam(r, "provider")))
	if err != nil {
		respondError(w, r, err)
		return
	}
	respondWithMeta(w, http.StatusOK, map[string]any{"authorize_url": url}, map[string]any{
		"next": "Send the user to authorize_url, then POST the returned code and state to the connect endpoint.",
	})
}
