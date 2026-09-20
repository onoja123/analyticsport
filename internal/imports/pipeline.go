package imports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/pkg/logger"
)

type Pipeline struct {
	imports     *Store
	payloads    *PayloadStore
	facts       *analytics.FactStore
	aggregator  *analytics.Aggregator
	projects    *projects.Store
	connections *providers.ConnectionStore
	registry    *providers.Registry
	storage     *storage.Client
	audit       *audit.Logger
}

func NewPipeline(
	importStore *Store,
	payloads *PayloadStore,
	facts *analytics.FactStore,
	aggregator *analytics.Aggregator,
	projectStore *projects.Store,
	connections *providers.ConnectionStore,
	registry *providers.Registry,
	objectStorage *storage.Client,
	auditLog *audit.Logger,
) *Pipeline {
	return &Pipeline{
		imports:     importStore,
		payloads:    payloads,
		facts:       facts,
		aggregator:  aggregator,
		projects:    projectStore,
		connections: connections,
		registry:    registry,
		storage:     objectStorage,
		audit:       auditLog,
	}
}

var ErrRetryable = errors.New("import failed with a transient error")

var errCancelled = errors.New("import cancelled")

func (p *Pipeline) Run(ctx context.Context, importID uuid.UUID) error {
	imp, err := p.imports.Claim(ctx, importID)
	if err != nil {
		return err
	}
	if imp == nil {

		logger.From(ctx).InfoContext(ctx, "import not claimable, skipping",
			slog.String("import_id", importID.String()))
		return nil
	}

	ctx = logger.WithField(ctx, logger.FieldImportID, imp.ID.String())
	ctx = logger.WithField(ctx, logger.FieldProjectID, imp.ProjectID.String())
	ctx = logger.WithField(ctx, logger.FieldProvider, string(imp.Provider))

	project, err := p.projects.ByID(ctx, imp.ProjectID)
	if err != nil {
		return p.fail(ctx, imp, err)
	}

	runErr := p.execute(ctx, imp, project)
	switch {
	case errors.Is(runErr, errCancelled):
		return p.finishCancelled(ctx, imp)
	case runErr != nil:
		return p.fail(ctx, imp, runErr)
	}
	return p.complete(ctx, imp, project)
}

func (p *Pipeline) execute(ctx context.Context, imp *Import, project *projects.Project) error {
	switch imp.Kind {
	case KindCSV:
		return p.runCSV(ctx, imp)
	case KindProvider:
		return p.runProvider(ctx, imp, project)
	default:
		return apperr.Invalid(fmt.Sprintf("Unknown import kind %q.", imp.Kind))
	}
}

const factBatchSize = 500

func (p *Pipeline) runProvider(ctx context.Context, imp *Import, project *projects.Project) error {
	provider, err := p.registry.Get(imp.Provider)
	if err != nil {
		return err
	}
	capabilities := provider.Capabilities()
	if !capabilities.HistoricalImport {
		return apperr.New(apperr.CodeProviderUnsupported, 422, fmt.Sprintf(
			"%s does not support historical analytics import.", imp.Provider))
	}
	if imp.ProviderConnectionID == nil {
		return apperr.New(apperr.CodeProviderNotConnected, 409,
			fmt.Sprintf("The import has no %s connection.", imp.Provider))
	}

	stored, err := p.connections.ByID(ctx, *imp.ProviderConnectionID)
	if err != nil {
		return err
	}
	conn, err := p.connections.Decrypt(stored)
	if err != nil {
		return err
	}
	if conn.Expired(time.Now()) {
		_ = p.connections.MarkStatus(ctx, stored.ID, providers.StatusExpired, "credentials expired")
		return apperr.New(apperr.CodeCredentialsExpired, 409,
			fmt.Sprintf("The %s credentials have expired. Reconnect the provider and start a new import.", imp.Provider))
	}

	dateRange, ok := imp.Range()
	if !ok {
		return apperr.Validation("The import has no date range.")
	}

	query := providers.AnalyticsQuery{
		StartDate:   dateRange.From,
		EndDate:     dateRange.To,
		Granularity: analytics.GranularityDay,
		Metrics:     capabilities.SupportedMetrics(),
		Dimensions:  imp.Dimensions,
		Cursor:      imp.Checkpoint,
	}

	if imp.Checkpoint != "" && imp.Attempt > 1 {
		query.Cursor = imp.Checkpoint
	}

	remote := providers.RemoteProject{ID: imp.SourceProjectID, Name: imp.SourceProjectName}
	var rawPages [][]byte

	for {
		if err := p.checkCancelled(ctx, imp.ID); err != nil {
			return err
		}

		page, err := provider.GetAnalytics(ctx, conn, remote, query)
		if err != nil {
			return p.classifyProviderError(ctx, stored.ID, err)
		}

		facts, discovered := p.toFacts(imp, page.Rows)
		result, err := p.facts.Upsert(ctx, facts)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrRetryable, err)
		}

		if p.storage.Enabled() {
			if encoded, err := json.Marshal(page.Rows); err == nil {
				rawPages = append(rawPages, encoded)
			}
		}

		update := ProgressUpdate{
			Stage:             StageFetching,
			Checkpoint:        page.NextCursor,
			RecordsDiscovered: discovered,
			RecordsImported:   result.Inserted + result.Updated,
			RecordsSkipped:    result.Skipped,
			Warnings:          page.Warnings,
		}
		if !page.HasMore {
			update.Stage = StageNormalizing
		}
		if err := p.imports.AdvanceProgress(ctx, imp.ID, update); err != nil {
			return fmt.Errorf("%w: %v", ErrRetryable, err)
		}

		if !page.HasMore {
			break
		}
		query.Cursor = page.NextCursor
	}

	p.archiveRawPages(ctx, imp, rawPages)
	return nil
}

func (p *Pipeline) classifyProviderError(ctx context.Context, connectionID uuid.UUID, err error) error {
	switch providers.Kind(err) {
	case providers.KindAuthentication:
		if markErr := p.connections.MarkStatus(ctx, connectionID, providers.StatusExpired, err.Error()); markErr != nil {
			logger.From(ctx).ErrorContext(ctx, "mark connection expired", slog.String("error", markErr.Error()))
		}
	case providers.KindPermission:
		if markErr := p.connections.MarkStatus(ctx, connectionID, providers.StatusError, err.Error()); markErr != nil {
			logger.From(ctx).ErrorContext(ctx, "mark connection errored", slog.String("error", markErr.Error()))
		}
	}
	if providers.Retryable(err) {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}
	return err
}

func (p *Pipeline) toFacts(imp *Import, rows []providers.Row) ([]analytics.Fact, int64) {
	facts := make([]analytics.Fact, 0, len(rows))
	for _, row := range rows {
		quality := row.Quality
		if quality == "" {
			quality = analytics.QualityExact
		}
		facts = append(facts, analytics.Fact{
			ProjectID:         imp.ProjectID,
			ImportID:          imp.ID,
			Provider:          string(imp.Provider),
			SourceProjectID:   imp.SourceProjectID,
			SourceRecordID:    row.SourceRecordID,
			Date:              row.Date,
			Dimension:         row.Dimension,
			DimensionValue:    row.DimensionValue,
			PageViews:         row.PageViews,
			UniqueVisitors:    row.UniqueVisitors,
			Sessions:          row.Sessions,
			SessionsSupported: row.SessionsSupported,
			Quality:           row.Quality,
		})
	}
	return facts, int64(len(rows))
}

func (p *Pipeline) archiveRawPages(ctx context.Context, imp *Import, pages [][]byte) {
	if !p.storage.Enabled() || len(pages) == 0 {
		return
	}
	key := fmt.Sprintf("imports/%s/%s/raw.jsonl", imp.ProjectID, imp.ID)
	body := bytes.Join(pages, []byte("\n"))
	if err := p.storage.Put(ctx, key, body, "application/x-ndjson"); err != nil {
		logger.From(ctx).WarnContext(ctx, "archive raw import payload", slog.String("error", err.Error()))
		return
	}
	if err := p.imports.SetRawObjectKey(ctx, imp.ID, key); err != nil {
		logger.From(ctx).WarnContext(ctx, "record raw import payload key", slog.String("error", err.Error()))
	}
}

func (p *Pipeline) runCSV(ctx context.Context, imp *Import) error {
	payload, err := p.payloads.Get(ctx, imp.ID)
	if err != nil {
		return err
	}

	rows, report, err := ParseCSV(bytes.NewReader(payload.Content))
	if err != nil {
		return err
	}

	facts := csvFacts(imp, rows, report)

	for start := 0; start < len(facts); start += factBatchSize {
		if err := p.checkCancelled(ctx, imp.ID); err != nil {
			return err
		}
		end := min(start+factBatchSize, len(facts))

		result, err := p.facts.Upsert(ctx, facts[start:end])
		if err != nil {
			return fmt.Errorf("%w: %v", ErrRetryable, err)
		}
		if err := p.imports.AdvanceProgress(ctx, imp.ID, ProgressUpdate{
			Stage:             StagePersisting,
			Checkpoint:        analytics.FormatDate(facts[end-1].Date),
			RecordsDiscovered: int64(end - start),
			RecordsImported:   result.Inserted + result.Updated,
			RecordsSkipped:    result.Skipped,
		}); err != nil {
			return fmt.Errorf("%w: %v", ErrRetryable, err)
		}
	}

	if err := p.imports.AdvanceProgress(ctx, imp.ID, ProgressUpdate{
		Stage:         StageNormalizing,
		RecordsFailed: int64(report.RowsRejected),
		Warnings:      rowErrorSummaries(report.Errors),
	}); err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}

	p.archiveCSV(ctx, imp, payload)
	return nil
}

func csvFacts(imp *Import, rows []ParsedRow, report *CSVReport) []analytics.Fact {
	facts := make([]analytics.Fact, 0, len(rows))
	totals := make(map[time.Time]*analytics.Fact)
	var totalOrder []time.Time

	for _, row := range rows {
		quality := row.Quality
		if quality == "" {
			quality = analytics.QualityExact
		}
		facts = append(facts, analytics.Fact{
			ProjectID:         imp.ProjectID,
			ImportID:          imp.ID,
			Provider:          string(imp.Provider),
			SourceProjectID:   imp.SourceProjectID,
			Date:              row.Date,
			Dimension:         row.Dimension,
			DimensionValue:    row.DimensionValue,
			PageViews:         row.PageViews,
			UniqueVisitors:    row.UniqueVisitors,
			Sessions:          row.Sessions,
			SessionsSupported: report.HasSessions,
			Quality:           quality,
		})

		if row.Dimension == analytics.DimensionTotal {
			continue
		}
		total, ok := totals[row.Date]
		if !ok {
			total = &analytics.Fact{
				ProjectID:         imp.ProjectID,
				ImportID:          imp.ID,
				Provider:          string(imp.Provider),
				SourceProjectID:   imp.SourceProjectID,
				Date:              row.Date,
				Dimension:         analytics.DimensionTotal,
				SessionsSupported: report.HasSessions,
				Quality:           analytics.QualityEstimated,
			}
			totals[row.Date] = total
			totalOrder = append(totalOrder, row.Date)
		}
		total.PageViews += row.PageViews
		total.UniqueVisitors += row.UniqueVisitors
		total.Sessions += row.Sessions
	}

	for _, date := range totalOrder {
		facts = append(facts, *totals[date])
	}
	return facts
}

func rowErrorSummaries(errs []RowError) []string {
	out := make([]string, 0, len(errs))
	for _, e := range errs {
		out = append(out, fmt.Sprintf("line %d: %s: %s", e.Line, e.Column, e.Message))
	}
	return out
}

func (p *Pipeline) archiveCSV(ctx context.Context, imp *Import, payload *Payload) {
	if !p.storage.Enabled() {
		return
	}
	key := fmt.Sprintf("imports/%s/%s/source.csv", imp.ProjectID, imp.ID)
	if err := p.storage.Put(ctx, key, payload.Content, payload.ContentType); err != nil {
		logger.From(ctx).WarnContext(ctx, "archive uploaded csv", slog.String("error", err.Error()))
		return
	}
	if err := p.imports.SetRawObjectKey(ctx, imp.ID, key); err != nil {
		logger.From(ctx).WarnContext(ctx, "record uploaded csv key", slog.String("error", err.Error()))
	}
}

func (p *Pipeline) complete(ctx context.Context, imp *Import, project *projects.Project) error {
	if err := p.imports.SetStage(ctx, imp.ID, StageAggregating); err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}

	touched, err := p.facts.DatesForImport(ctx, imp.ID)
	if err != nil {
		return p.fail(ctx, imp, fmt.Errorf("%w: %v", ErrRetryable, err))
	}
	if touched != nil {
		if err := p.aggregator.Recompute(ctx, imp.ProjectID, analytics.OriginImported, *touched); err != nil {
			return p.fail(ctx, imp, fmt.Errorf("%w: %v", ErrRetryable, err))
		}
	}

	if err := p.imports.SetStage(ctx, imp.ID, StageReconciling); err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}

	current, err := p.imports.ByID(ctx, imp.ID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}
	reconciliation, err := p.reconcile(ctx, current)
	if err != nil {
		return p.fail(ctx, imp, fmt.Errorf("%w: %v", ErrRetryable, err))
	}

	status := StatusCompleted
	if current.RecordsFailed > 0 {
		status = StatusCompletedWithErrors
	}
	if err := p.imports.Finish(ctx, imp.ID, status, reconciliation, "", ""); err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}
	p.cleanupPayload(ctx, imp.ID)

	p.audit.Record(ctx, audit.Record{
		OrganizationID: &project.OrganizationID,
		UserID:         imp.CreatedBy,
		Action:         audit.ActionImportCompleted,
		ResourceType:   "import",
		ResourceID:     &imp.ID,
		Metadata: map[string]any{
			"provider":         string(imp.Provider),
			"records_imported": current.RecordsImported,
			"records_skipped":  current.RecordsSkipped,
			"records_failed":   current.RecordsFailed,
			"matched":          reconciliation.Matched,
		},
	})

	logger.From(ctx).InfoContext(ctx, "import completed",
		slog.String("status", string(status)),
		slog.Int64("records_imported", current.RecordsImported),
		slog.Bool("reconciliation_matched", reconciliation.Matched))
	return nil
}

func (p *Pipeline) fail(ctx context.Context, imp *Import, cause error) error {
	appErr := apperr.From(cause)
	if provErr := providers.AsAppError(cause); provErr != nil {
		appErr = provErr
	}

	if errors.Is(cause, ErrRetryable) {

		logger.From(ctx).WarnContext(ctx, "import hit a transient failure, will retry",
			slog.String("error", cause.Error()))
		return cause
	}

	if err := p.imports.Finish(ctx, imp.ID, StatusFailed, nil, string(appErr.Code), appErr.Message); err != nil {
		return err
	}
	p.cleanupPayload(ctx, imp.ID)

	if project, err := p.projects.ByID(ctx, imp.ProjectID); err == nil {
		p.audit.Record(ctx, audit.Record{
			OrganizationID: &project.OrganizationID,
			UserID:         imp.CreatedBy,
			Action:         audit.ActionImportFailed,
			ResourceType:   "import",
			ResourceID:     &imp.ID,
			Metadata:       map[string]any{"error_code": string(appErr.Code)},
		})
	}

	logger.From(ctx).ErrorContext(ctx, "import failed",
		slog.String("error_code", string(appErr.Code)),
		slog.String("error", cause.Error()))
	return nil
}

func (p *Pipeline) finishCancelled(ctx context.Context, imp *Import) error {
	if err := p.imports.Finish(ctx, imp.ID, StatusCancelled, nil, "", "Cancelled by request."); err != nil {
		return err
	}
	p.cleanupPayload(ctx, imp.ID)
	logger.From(ctx).InfoContext(ctx, "import cancelled")
	return nil
}

func (p *Pipeline) cleanupPayload(ctx context.Context, importID uuid.UUID) {
	if err := p.payloads.Delete(ctx, importID); err != nil {
		logger.From(ctx).WarnContext(ctx, "delete import payload", slog.String("error", err.Error()))
	}
}

func (p *Pipeline) checkCancelled(ctx context.Context, importID uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}
	requested, err := p.imports.CancelRequested(ctx, importID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRetryable, err)
	}
	if requested {
		return errCancelled
	}
	return nil
}

func (p *Pipeline) Reconcile(ctx context.Context, importID uuid.UUID) error {
	imp, err := p.imports.ByID(ctx, importID)
	if err != nil {
		return err
	}
	if !imp.Status.Terminal() {
		return apperr.Conflict(apperr.CodeConflict,
			fmt.Sprintf("Import %s is still %s; reconcile it once it finishes.", imp.ID, imp.Status))
	}

	touched, err := p.facts.DatesForImport(ctx, imp.ID)
	if err != nil {
		return err
	}
	if touched != nil {
		if err := p.aggregator.Recompute(ctx, imp.ProjectID, analytics.OriginImported, *touched); err != nil {
			return err
		}
	}

	reconciliation, err := p.reconcile(ctx, imp)
	if err != nil {
		return err
	}
	return p.imports.SetReconciliation(ctx, imp.ID, reconciliation)
}
