package analytics_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/internal/testsupport"
)

func seedProject(ctx context.Context, t *testing.T, pool *database.Pool, timezone string) uuid.UUID {
	t.Helper()

	orgID, userID, projectID := uuid.New(), uuid.New(), uuid.New()

	if _, err := pool.Exec(ctx,
		`INSERT INTO users (id, email, password_hash) VALUES ($1, $2, 'x')`,
		userID, userID.String()+"@example.test"); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO organizations (id, name, slug) VALUES ($1, 'Test Org', $2)`,
		orgID, "org-"+orgID.String()[:8]); err != nil {
		t.Fatalf("seed organization: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO projects (id, organization_id, name, slug, tracking_id, timezone, tracking_salt)
		 VALUES ($1, $2, 'Test', $3, $4, $5, 'salt')`,
		projectID, orgID, "p-"+projectID.String()[:8], "prj_"+projectID.String()[:12], timezone); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	return projectID
}

func seedImport(ctx context.Context, t *testing.T, pool *database.Pool, projectID uuid.UUID) uuid.UUID {
	t.Helper()

	importID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO analytics_imports (id, project_id, provider, kind, status)
		 VALUES ($1, $2, 'vercel', 'provider', 'completed')`,
		importID, projectID); err != nil {
		t.Fatalf("seed import: %v", err)
	}
	return importID
}

func mustDate(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := analytics.ParseDate(value)
	if err != nil {
		t.Fatalf("parse date: %v", err)
	}
	return parsed
}

func insertEvent(ctx context.Context, t *testing.T, store *analytics.EventStore, projectID uuid.UUID, day, visitor, session, path string) {
	t.Helper()

	date := mustDate(t, day)
	_, err := store.InsertBatch(ctx, []analytics.Event{{
		ID:         uuid.New(),
		ProjectID:  projectID,
		Timestamp:  date.Add(12 * time.Hour),
		LocalDate:  date,
		EventType:  analytics.EventPageView,
		Path:       path,
		Country:    "NG",
		DeviceType: "desktop",
		Browser:    "Chrome",
		OS:         "macOS",
		SessionID:  session,
		VisitorID:  visitor,
		Origin:     analytics.OriginTracked,
		Provider:   analytics.ProviderAnalyticsPort,
		DedupeKey:  analytics.DedupeKeyForTrackedEvent(visitor, session, path, analytics.EventPageView, "", date.Add(12*time.Hour)),
	}})
	if err != nil {
		t.Fatalf("insert event: %v", err)
	}
}

func TestAggregateTrackedEvents(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	events := analytics.NewEventStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, events)

	insertEvent(ctx, t, events, projectID, "2026-01-01", "visitor-a", "session-1", "/")
	insertEvent(ctx, t, events, projectID, "2026-01-01", "visitor-a", "session-1", "/pricing")
	insertEvent(ctx, t, events, projectID, "2026-01-01", "visitor-b", "session-2", "/")
	insertEvent(ctx, t, events, projectID, "2026-01-02", "visitor-a", "session-3", "/")

	fullRange := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-02")}
	if err := aggregator.Recompute(ctx, projectID, analytics.OriginTracked, fullRange); err != nil {
		t.Fatalf("recompute: %v", err)
	}

	daily, err := queries.Daily(ctx, projectID, fullRange)
	if err != nil {
		t.Fatalf("daily: %v", err)
	}

	if len(daily) != 2 {
		t.Fatalf("daily rows = %d, want 2", len(daily))
	}

	if daily[0].PageViews != 3 || daily[0].UniqueVisitors != 2 || daily[0].Sessions != 2 {
		t.Fatalf("first day = %+v", daily[0])
	}

	overview, err := queries.Overview(ctx, projectID, fullRange)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}

	if overview.Total.PageViews.Value != 4 {
		t.Fatalf("page views = %d, want 4", overview.Total.PageViews.Value)
	}

	if overview.Total.UniqueVisitors.Value != 2 {
		t.Fatalf("unique visitors = %d, want 2 across the period", overview.Total.UniqueVisitors.Value)
	}

	if overview.Tracked.UniqueVisitors.Quality != analytics.QualityExact {
		t.Fatalf("tracked visitor quality = %q, want exact", overview.Tracked.UniqueVisitors.Quality)
	}
}

func TestAggregateIsIdempotent(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	events := analytics.NewEventStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, events)

	insertEvent(ctx, t, events, projectID, "2026-01-01", "visitor-a", "session-1", "/")
	r := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-01")}

	for i := 0; i < 3; i++ {
		if err := aggregator.Recompute(ctx, projectID, analytics.OriginTracked, r); err != nil {
			t.Fatalf("recompute %d: %v", i, err)
		}
	}

	overview, err := queries.Overview(ctx, projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if overview.Total.PageViews.Value != 1 {
		t.Fatalf("page views = %d after three recomputations, want 1", overview.Total.PageViews.Value)
	}
}

func TestAggregateRemovesStaleRows(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	events := analytics.NewEventStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, events)

	insertEvent(ctx, t, events, projectID, "2026-01-01", "visitor-a", "session-1", "/")
	r := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-01")}
	if err := aggregator.Recompute(ctx, projectID, analytics.OriginTracked, r); err != nil {
		t.Fatalf("recompute: %v", err)
	}

	if _, err := events.DeleteBefore(ctx, projectID, mustDate(t, "2026-01-02"), 100); err != nil {
		t.Fatalf("delete events: %v", err)
	}
	if err := aggregator.Recompute(ctx, projectID, analytics.OriginTracked, r); err != nil {
		t.Fatalf("recompute after deletion: %v", err)
	}

	daily, err := queries.Daily(ctx, projectID, r)
	if err != nil {
		t.Fatalf("daily: %v", err)
	}
	if len(daily) != 0 {
		t.Fatalf("daily rows = %d, want 0 once the events are gone", len(daily))
	}
}

func TestAggregateImportedFacts(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	facts := analytics.NewFactStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, analytics.NewEventStore(pool))

	importID := seedImport(ctx, t, pool, projectID)
	day := mustDate(t, "2026-01-01")
	batch := []analytics.Fact{
		{ProjectID: projectID, ImportID: importID, Provider: "vercel", Date: day,
			Dimension: analytics.DimensionTotal, PageViews: 100, UniqueVisitors: 60,
			Sessions: 80, SessionsSupported: true, Quality: analytics.QualityExact},
		{ProjectID: projectID, ImportID: importID, Provider: "vercel", Date: day,
			Dimension: analytics.DimensionPath, DimensionValue: "/", PageViews: 70,
			UniqueVisitors: 40, Quality: analytics.QualityExact},
		{ProjectID: projectID, ImportID: importID, Provider: "vercel", Date: day,
			Dimension: analytics.DimensionPath, DimensionValue: "/pricing", PageViews: 30,
			UniqueVisitors: 20, Quality: analytics.QualityPartial},
	}

	result, err := facts.Upsert(ctx, batch)
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}

	if result.Inserted != 3 {
		t.Fatalf("inserted = %d, want 3", result.Inserted)
	}

	r := analytics.DateRange{From: day, To: day}
	if err := aggregator.Recompute(ctx, projectID, analytics.OriginImported, r); err != nil {
		t.Fatalf("recompute: %v", err)
	}

	overview, err := queries.Overview(ctx, projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}

	if overview.Imported.PageViews.Value != 100 || overview.Imported.Sessions.Value != 80 {
		t.Fatalf("imported metrics = %+v", overview.Imported)
	}

	breakdown, err := queries.Breakdown(ctx, projectID, analytics.DimensionPath, r, analytics.BreakdownFilter{})
	if err != nil {
		t.Fatalf("breakdown: %v", err)
	}

	if len(breakdown.Rows) != 2 {
		t.Fatalf("breakdown rows = %d, want 2", len(breakdown.Rows))
	}

	if breakdown.Rows[0].Value != "/" || breakdown.Rows[0].PageViews.Value != 70 {
		t.Fatalf("top row = %+v", breakdown.Rows[0])
	}

	if breakdown.Rows[1].PageViews.Quality != analytics.QualityPartial {
		t.Fatalf("quality = %q, want partial", breakdown.Rows[1].PageViews.Quality)
	}
}

func TestFactUpsertIsIdempotent(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	facts := analytics.NewFactStore(pool)

	importID := seedImport(ctx, t, pool, projectID)
	day := mustDate(t, "2026-01-01")
	fact := analytics.Fact{
		ProjectID: projectID, ImportID: importID, Provider: "vercel", Date: day,
		Dimension: analytics.DimensionTotal, PageViews: 100, UniqueVisitors: 60,
		Sessions: 80, SessionsSupported: true, Quality: analytics.QualityExact,
	}

	if _, err := facts.Upsert(ctx, []analytics.Fact{fact}); err != nil {
		t.Fatalf("first upsert: %v", err)
	}

	repeat, err := facts.Upsert(ctx, []analytics.Fact{fact})
	if err != nil {
		t.Fatalf("repeat upsert: %v", err)
	}

	if repeat.Inserted != 0 || repeat.Updated != 0 || repeat.Skipped != 1 {
		t.Fatalf("repeat result = %+v, want one skip", repeat)
	}

	corrected := fact
	corrected.PageViews = 120
	changed, err := facts.Upsert(ctx, []analytics.Fact{corrected})
	if err != nil {
		t.Fatalf("corrected upsert: %v", err)
	}

	if changed.Updated != 1 || changed.Inserted != 0 {
		t.Fatalf("corrected result = %+v, want one update", changed)
	}

	totals, err := facts.TotalsForImport(ctx, importID)
	if err != nil {
		t.Fatalf("totals: %v", err)
	}

	if totals.Rows != 1 || totals.PageViews != 120 {
		t.Fatalf("totals = %+v, want a single corrected row", totals)
	}
}

func TestOverviewCombinesOriginsHonestly(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	events := analytics.NewEventStore(pool)
	facts := analytics.NewFactStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, events)

	day := mustDate(t, "2026-01-01")

	if _, err := facts.Upsert(ctx, []analytics.Fact{{
		ProjectID: projectID, ImportID: seedImport(ctx, t, pool, projectID), Provider: "vercel", Date: day,
		Dimension: analytics.DimensionTotal, PageViews: 1000, UniqueVisitors: 400,
		SessionsSupported: false, Quality: analytics.QualityExact,
	}}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	insertEvent(ctx, t, events, projectID, "2026-01-01", "visitor-a", "session-1", "/")

	r := analytics.DateRange{From: day, To: day}
	for _, origin := range []analytics.DataOrigin{analytics.OriginImported, analytics.OriginTracked} {
		if err := aggregator.Recompute(ctx, projectID, origin, r); err != nil {
			t.Fatalf("recompute %s: %v", origin, err)
		}
	}

	overview, err := queries.Overview(ctx, projectID, r)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}

	if overview.Total.PageViews.Value != 1001 {
		t.Fatalf("page views = %d, want 1001", overview.Total.PageViews.Value)
	}

	if overview.Imported.Sessions.Quality != analytics.QualityUnsupported {
		t.Fatalf("imported session quality = %q, want unsupported", overview.Imported.Sessions.Quality)
	}

	if overview.Total.Sessions.Value != 1 {
		t.Fatalf("sessions = %d, want only the tracked session", overview.Total.Sessions.Value)
	}

	if overview.Total.Sessions.Quality != analytics.QualityPartial {
		t.Fatalf("combined session quality = %q, want partial", overview.Total.Sessions.Quality)
	}
}

func TestTimeseriesSeparatesOrigins(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "UTC")
	events := analytics.NewEventStore(pool)
	facts := analytics.NewFactStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, events)

	if _, err := facts.Upsert(ctx, []analytics.Fact{{
		ProjectID: projectID, ImportID: seedImport(ctx, t, pool, projectID), Provider: "vercel",
		Date: mustDate(t, "2026-01-01"), Dimension: analytics.DimensionTotal,
		PageViews: 500, UniqueVisitors: 200, Quality: analytics.QualityExact,
	}}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	insertEvent(ctx, t, events, projectID, "2026-01-03", "visitor-a", "session-1", "/")

	r := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-03")}
	for _, origin := range []analytics.DataOrigin{analytics.OriginImported, analytics.OriginTracked} {
		if err := aggregator.Recompute(ctx, projectID, origin, r); err != nil {
			t.Fatalf("recompute %s: %v", origin, err)
		}
	}

	points, err := queries.Timeseries(ctx, projectID, r, analytics.GranularityDay)
	if err != nil {
		t.Fatalf("timeseries: %v", err)
	}

	if len(points) != 2 {
		t.Fatalf("points = %d, want one per day with data", len(points))
	}

	if points[0].Imported.PageViews.Value != 500 || points[0].Tracked.PageViews.Value != 0 {
		t.Fatalf("first point = %+v", points[0])
	}

	if points[1].Tracked.PageViews.Value != 1 || points[1].Imported.PageViews.Value != 0 {
		t.Fatalf("last point = %+v", points[1])
	}
}

func TestAggregationUsesProjectTimezone(t *testing.T) {
	pool := testsupport.Pool(t)
	ctx := testsupport.Context(t)

	projectID := seedProject(ctx, t, pool, "Africa/Lagos")
	events := analytics.NewEventStore(pool)
	aggregator := analytics.NewAggregator(pool)
	queries := analytics.NewQueryService(pool, events)

	lagos, err := time.LoadLocation("Africa/Lagos")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	occurredAt := time.Date(2026, 1, 1, 23, 30, 0, 0, time.UTC)
	local := occurredAt.In(lagos)
	localDate := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)

	if _, err := events.InsertBatch(ctx, []analytics.Event{{
		ID: uuid.New(), ProjectID: projectID, Timestamp: occurredAt, LocalDate: localDate,
		EventType: analytics.EventPageView, Path: "/", SessionID: "s", VisitorID: "v",
		Origin: analytics.OriginTracked, Provider: analytics.ProviderAnalyticsPort,
		DedupeKey: "tz-test",
	}}); err != nil {
		t.Fatalf("insert event: %v", err)
	}

	r := analytics.DateRange{From: mustDate(t, "2026-01-01"), To: mustDate(t, "2026-01-02")}
	if err := aggregator.Recompute(ctx, projectID, analytics.OriginTracked, r); err != nil {
		t.Fatalf("recompute: %v", err)
	}

	daily, err := queries.Daily(ctx, projectID, r)
	if err != nil {
		t.Fatalf("daily: %v", err)
	}
	if len(daily) != 1 {
		t.Fatalf("daily rows = %d, want 1", len(daily))
	}
	if got := analytics.FormatDate(daily[0].Date); got != "2026-01-02" {
		t.Fatalf("aggregated to %s, want the local date 2026-01-02", got)
	}
}
