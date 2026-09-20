package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

type Service struct {
	registry    *Registry
	connections *ConnectionStore
	projects    *projects.Service
	audit       *audit.Logger
	oauth       *OAuthStates
	cfg         config.Providers
}

func NewService(
	registry *Registry,
	connections *ConnectionStore,
	projectSvc *projects.Service,
	auditLog *audit.Logger,
	oauth *OAuthStates,
	cfg config.Providers,
) *Service {
	return &Service{
		registry:    registry,
		connections: connections,
		projects:    projectSvc,
		audit:       auditLog,
		oauth:       oauth,
		cfg:         cfg,
	}
}

func (s *Service) Registry() *Registry { return s.registry }

type ConnectInput struct {
	Token       string
	OAuthCode   string
	OAuthState  string
	RedirectURI string
	Metadata    map[string]string
}

func (s *Service) Connect(ctx context.Context, userID, projectID uuid.UUID, name Name, in ConnectInput) (*StoredConnection, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageProviders)
	if err != nil {
		return nil, err
	}

	provider, err := s.registry.Get(name)
	if err != nil {
		return nil, err
	}
	capabilities := provider.Capabilities()
	if !capabilities.RequiresConnection && !supportsAuth(capabilities, AuthToken) && !supportsAuth(capabilities, AuthOAuth) {
		return nil, apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
			"%s does not use an account connection. Select it as a destination and install the tracking snippet.", name)).
			WithDetail("limitations", capabilities.Limitations)
	}

	config := ConnectConfig{
		Token:       strings.TrimSpace(in.Token),
		OAuthCode:   strings.TrimSpace(in.OAuthCode),
		RedirectURI: in.RedirectURI,
		Metadata:    in.Metadata,
	}
	if config.OAuthCode != "" {
		if err := s.oauth.Consume(ctx, in.OAuthState, projectID, name); err != nil {
			return nil, err
		}
		if config.RedirectURI == "" {
			config.RedirectURI = s.redirectURI(name)
		}
	}

	conn, err := provider.Connect(ctx, config)
	if err != nil {
		return nil, AsAppError(err)
	}

	stored, err := s.connections.Save(ctx, projectID, conn)
	if err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionProviderConnected,
		ResourceType:   "provider_connection",
		ResourceID:     &stored.ID,
		Metadata:       map[string]any{"provider": string(name), "account": conn.AccountIdentifier},
	})
	return stored, nil
}

func supportsAuth(capabilities Capabilities, method AuthMethod) bool {
	for _, candidate := range capabilities.AuthMethods {
		if candidate == method {
			return true
		}
	}
	return false
}

func (s *Service) Disconnect(ctx context.Context, userID, projectID uuid.UUID, name Name) error {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageProviders)
	if err != nil {
		return err
	}
	if err := s.connections.Delete(ctx, projectID, name); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionProviderDisconnect,
		ResourceType:   "provider_connection",
		Metadata:       map[string]any{"provider": string(name)},
	})
	return nil
}

func (s *Service) ListConnections(ctx context.Context, userID, projectID uuid.UUID) ([]*StoredConnection, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return nil, err
	}
	return s.connections.List(ctx, projectID)
}

func (s *Service) ListRemoteProjects(ctx context.Context, userID, projectID uuid.UUID, name Name) ([]RemoteProject, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageProviders); err != nil {
		return nil, err
	}

	provider, err := s.registry.Get(name)
	if err != nil {
		return nil, err
	}
	stored, err := s.connections.ByProjectAndProvider(ctx, projectID, name)
	if err != nil {
		return nil, err
	}
	conn, err := s.connections.Decrypt(stored)
	if err != nil {
		return nil, err
	}
	if conn.Expired(time.Now()) {
		_ = s.connections.MarkStatus(ctx, stored.ID, StatusExpired, "credentials expired")
		return nil, apperr.New(apperr.CodeCredentialsExpired, 409, fmt.Sprintf(
			"The %s credentials have expired. Reconnect the provider.", name))
	}

	remote, err := provider.ListProjects(ctx, conn)
	if err != nil {
		switch Kind(err) {
		case KindAuthentication:
			_ = s.connections.MarkStatus(ctx, stored.ID, StatusExpired, err.Error())
		case KindPermission:
			_ = s.connections.MarkStatus(ctx, stored.ID, StatusError, err.Error())
		}
		return nil, AsAppError(err)
	}

	if err := s.connections.MarkStatus(ctx, stored.ID, StatusConnected, ""); err != nil {
		return nil, err
	}
	return remote, nil
}

type OAuthStates struct {
	redis *redis.Client
	ttl   time.Duration
}

const oauthStateTTL = 10 * time.Minute

func NewOAuthStates(client *redis.Client) *OAuthStates {
	return &OAuthStates{redis: client, ttl: oauthStateTTL}
}

type oauthState struct {
	ProjectID uuid.UUID `json:"project_id"`
	Provider  Name      `json:"provider"`
	UserID    uuid.UUID `json:"user_id"`
}

func oauthStateKey(state string) string { return "ap:oauth:" + state }

func (o *OAuthStates) Issue(ctx context.Context, userID, projectID uuid.UUID, provider Name) (string, error) {
	state, err := crypto.RandomToken(32)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(oauthState{ProjectID: projectID, Provider: provider, UserID: userID})
	if err != nil {
		return "", fmt.Errorf("encode oauth state: %w", err)
	}
	if err := o.redis.Set(ctx, oauthStateKey(state), encoded, o.ttl).Err(); err != nil {
		return "", fmt.Errorf("store oauth state: %w", err)
	}
	return state, nil
}

var errInvalidState = apperr.Unauthorized("The OAuth state is missing, expired or has already been used.")

func (o *OAuthStates) Consume(ctx context.Context, state string, projectID uuid.UUID, provider Name) error {
	if state == "" {
		return errInvalidState
	}
	raw, err := o.redis.GetDel(ctx, oauthStateKey(state)).Bytes()
	if err != nil {
		return errInvalidState
	}
	var decoded oauthState
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return errInvalidState
	}
	if decoded.ProjectID != projectID || decoded.Provider != provider {
		return errInvalidState
	}
	return nil
}

func (s *Service) AuthorizeURL(ctx context.Context, userID, projectID uuid.UUID, name Name) (string, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageProviders); err != nil {
		return "", err
	}

	settings, ok := s.oauthSettings(name)
	if !ok || !settings.OAuthConfigured() {
		return "", apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
			"OAuth is not configured for %s on this deployment. Connect with an access token instead.", name))
	}

	state, err := s.oauth.Issue(ctx, userID, projectID, name)
	if err != nil {
		return "", err
	}

	switch name {
	case NameVercel:

		base := strings.TrimRight(settings.AuthorizeURL, "/")
		return fmt.Sprintf("%s/%s/new?state=%s", base, url.PathEscape(settings.ClientID), url.QueryEscape(state)), nil
	default:
		query := url.Values{
			"response_type": {"code"},
			"client_id":     {settings.ClientID},
			"redirect_uri":  {settings.RedirectURL},
			"state":         {state},
		}
		return settings.AuthorizeURL + "?" + query.Encode(), nil
	}
}

func (s *Service) oauthSettings(name Name) (config.OAuthProvider, bool) {
	switch name {
	case NameVercel:
		return s.cfg.Vercel, true
	case NameNetlify:
		return s.cfg.Netlify, true
	default:
		return config.OAuthProvider{}, false
	}
}

func (s *Service) redirectURI(name Name) string {
	settings, ok := s.oauthSettings(name)
	if !ok {
		return ""
	}
	return settings.RedirectURL
}
