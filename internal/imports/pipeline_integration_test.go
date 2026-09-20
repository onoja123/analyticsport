package imports_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/internal/imports"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/internal/testsupport"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

type harness struct {
	pool      *database.Pool
	pipeline  *imports.Pipeline
	store     *imports.Store
	payloads  *imports.PayloadStore
	queries   *analytics.QueryService
	projectID uuid.UUID
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	orgID, projectID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO organizations (id, name, slug) VALUES ($1, 'Org', $2)`,
		orgID, "org-"+orgID.String()[:8]); err != nil {
		t.Fatalf("seed organization: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO projects (id, organization_id, name, slug, tracking_id, timezone, tracking_salt)
		 VALUES ($1, $2, 'Project', $3, $4, 'UTC', 'salt')`,
		projectID, orgID, "p-"+projectID.String()[:8], "prj_"+projectID.String()[:12]); err != nil {
		t.Fatalf("seed project: %v", err)
	}

	secrets, err := crypto.NewAESSecretManager(make([]byte, crypto.KeySize))
	if err != nil {
		t.Fatalf("secret manager: %v", err)
	}

	events := analytics.NewEventStore(pool)
	store := imports.NewStore(pool)
	payloads := imports.NewPayloadStore(pool)
	registry := providers.NewRegistry(providers.NewManual())

	var objectStorage *storage.Client
	pipeline := imports.NewPipeline(store, payloads, analytics.NewFactStore(pool),
		analytics.NewAggregator(pool), projects.NewStore(pool),
		providers.NewConnectionStore(pool, secrets), registry, objectStorage, audit.New(pool))

	return &harness{
		pool:      pool,
		pipeline:  pipeline,
		store:     store,
		payloads:  payloads,
		queries:   analytics.NewQueryService(pool, events),
		projectID: projectID,
	}
}

func (h *harness) queueCSV(ctx context.Context, t *testing.T, content string) uuid.UUID {
	t.Helper()

	rows, report, err := imports.ParseCSV(strings.NewReader(content))
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}

	from, to := rows[0].Date, rows[len(rows)-1].Date
	imp := &imports.Import{
		ID:         uuid.New(),
		ProjectID:  h.projectID,
		Provider:   providers.NameManual,
		Kind:       imports.KindCSV,
		Status:     imports.StatusPending,
		DateFrom:   &from,
		DateTo:     &to,
		Dimensions: []analytics.Dimension{report.Dimension},
		Stage:      imports.StageQueued,
		CreatedAt:  time.Now().UTC(),
	}
	if err := h.store.Create(ctx, imp); err != nil {
		t.Fatalf("create import: %v", err)
	}
	if err := h.payloads.Put(ctx, imports.Payload{
		ImportID: imp.ID, ContentType: "text/csv", Filename: "history.csv", Content: []byte(content),
	}); err != nil {
		t.Fatalf("store payload: %v", err)
	}
	return imp.ID
}

const sampleCSV = `date,path,page_views,unique_visitors,sessions
2026-01-01,/,1200,600,800
2026-01-01,/pricing,340,210,280
2026-01-02,/,900,500,700
2026-01-02,/pricing,100,60,80
`

func TestPipelineImportsCSVEndToEnd(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, sampleCSV)
	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("run: %v", err)
	}

	imp, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if imp.Status != imports.StatusCompleted {
		t.Fatalf("status = %q (%s)", imp.Status, imp.ErrorMessage)
	}

	if imp.RecordsImported != 6 {
		t.Fatalf("records imported = %d, want 6", imp.RecordsImported)
	}
	if imp.Reconciliation == nil || !imp.Reconciliation.Matched {
		t.Fatalf("reconciliation = %+v, want a match", imp.Reconciliation)
	}

	r := analytics.DateRange{From: *imp.DateFrom, To: *imp.DateTo}
	overview, err := h.queries.Overview(ctx, h.projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if overview.Imported.PageViews.Value != 2540 {
		t.Fatalf("page views = %d, want 2540", overview.Imported.PageViews.Value)
	}

	breakdown, err := h.queries.Breakdown(ctx, h.projectID, analytics.DimensionPath, r, analytics.BreakdownFilter{})
	if err != nil {
		t.Fatalf("breakdown: %v", err)
	}
	if len(breakdown.Rows) != 2 || breakdown.Rows[0].Value != "/" {
		t.Fatalf("breakdown = %+v", breakdown.Rows)
	}
	if breakdown.Rows[0].PageViews.Value != 2100 {
		t.Fatalf("root page views = %d, want 2100", breakdown.Rows[0].PageViews.Value)
	}

	if _, err := h.payloads.Get(ctx, importID); err == nil {
		t.Fatal("the import payload was not cleaned up")
	}
}

func TestPipelineIsIdempotent(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	first := h.queueCSV(ctx, t, sampleCSV)
	if err := h.pipeline.Run(ctx, first); err != nil {
		t.Fatalf("first run: %v", err)
	}

	r := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-02")}
	before, err := h.queries.Overview(ctx, h.projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}

	second := h.queueCSV(ctx, t, sampleCSV)
	if err := h.pipeline.Run(ctx, second); err != nil {
		t.Fatalf("second run: %v", err)
	}

	imp, err := h.store.ByID(ctx, second)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if imp.RecordsImported != 0 {
		t.Fatalf("re-importing wrote %d records, want 0", imp.RecordsImported)
	}
	if imp.RecordsSkipped != 6 {
		t.Fatalf("skipped = %d, want 6", imp.RecordsSkipped)
	}

	after, err := h.queries.Overview(ctx, h.projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if after.Imported.PageViews.Value != before.Imported.PageViews.Value {
		t.Fatalf("page views changed from %d to %d on re-import",
			before.Imported.PageViews.Value, after.Imported.PageViews.Value)
	}
}

func TestPipelineAbsorbsCorrectedFigures(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	original := h.queueCSV(ctx, t, "date,page_views\n2026-01-01,100\n")
	if err := h.pipeline.Run(ctx, original); err != nil {
		t.Fatalf("first run: %v", err)
	}

	corrected := h.queueCSV(ctx, t, "date,page_views\n2026-01-01,150\n")
	if err := h.pipeline.Run(ctx, corrected); err != nil {
		t.Fatalf("second run: %v", err)
	}

	r := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-01")}
	overview, err := h.queries.Overview(ctx, h.projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if overview.Imported.PageViews.Value != 150 {
		t.Fatalf("page views = %d, want the corrected 150", overview.Imported.PageViews.Value)
	}

	var factCount int
	if err := h.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM imported_facts WHERE project_id = $1`, h.projectID).Scan(&factCount); err != nil {
		t.Fatalf("count facts: %v", err)
	}
	if factCount != 1 {
		t.Fatalf("fact rows = %d, want the single corrected row", factCount)
	}
}

func TestPipelineStopsWhenCancelled(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, sampleCSV)
	if _, err := h.store.RequestCancel(ctx, h.projectID, importID); err != nil {
		t.Fatalf("request cancel: %v", err)
	}

	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("run: %v", err)
	}

	imp, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if imp.Status != imports.StatusCancelled {
		t.Fatalf("status = %q, want cancelled", imp.Status)
	}
	if imp.RecordsImported != 0 {
		t.Fatalf("a cancelled import wrote %d records", imp.RecordsImported)
	}
}

func TestPipelineRefusesToRestartATerminalImport(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, sampleCSV)
	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("first run: %v", err)
	}

	before, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}

	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("redelivered run: %v", err)
	}

	after, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if after.Attempt != before.Attempt {
		t.Fatalf("attempt went from %d to %d; a completed import was restarted", before.Attempt, after.Attempt)
	}
	if after.RecordsImported != before.RecordsImported {
		t.Fatalf("records changed from %d to %d", before.RecordsImported, after.RecordsImported)
	}
}

func TestPipelineFailsAnImportWithoutAPayload(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, sampleCSV)
	if err := h.payloads.Delete(ctx, importID); err != nil {
		t.Fatalf("delete payload: %v", err)
	}

	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("run: %v", err)
	}

	imp, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if imp.Status != imports.StatusFailed {
		t.Fatalf("status = %q, want failed", imp.Status)
	}
	if imp.ErrorCode == "" {
		t.Fatal("a failed import has no error code")
	}
}

func TestPipelineRecordsPartialFailures(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, "date,page_views\n2026-01-01,100\nbad-date,50\n2026-01-02,200\n")
	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("run: %v", err)
	}

	imp, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if imp.Status != imports.StatusCompletedWithErrors {
		t.Fatalf("status = %q, want completed_with_errors", imp.Status)
	}
	if imp.RecordsFailed != 1 {
		t.Fatalf("failed = %d, want 1", imp.RecordsFailed)
	}
	if imp.Reconciliation == nil || imp.Reconciliation.Matched {
		t.Fatal("a partially failed import must not reconcile as matched")
	}
	if !strings.Contains(imp.Reconciliation.Summary, "discrepancy") {
		t.Fatalf("summary does not mention the discrepancy: %q", imp.Reconciliation.Summary)
	}

	if imp.RecordsImported != 2 {
		t.Fatalf("imported = %d, want the 2 good rows", imp.RecordsImported)
	}
}

func TestReconcileCanBeRerun(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, sampleCSV)
	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := h.pipeline.Reconcile(ctx, importID); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	imp, err := h.store.ByID(ctx, importID)
	if err != nil {
		t.Fatalf("read import: %v", err)
	}
	if imp.Reconciliation == nil || !imp.Reconciliation.Matched {
		t.Fatalf("reconciliation = %+v", imp.Reconciliation)
	}
}

func TestReconcileRefusesAnUnfinishedImport(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	importID := h.queueCSV(ctx, t, sampleCSV)
	err := h.pipeline.Reconcile(ctx, importID)
	if err == nil {
		t.Fatal("reconciling a pending import was allowed")
	}
	if errors.Is(err, imports.ErrRetryable) {
		t.Fatal("the refusal was reported as retryable")
	}
}

func TestHasActiveImport(t *testing.T) {
	h := newHarness(t)
	ctx := testsupport.Context(t)

	active, err := h.store.HasActive(ctx, h.projectID, providers.NameManual)
	if err != nil {
		t.Fatalf("has active: %v", err)
	}
	if active {
		t.Fatal("an import was reported active before any existed")
	}

	importID := h.queueCSV(ctx, t, sampleCSV)
	if active, err = h.store.HasActive(ctx, h.projectID, providers.NameManual); err != nil || !active {
		t.Fatalf("a pending import was not reported active (err=%v)", err)
	}

	if err := h.pipeline.Run(ctx, importID); err != nil {
		t.Fatalf("run: %v", err)
	}
	if active, err = h.store.HasActive(ctx, h.projectID, providers.NameManual); err != nil || active {
		t.Fatalf("a completed import is still reported active (err=%v)", err)
	}
}

func mustDate(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := analytics.ParseDate(value)
	if err != nil {
		t.Fatalf("parse date: %v", err)
	}
	return parsed
}
