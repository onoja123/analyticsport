package imports

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/usage"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Enqueuer interface {
	EnqueueImport(ctx context.Context, importID uuid.UUID) error
	EnqueueReconcile(ctx context.Context, importID uuid.UUID) error
}

type Service struct {
	store       *Store
	payloads    *PayloadStore
	projects    *projects.Service
	connections *providers.ConnectionStore
	registry    *providers.Registry
	queue       Enqueuer
	audit       *audit.Logger
	usage       *usage.Recorder
}

func NewService(
	store *Store,
	payloads *PayloadStore,
	projectSvc *projects.Service,
	connections *providers.ConnectionStore,
	registry *providers.Registry,
	queue Enqueuer,
	auditLog *audit.Logger,
	usageRecorder *usage.Recorder,
) *Service {
	return &Service{
		store:       store,
		payloads:    payloads,
		projects:    projectSvc,
		connections: connections,
		registry:    registry,
		queue:       queue,
		audit:       auditLog,
		usage:       usageRecorder,
	}
}

type CreateInput struct {
	Provider        string
	SourceProjectID string
	DateFrom        string
	DateTo          string
	Dimensions      []string
}

func (s *Service) Create(ctx context.Context, userID, projectID uuid.UUID, in CreateInput) (*Import, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageImports)
	if err != nil {
		return nil, err
	}

	providerName := providers.Name(in.Provider)
	provider, err := s.registry.Get(providerName)
	if err != nil {
		return nil, err
	}
	capabilities := provider.Capabilities()
	if !capabilities.HistoricalImport {
		return nil, apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
			"%s does not support historical analytics import.", providerName)).
			WithDetail("limitations", capabilities.Limitations)
	}
	if in.SourceProjectID == "" {
		return nil, apperr.Validation("A source project must be selected.")
	}

	dimensions, err := resolveDimensions(in.Dimensions, capabilities)
	if err != nil {
		return nil, err
	}

	from, err := analytics.ParseDate(in.DateFrom)
	if err != nil {
		return nil, err
	}
	to, err := analytics.ParseDate(in.DateTo)
	if err != nil {
		return nil, err
	}
	dateRange, err := ValidateRange(from, to, time.Now().UTC())
	if err != nil {
		return nil, err
	}

	connection, err := s.connections.ByProjectAndProvider(ctx, projectID, providerName)
	if err != nil {
		return nil, err
	}
	if connection.Status != providers.StatusConnected {
		return nil, apperr.New(apperr.CodeCredentialsExpired, 409, fmt.Sprintf(
			"The %s connection is %s. Reconnect it before importing.", providerName, connection.Status))
	}

	active, err := s.store.HasActive(ctx, projectID, providerName)
	if err != nil {
		return nil, err
	}
	if active {
		return nil, apperr.New(apperr.CodeImportInProgress, 409, fmt.Sprintf(
			"An import from %s is already running for this project.", providerName))
	}

	imp := &Import{
		ID:                   uuid.New(),
		ProjectID:            projectID,
		ProviderConnectionID: &connection.ID,
		Provider:             providerName,
		SourceProjectID:      in.SourceProjectID,
		Kind:                 KindProvider,
		Status:               StatusPending,
		DateFrom:             &dateRange.From,
		DateTo:               &dateRange.To,
		Dimensions:           dimensions,
		Stage:                StageQueued,
		CreatedBy:            &userID,
		CreatedAt:            time.Now().UTC(),
	}
	if err := s.store.Create(ctx, imp); err != nil {
		return nil, err
	}
	return s.queueAndAudit(ctx, access, userID, imp)
}

func resolveDimensions(requested []string, capabilities providers.Capabilities) ([]analytics.Dimension, error) {
	if len(requested) == 0 {
		return append([]analytics.Dimension{analytics.DimensionTotal}, capabilities.Dimensions...), nil
	}

	dimensions, err := analytics.ParseDimensions(requested)
	if err != nil {
		return nil, err
	}
	for _, dim := range dimensions {
		if !capabilities.SupportsDimension(dim) {
			return nil, apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
				"%s cannot break analytics down by %s.", capabilities.Name, dim))
		}
	}
	if !containsTotal(dimensions) {
		dimensions = append([]analytics.Dimension{analytics.DimensionTotal}, dimensions...)
	}
	return dimensions, nil
}

func containsTotal(dimensions []analytics.Dimension) bool {
	for _, d := range dimensions {
		if d == analytics.DimensionTotal {
			return true
		}
	}
	return false
}

type CSVInput struct {
	Filename    string
	ContentType string
	Body        io.Reader
}

type CSVResult struct {
	Import *Import
	Report *CSVReport
}

func (s *Service) CreateFromCSV(ctx context.Context, userID, projectID uuid.UUID, in CSVInput) (*CSVResult, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageImports)
	if err != nil {
		return nil, err
	}

	content, err := io.ReadAll(io.LimitReader(in.Body, MaxCSVBytes+1))
	if err != nil {
		return nil, apperr.New(apperr.CodeInvalidCSV, 422, "The uploaded file could not be read.").WithCause(err)
	}
	if len(content) == 0 {
		return nil, apperr.New(apperr.CodeInvalidCSV, 422, "The uploaded file is empty.")
	}
	if len(content) > MaxCSVBytes {
		return nil, apperr.New(apperr.CodePayloadTooLarge, 413, fmt.Sprintf(
			"The uploaded file exceeds the %d MB limit.", MaxCSVBytes>>20))
	}

	rows, report, err := ParseCSV(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}

	active, err := s.store.HasActive(ctx, projectID, providers.NameManual)
	if err != nil {
		return nil, err
	}
	if active {
		return nil, apperr.New(apperr.CodeImportInProgress, 409,
			"A CSV import is already running for this project.")
	}

	from, to := rows[0].Date, rows[len(rows)-1].Date
	imp := &Import{
		ID:                uuid.New(),
		ProjectID:         projectID,
		Provider:          providers.NameManual,
		SourceProjectName: in.Filename,
		Kind:              KindCSV,
		Status:            StatusPending,
		DateFrom:          &from,
		DateTo:            &to,
		Dimensions:        []analytics.Dimension{report.Dimension},
		Stage:             StageQueued,
		Warnings:          report.Warnings,
		CreatedBy:         &userID,
		CreatedAt:         time.Now().UTC(),
	}
	if err := s.store.Create(ctx, imp); err != nil {
		return nil, err
	}

	if err := s.payloads.Put(ctx, Payload{
		ImportID:    imp.ID,
		ContentType: contentTypeOrDefault(in.ContentType),
		Filename:    in.Filename,
		Content:     content,
	}); err != nil {
		return nil, err
	}

	queued, err := s.queueAndAudit(ctx, access, userID, imp)
	if err != nil {
		return nil, err
	}
	return &CSVResult{Import: queued, Report: report}, nil
}

func contentTypeOrDefault(contentType string) string {
	if contentType == "" {
		return "text/csv"
	}
	return contentType
}

func (s *Service) queueAndAudit(ctx context.Context, access *projects.Access, userID uuid.UUID, imp *Import) (*Import, error) {
	if err := s.queue.EnqueueImport(ctx, imp.ID); err != nil {

		_ = s.store.Finish(ctx, imp.ID, StatusFailed, nil, string(apperr.CodeUnavailable),
			"The import could not be queued. Try again.")
		return nil, fmt.Errorf("enqueue import: %w", err)
	}

	if err := s.usage.Add(ctx, access.Project.OrganizationID, time.Now().UTC().Truncate(24*time.Hour),
		usage.Counters{ImportsStarted: 1}); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionImportStarted,
		ResourceType:   "import",
		ResourceID:     &imp.ID,
		Metadata:       map[string]any{"provider": string(imp.Provider), "kind": string(imp.Kind)},
	})
	return imp, nil
}

func (s *Service) List(ctx context.Context, userID, projectID uuid.UUID, p pagination.Params) (pagination.Page[*Import], error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return pagination.Page[*Import]{}, err
	}
	return s.store.List(ctx, projectID, p)
}

func (s *Service) Get(ctx context.Context, userID, projectID, importID uuid.UUID) (*Import, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return nil, err
	}
	return s.store.ByProjectAndID(ctx, projectID, importID)
}

func (s *Service) Cancel(ctx context.Context, userID, projectID, importID uuid.UUID) (*Import, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageImports)
	if err != nil {
		return nil, err
	}
	imp, err := s.store.RequestCancel(ctx, projectID, importID)
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionImportCancelled,
		ResourceType:   "import",
		ResourceID:     &importID,
	})
	return imp, nil
}

func (s *Service) Reconcile(ctx context.Context, userID, projectID, importID uuid.UUID) (*Import, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageImports); err != nil {
		return nil, err
	}

	imp, err := s.store.ByProjectAndID(ctx, projectID, importID)
	if err != nil {
		return nil, err
	}
	if !imp.Status.Terminal() {
		return nil, apperr.Conflict(apperr.CodeConflict,
			"Wait for the import to finish before reconciling it again.")
	}

	if err := s.queue.EnqueueReconcile(ctx, importID); err != nil {
		return nil, fmt.Errorf("enqueue reconciliation: %w", err)
	}
	return imp, nil
}

func (s *Service) Store() *Store { return s.store }
