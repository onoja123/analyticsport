package projects

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

type Authorizer interface {
	RequirePermission(ctx context.Context, userID, orgID uuid.UUID, p organizations.Permission) (organizations.Role, error)
}

type Service struct {
	store   *Store
	domains *DomainStore
	authz   Authorizer
	audit   *audit.Logger

	trackingBaseURL string
	cdnBaseURL      string
}

func NewService(store *Store, domains *DomainStore, authz Authorizer, auditLog *audit.Logger, trackingBaseURL, cdnBaseURL string) *Service {
	return &Service{
		store:           store,
		domains:         domains,
		authz:           authz,
		audit:           auditLog,
		trackingBaseURL: strings.TrimRight(trackingBaseURL, "/"),
		cdnBaseURL:      strings.TrimRight(cdnBaseURL, "/"),
	}
}

type Access struct {
	Project *Project
	Role    organizations.Role
}

func (s *Service) Authorize(ctx context.Context, userID, projectID uuid.UUID, p organizations.Permission) (*Access, error) {
	project, err := s.store.ByID(ctx, projectID)
	if err != nil {
		return nil, err
	}
	role, err := s.authz.RequirePermission(ctx, userID, project.OrganizationID, p)
	if err != nil {

		if apperr.Is(err, apperr.CodeNotFound) {
			return nil, apperr.NotFound("Project")
		}
		return nil, err
	}
	return &Access{Project: project, Role: role}, nil
}

type CreateInput struct {
	OrganizationID uuid.UUID
	Name           string
	Slug           string
	Timezone       string
	TrackingMode   string
	RetentionDays  *int
}

func (s *Service) Create(ctx context.Context, userID uuid.UUID, in CreateInput) (*Project, error) {
	if _, err := s.authz.RequirePermission(ctx, userID, in.OrganizationID, organizations.PermManageProjects); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(in.Name)
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug == "" {
		slug = organizations.Slugify(name)
	}
	if err := ValidateSlug(slug); err != nil {
		return nil, err
	}

	timezone := strings.TrimSpace(in.Timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	if err := ValidateTimezone(timezone); err != nil {
		return nil, err
	}

	mode := TrackingModeAnonymous
	if in.TrackingMode != "" {
		parsed, err := ParseTrackingMode(in.TrackingMode)
		if err != nil {
			return nil, err
		}
		mode = parsed
	}
	if err := ValidateRetentionDays(in.RetentionDays); err != nil {
		return nil, err
	}

	trackingID, err := newTrackingID()
	if err != nil {
		return nil, err
	}
	salt, err := crypto.RandomToken(saltEntropy)
	if err != nil {
		return nil, fmt.Errorf("generate tracking salt: %w", err)
	}

	now := time.Now().UTC()
	project := &Project{
		ID:             uuid.New(),
		OrganizationID: in.OrganizationID,
		Name:           name,
		Slug:           slug,
		TrackingID:     trackingID,
		Timezone:       timezone,
		TrackingMode:   mode,
		BotFiltering:   true,
		EnforceDomains: false,
		RetentionDays:  in.RetentionDays,
		CreatedAt:      now,
		UpdatedAt:      now,
		trackingSalt:   salt,
	}
	if err := s.store.Create(ctx, project); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &in.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionProjectCreated,
		ResourceType:   "project",
		ResourceID:     &project.ID,
		Metadata:       map[string]any{"slug": project.Slug, "timezone": project.Timezone},
	})
	return project, nil
}

func newTrackingID() (string, error) {
	token, err := crypto.RandomToken(trackingIDEntropy)
	if err != nil {
		return "", fmt.Errorf("generate tracking id: %w", err)
	}
	return TrackingIDPrefix + token, nil
}

func (s *Service) List(ctx context.Context, userID uuid.UUID, orgID *uuid.UUID) ([]*Project, error) {
	if orgID != nil {
		if _, err := s.authz.RequirePermission(ctx, userID, *orgID, organizations.PermViewAnalytics); err != nil {
			return nil, err
		}
	}
	return s.store.ListForUser(ctx, userID, orgID)
}

func (s *Service) Get(ctx context.Context, userID, projectID uuid.UUID) (*Access, error) {
	return s.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics)
}

type UpdateInput struct {
	Name           *string
	Timezone       *string
	TrackingMode   *string
	BotFiltering   *bool
	EnforceDomains *bool
	RetentionDays  **int
}

func (s *Service) Update(ctx context.Context, userID, projectID uuid.UUID, in UpdateInput) (*Project, error) {
	access, err := s.Authorize(ctx, userID, projectID, organizations.PermManageProjects)
	if err != nil {
		return nil, err
	}

	update := Update{
		Name:           in.Name,
		Timezone:       in.Timezone,
		BotFiltering:   in.BotFiltering,
		EnforceDomains: in.EnforceDomains,
		RetentionDays:  in.RetentionDays,
	}
	if in.Name != nil {
		if err := ValidateName(*in.Name); err != nil {
			return nil, err
		}
	}
	if in.Timezone != nil {
		if err := ValidateTimezone(*in.Timezone); err != nil {
			return nil, err
		}
	}
	if in.TrackingMode != nil {
		mode, err := ParseTrackingMode(*in.TrackingMode)
		if err != nil {
			return nil, err
		}
		update.TrackingMode = &mode
	}
	if in.RetentionDays != nil {
		if err := ValidateRetentionDays(*in.RetentionDays); err != nil {
			return nil, err
		}
	}

	updated, err := s.store.Update(ctx, projectID, update)
	if err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionProjectUpdated,
		ResourceType:   "project",
		ResourceID:     &projectID,
	})
	return updated, nil
}

func (s *Service) Delete(ctx context.Context, userID, projectID uuid.UUID) error {
	access, err := s.Authorize(ctx, userID, projectID, organizations.PermDeleteProject)
	if err != nil {
		return err
	}
	if err := s.store.Delete(ctx, projectID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionProjectDeleted,
		ResourceType:   "project",
		ResourceID:     &projectID,
		Metadata:       map[string]any{"slug": access.Project.Slug},
	})
	return nil
}

func (s *Service) AddDomain(ctx context.Context, userID, projectID uuid.UUID, rawDomain string) (*Domain, error) {
	access, err := s.Authorize(ctx, userID, projectID, organizations.PermManageProjects)
	if err != nil {
		return nil, err
	}
	name, err := NormalizeDomain(rawDomain)
	if err != nil {
		return nil, err
	}
	token, err := crypto.RandomToken(16)
	if err != nil {
		return nil, fmt.Errorf("generate verification token: %w", err)
	}

	domain := &Domain{
		ID:                uuid.New(),
		ProjectID:         projectID,
		Domain:            name,
		VerificationToken: token,
		CreatedAt:         time.Now().UTC(),
	}
	if err := s.domains.Create(ctx, domain); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionDomainAdded,
		ResourceType:   "project_domain",
		ResourceID:     &domain.ID,
		Metadata:       map[string]any{"domain": name},
	})
	return domain, nil
}

func (s *Service) ListDomains(ctx context.Context, userID, projectID uuid.UUID) ([]Domain, error) {
	if _, err := s.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return nil, err
	}
	return s.domains.List(ctx, projectID)
}

func (s *Service) DeleteDomain(ctx context.Context, userID, projectID, domainID uuid.UUID) error {
	access, err := s.Authorize(ctx, userID, projectID, organizations.PermManageProjects)
	if err != nil {
		return err
	}
	domain, err := s.domains.ByID(ctx, projectID, domainID)
	if err != nil {
		return err
	}
	if err := s.domains.Delete(ctx, projectID, domainID); err != nil {
		return err
	}
	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionDomainRemoved,
		ResourceType:   "project_domain",
		ResourceID:     &domainID,
		Metadata:       map[string]any{"domain": domain.Domain},
	})
	return nil
}

type Snippet struct {
	ScriptURL  string
	CollectURL string
	TrackingID string
	HTML       string
}

func (s *Service) Snippet(p *Project) Snippet {
	scriptURL := s.cdnBaseURL + "/analyticsport.js"
	return Snippet{
		ScriptURL:  scriptURL,
		CollectURL: s.trackingBaseURL + "/v1/collect",
		TrackingID: p.TrackingID,
		HTML: fmt.Sprintf(
			"<script defer src=%q data-project=%q data-api=%q></script>",
			scriptURL, p.TrackingID, s.trackingBaseURL+"/v1/collect"),
	}
}

type TrackingStatus struct {
	Status       string     `json:"status"`
	FirstEventAt *time.Time `json:"first_event_at"`
	LastEventAt  *time.Time `json:"last_event_at"`
}

const (
	TrackingStatusWaiting = "waiting"
	TrackingStatusActive  = "active"
	TrackingStatusStalled = "stalled"
)

const stallAfter = 48 * time.Hour

func (s *Service) TrackingStatusFor(p *Project, now time.Time) TrackingStatus {
	status := TrackingStatus{Status: TrackingStatusWaiting, FirstEventAt: p.FirstEventAt, LastEventAt: p.LastEventAt}
	switch {
	case p.FirstEventAt == nil:
		return status
	case p.LastEventAt != nil && now.Sub(*p.LastEventAt) > stallAfter:
		status.Status = TrackingStatusStalled
	default:
		status.Status = TrackingStatusActive
	}
	return status
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Domains() *DomainStore { return s.domains }
