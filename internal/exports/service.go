package exports

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/internal/usage"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Enqueuer interface {
	EnqueueExport(ctx context.Context, exportID uuid.UUID) error
}

type Service struct {
	store    *Store
	files    *FileStore
	projects *projects.Service
	queue    Enqueuer
	storage  *storage.Client
	audit    *audit.Logger
	usage    *usage.Recorder
}

func NewService(
	store *Store,
	files *FileStore,
	projectSvc *projects.Service,
	queue Enqueuer,
	objectStorage *storage.Client,
	auditLog *audit.Logger,
	usageRecorder *usage.Recorder,
) *Service {
	return &Service{
		store:    store,
		files:    files,
		projects: projectSvc,
		queue:    queue,
		storage:  objectStorage,
		audit:    auditLog,
		usage:    usageRecorder,
	}
}

type CreateInput struct {
	Format   string
	Dataset  string
	DateFrom string
	DateTo   string
	Metrics  []string
}

func (s *Service) Create(ctx context.Context, userID, projectID uuid.UUID, in CreateInput) (*Export, error) {
	access, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermManageExports)
	if err != nil {
		return nil, err
	}

	format, err := ParseFormat(in.Format)
	if err != nil {
		return nil, err
	}
	dataset, err := ParseDataset(in.Dataset)
	if err != nil {
		return nil, err
	}
	metrics, err := parseMetrics(in.Metrics)
	if err != nil {
		return nil, err
	}

	dateRange, err := analytics.NewDateRange(in.DateFrom, in.DateTo, access.Project.Location(), time.Now().UTC())
	if err != nil {
		return nil, err
	}

	export := &Export{
		ID:        uuid.New(),
		ProjectID: projectID,
		Format:    format,
		Dataset:   dataset,
		DateFrom:  dateRange.From,
		DateTo:    dateRange.To,
		Metrics:   metrics,
		Status:    StatusPending,
		CreatedBy: &userID,
		CreatedAt: time.Now().UTC(),
	}
	if err := s.store.Create(ctx, export); err != nil {
		return nil, err
	}

	if err := s.queue.EnqueueExport(ctx, export.ID); err != nil {
		_ = s.store.Fail(ctx, export.ID, string(apperr.CodeUnavailable), "The export could not be queued. Try again.")
		return nil, fmt.Errorf("enqueue export: %w", err)
	}

	if err := s.usage.Add(ctx, access.Project.OrganizationID, time.Now().UTC().Truncate(24*time.Hour),
		usage.Counters{ExportsCreated: 1}); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &access.Project.OrganizationID,
		UserID:         &userID,
		Action:         audit.ActionExportCreated,
		ResourceType:   "export",
		ResourceID:     &export.ID,
		Metadata:       map[string]any{"format": string(format), "dataset": string(dataset)},
	})
	return export, nil
}

func parseMetrics(raw []string) ([]analytics.Metric, error) {
	if len(raw) == 0 {
		return analytics.AllMetrics(), nil
	}
	seen := make(map[analytics.Metric]struct{}, len(raw))
	out := make([]analytics.Metric, 0, len(raw))
	for _, item := range raw {
		metric, err := analytics.ParseMetric(item)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[metric]; dup {
			continue
		}
		seen[metric] = struct{}{}
		out = append(out, metric)
	}
	return out, nil
}

func (s *Service) List(ctx context.Context, userID, projectID uuid.UUID, p pagination.Params) (pagination.Page[*Export], error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return pagination.Page[*Export]{}, err
	}
	return s.store.List(ctx, projectID, p)
}

func (s *Service) Get(ctx context.Context, userID, projectID, exportID uuid.UUID) (*Export, error) {
	if _, err := s.projects.Authorize(ctx, userID, projectID, organizations.PermViewAnalytics); err != nil {
		return nil, err
	}
	return s.store.ByProjectAndID(ctx, projectID, exportID)
}

type Download struct {
	RedirectURL string
	Content     []byte
	ContentType string
	Filename    string
}

const presignTTL = 10 * time.Minute

func (s *Service) Download(ctx context.Context, userID, projectID, exportID uuid.UUID) (*Download, error) {
	export, err := s.Get(ctx, userID, projectID, exportID)
	if err != nil {
		return nil, err
	}
	switch export.Status {
	case StatusCompleted:
	case StatusFailed:
		return nil, apperr.New(apperr.CodeExportNotReady, 409,
			fmt.Sprintf("The export failed: %s", export.ErrorMessage))
	default:
		return nil, apperr.New(apperr.CodeExportNotReady, 409, "The export is still being generated.")
	}

	if export.ObjectKey != "" && s.storage.Enabled() {
		url, err := s.storage.PresignedURL(ctx, export.ObjectKey, export.Filename(), presignTTL)
		if err != nil {
			return nil, err
		}
		return &Download{RedirectURL: url}, nil
	}

	content, contentType, err := s.files.Get(ctx, export.ID)
	if err != nil {
		return nil, err
	}
	return &Download{Content: content, ContentType: contentType, Filename: export.Filename()}, nil
}
