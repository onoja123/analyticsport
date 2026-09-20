package migrationflow

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Service struct {
	store       *Store
	projects    *projects.Service
	registry    *providers.Registry
	connections *providers.ConnectionStore
	queries     *analytics.QueryService
	audit       *audit.Logger
}

func NewService(
	store *Store,
	projectSvc *projects.Service,
	registry *providers.Registry,
	connections *providers.ConnectionStore,
	queries *analytics.QueryService,
	auditLog *audit.Logger,
) *Service {
	return &Service{
		store:       store,
		projects:    projectSvc,
		registry:    registry,
		connections: connections,
		queries:     queries,
		audit:       auditLog,
	}
}

type CreateInput struct {
	SourceProvider      string
	DestinationProvider string
	MigrationAt         string
	Notes               string
}

func (s *Service) Create(ctx context.Context, userID, projectID uuid.UUID, in CreateInput) (*Migration, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageMigrations)
	if err != nil {
		return nil, err
	}

	source, err := s.requireProvider(in.SourceProvider, roleSource)
	if err != nil {
		return nil, err
	}
	destination, err := s.requireProvider(in.DestinationProvider, roleDestination)
	if err != nil {
		return nil, err
	}

	migrationAt, err := parseMigrationAt(in.MigrationAt)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	migration := &Migration{
		ID:                  uuid.New(),
		ProjectID:           projectID,
		SourceProvider:      source,
		DestinationProvider: destination,
		MigrationAt:         migrationAt,
		Status:              StatusPlanning,
		Notes:               strings.TrimSpace(in.Notes),
		CreatedBy:           &userID,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	if conn, err := s.connections.ByProjectAndProvider(ctx, projectID, source); err == nil {
		migration.SourceConnectionID = &conn.ID
	} else if !apperr.Is(err, apperr.CodeProviderNotConnected) {
		return nil, err
	}

	if err := s.store.Create(ctx, migration); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionMigrationCreated,
		ResourceType:   "migration",
		ResourceID:     &migration.ID,
		Metadata:       map[string]any{"source": string(source), "destination": string(destination)},
	})
	return migration, nil
}

type providerRole int

const (
	roleSource providerRole = iota
	roleDestination
)

func (s *Service) requireProvider(name string, role providerRole) (providers.Name, error) {
	providerName := providers.Name(strings.TrimSpace(name))
	provider, err := s.registry.Get(providerName)
	if err != nil {
		return "", err
	}
	capabilities := provider.Capabilities()

	if role == roleSource {
		if !capabilities.Source && !capabilities.HistoricalImport {
			return "", apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
				"History cannot be read from %s. Choose a different source, or upload a CSV export instead.", providerName)).
				WithDetail("limitations", capabilities.Limitations)
		}
		return providerName, nil
	}

	if !capabilities.Destination {
		return "", apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
			"%s cannot be used as a migration destination.", providerName))
	}
	return providerName, nil
}

func parseMigrationAt(raw string) (*time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, apperr.Validation("The migration timestamp must be an RFC 3339 instant, for example 2026-08-21T00:00:00Z.")
	}
	utc := parsed.UTC()
	return &utc, nil
}

func (s *Service) List(ctx context.Context, userID, projectID uuid.UUID, p pagination.Params) (pagination.Page[*Migration], error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return pagination.Page[*Migration]{}, err
	}
	return s.store.List(ctx, projectID, p)
}

func (s *Service) Get(ctx context.Context, userID, projectID, migrationID uuid.UUID) (*Migration, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return nil, err
	}
	return s.store.ByProjectAndID(ctx, projectID, migrationID)
}

func (s *Service) Current(ctx context.Context, userID, projectID uuid.UUID) (*Migration, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return nil, err
	}
	if active, err := s.store.Active(ctx, projectID); err != nil {
		return nil, err
	} else if active != nil {
		return active, nil
	}
	return s.store.Latest(ctx, projectID)
}

type UpdateInput struct {
	Status              *string
	MigrationAt         *string
	DestinationProvider *string
	ImportID            *string
	Notes               *string
}

func (s *Service) Update(ctx context.Context, userID, projectID, migrationID uuid.UUID, in UpdateInput) (*Migration, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageMigrations)
	if err != nil {
		return nil, err
	}

	current, err := s.store.ByProjectAndID(ctx, projectID, migrationID)
	if err != nil {
		return nil, err
	}

	update := Update{Notes: in.Notes}

	migrationAt := current.MigrationAt
	if in.MigrationAt != nil {
		parsed, err := parseMigrationAt(*in.MigrationAt)
		if err != nil {
			return nil, err
		}
		update.MigrationAt = &parsed
		migrationAt = parsed
	}

	if in.Status != nil {
		next, err := ParseStatus(*in.Status)
		if err != nil {
			return nil, err
		}
		if !current.Status.canTransitionTo(next) {
			return nil, apperr.Conflict(apperr.CodeConflict, fmt.Sprintf(
				"A migration cannot move from %s to %s.", current.Status, next))
		}
		if next == StatusCompleted {
			if err := s.requireCompletable(ctx, current.ProjectID, migrationAt); err != nil {
				return nil, err
			}
		}
		update.Status = &next
	}

	if in.DestinationProvider != nil {
		destination, err := s.requireProvider(*in.DestinationProvider, roleDestination)
		if err != nil {
			return nil, err
		}
		value := string(destination)
		update.DestinationProvider = &value

		if conn, err := s.connections.ByProjectAndProvider(ctx, projectID, destination); err == nil {
			connID := &conn.ID
			update.DestinationConnectionID = &connID
		} else if !apperr.Is(err, apperr.CodeProviderNotConnected) {
			return nil, err
		}
	}

	if in.ImportID != nil {
		if *in.ImportID == "" {
			var none *uuid.UUID
			update.ImportID = &none
		} else {
			parsed, err := uuid.Parse(*in.ImportID)
			if err != nil {
				return nil, apperr.Validation("import_id must be a UUID.")
			}
			ref := &parsed
			update.ImportID = &ref
		}
	}

	updated, err := s.store.Update(ctx, projectID, migrationID, update)
	if err != nil {
		return nil, err
	}

	action := audit.ActionMigrationUpdated
	if updated.Status == StatusCompleted {
		action = audit.ActionMigrationCompleted
	}
	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         action,
		ResourceType:   "migration",
		ResourceID:     &migrationID,
		Metadata:       map[string]any{"status": string(updated.Status)},
	})
	return updated, nil
}

func (s *Service) requireCompletable(ctx context.Context, projectID uuid.UUID, migrationAt *time.Time) error {
	project, err := s.projects.Store().ByID(ctx, projectID)
	if err != nil {
		return err
	}
	if project.FirstEventAt == nil {
		return apperr.New(apperr.CodeTrackingNotVerified, 409,
			"No tracked event has been received yet. Install the tracking snippet and load the site before completing the migration.")
	}
	if migrationAt == nil {
		return apperr.Validation("Set the migration timestamp before completing the migration, so the boundary between imported and tracked data is explicit.")
	}
	return nil
}

func (s *Service) VerifyTracking(ctx context.Context, userID, projectID, migrationID uuid.UUID) (*Migration, projects.TrackingStatus, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageMigrations)
	if err != nil {
		return nil, projects.TrackingStatus{}, err
	}

	migration, err := s.store.ByProjectAndID(ctx, projectID, migrationID)
	if err != nil {
		return nil, projects.TrackingStatus{}, err
	}

	status := s.projects.TrackingStatusFor(access.Project, time.Now().UTC())
	if status.Status == projects.TrackingStatusWaiting {
		return migration, status, nil
	}

	update := Update{}
	if migration.TrackingVerifiedAt == nil {
		verifiedAt := time.Now().UTC()
		ref := &verifiedAt
		update.TrackingVerifiedAt = &ref
	}
	if migration.Status == StatusPlanning || migration.Status == StatusImporting {
		next := StatusTracking
		update.Status = &next
	}
	if update.TrackingVerifiedAt == nil && update.Status == nil {
		return migration, status, nil
	}

	updated, err := s.store.Update(ctx, projectID, migrationID, update)
	if err != nil {
		return nil, projects.TrackingStatus{}, err
	}
	return updated, status, nil
}
