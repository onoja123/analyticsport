package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

const historyCSV = `date,path,page_views,unique_visitors,sessions
2026-08-01,/,1200,600,800
2026-08-01,/pricing,340,210,280
2026-08-02,/,900,500,700
2026-08-02,/pricing,100,60,80
`

const browserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

func TestMigrationFlowEndToEnd(t *testing.T) {
	env := newEnv(t)

	var session struct {
		User         struct{ ID, Email string }
		Organization struct{ ID, Slug, Role string }
		Token        string
	}
	env.mustStatus(env.do(http.MethodPost, "/v1/auth/register", map[string]any{
		"email":             "godwin@example.com",
		"name":              "Godwin",
		"password":          "correct-horse-battery",
		"organization_name": "Onoja Labs",
	}), http.StatusCreated).decode(t, &session)

	if session.Token == "" || session.Organization.ID == "" {
		t.Fatal("registration did not return a session and an organization")
	}
	if session.Organization.Role != "owner" {
		t.Fatalf("role = %q, want owner", session.Organization.Role)
	}
	env.token = session.Token

	var project struct {
		ID         string
		TrackingID string `json:"tracking_id"`
		Timezone   string
		Snippet    struct {
			HTML       string
			ScriptURL  string `json:"script_url"`
			CollectURL string `json:"collect_url"`
		}
	}
	env.mustStatus(env.do(http.MethodPost, "/v1/projects", map[string]any{
		"organization_id": session.Organization.ID,
		"name":            "My Portfolio",
		"timezone":        "Africa/Lagos",
	}), http.StatusCreated).decode(t, &project)

	if !strings.HasPrefix(project.TrackingID, "prj_") {
		t.Fatalf("tracking id = %q", project.TrackingID)
	}
	if !strings.Contains(project.Snippet.HTML, project.TrackingID) {
		t.Fatalf("snippet does not carry the tracking id: %s", project.Snippet.HTML)
	}

	env.mustStatus(env.do(http.MethodPost, "/v1/projects/"+project.ID+"/domains", map[string]any{
		"domain": "https://www.myapp.com/",
	}), http.StatusCreated)

	var imported struct {
		ID       string
		Status   string
		Provider string
		Progress struct {
			Percent int
			Stage   string
		}
	}
	upload := env.mustStatus(env.uploadCSV("/v1/projects/"+project.ID+"/imports/csv", "history.csv", historyCSV),
		http.StatusAccepted)
	upload.decode(t, &imported)

	if imported.Status != "pending" {
		t.Fatalf("status = %q, want pending; the API must not import inline", imported.Status)
	}

	var uploadMeta struct {
		Report struct {
			RowsAccepted int    `json:"rows_accepted"`
			RowsRejected int    `json:"rows_rejected"`
			Dimension    string `json:"dimension"`
		}
		ProgressStream string `json:"progress_stream"`
	}
	upload.decodeMeta(t, &uploadMeta)
	if uploadMeta.Report.RowsAccepted != 4 || uploadMeta.Report.RowsRejected != 0 {
		t.Fatalf("report = %+v", uploadMeta.Report)
	}

	env.queue.drain(t, env.ctx)

	var completed struct {
		Status         string
		Reconciliation struct {
			Matched bool
			Summary string
		}
		Progress struct{ Percent int }
	}
	env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+project.ID+"/imports/"+imported.ID, nil),
		http.StatusOK).decode(t, &completed)

	if completed.Status != "completed" {
		t.Fatalf("import status = %q", completed.Status)
	}
	if !completed.Reconciliation.Matched {
		t.Fatalf("reconciliation did not match: %s", completed.Reconciliation.Summary)
	}
	if completed.Progress.Percent != 100 {
		t.Fatalf("progress = %d%%", completed.Progress.Percent)
	}

	overview := env.analyticsOverview(t, project.ID, "2026-08-01", "2026-08-31")
	if overview.Sources.Imported.PageViews.Value != 2540 {
		t.Fatalf("imported page views = %d, want 2540", overview.Sources.Imported.PageViews.Value)
	}
	if overview.Sources.Tracked.PageViews.Value != 0 {
		t.Fatalf("tracked page views = %d before any event", overview.Sources.Tracked.PageViews.Value)
	}

	var tracking struct {
		Status       string
		FirstEventAt *time.Time `json:"first_event_at"`
	}
	env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+project.ID+"/tracking", nil),
		http.StatusOK).decode(t, &tracking)
	if tracking.Status != "waiting" {
		t.Fatalf("tracking status = %q, want waiting", tracking.Status)
	}

	var migration struct {
		ID     string
		Status string
	}
	env.mustStatus(env.do(http.MethodPost, "/v1/projects/"+project.ID+"/migrations", map[string]any{
		"source_provider":      "manual",
		"destination_provider": "brimble",
	}), http.StatusCreated).decode(t, &migration)

	if migration.Status != "planning" {
		t.Fatalf("migration status = %q", migration.Status)
	}

	for i := 0; i < 3; i++ {
		env.mustStatus(env.collect(map[string]any{
			"project_id": project.TrackingID,
			"type":       "page_view",
			"url":        "https://myapp.com/pricing",
			"referrer":   "https://www.google.com/",
			"event_id":   "event-" + string(rune('a'+i)),
		}), http.StatusAccepted)
	}
	env.queue.drain(t, env.ctx)

	env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+project.ID+"/tracking", nil),
		http.StatusOK).decode(t, &tracking)
	if tracking.Status != "active" || tracking.FirstEventAt == nil {
		t.Fatalf("tracking = %+v, want active with a first event", tracking)
	}

	var domains []struct {
		Domain   string
		Verified bool
	}
	env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+project.ID+"/domains", nil),
		http.StatusOK).decode(t, &domains)
	if len(domains) != 1 || !domains[0].Verified {
		t.Fatalf("domain verification = %+v", domains)
	}

	// The range bound must be the project-local date, or events collected near
	// UTC midnight fall on the day after it.
	projectTZ, tzErr := time.LoadLocation("Africa/Lagos")
	if tzErr != nil {
		t.Fatalf("load project timezone: %v", tzErr)
	}
	today := time.Now().In(projectTZ).Format("2006-01-02")
	overview = env.analyticsOverview(t, project.ID, "2026-08-01", today)
	if overview.Sources.Tracked.PageViews.Value != 3 {
		t.Fatalf("tracked page views = %d, want 3", overview.Sources.Tracked.PageViews.Value)
	}
	if overview.Metrics.PageViews.Value != 2543 {
		t.Fatalf("total page views = %d, want 2543", overview.Metrics.PageViews.Value)
	}
	if overview.Sources.Tracked.UniqueVisitors.Quality != "exact" {
		t.Fatalf("tracked visitor quality = %q, want exact", overview.Sources.Tracked.UniqueVisitors.Quality)
	}

	env.mustStatus(env.do(http.MethodPost,
		"/v1/projects/"+project.ID+"/migrations/"+migration.ID+"/verify-tracking", nil), http.StatusOK)

	env.mustStatus(env.do(http.MethodPatch, "/v1/projects/"+project.ID+"/migrations/"+migration.ID,
		map[string]any{
			"status":       "completed",
			"migration_at": "2026-08-03T00:00:00Z",
		}), http.StatusOK).decode(t, &migration)

	if migration.Status != "completed" {
		t.Fatalf("migration status = %q, want completed", migration.Status)
	}

	var report struct {
		HistoryImported     bool   `json:"history_imported"`
		ImportedPageViews   int64  `json:"imported_page_views"`
		TrackedPageViews    int64  `json:"tracked_page_views"`
		AnalyticsContinuity bool   `json:"analytics_continuity"`
		TrackingStatus      string `json:"tracking_status"`
		Warnings            []string
		Gap                 *struct {
			From string
			To   string
			Days int
		}
	}
	env.mustStatus(env.do(http.MethodGet,
		"/v1/projects/"+project.ID+"/migrations/"+migration.ID+"/report", nil), http.StatusOK).decode(t, &report)

	if !report.HistoryImported || !report.AnalyticsContinuity {
		t.Fatalf("report = %+v", report)
	}
	if report.ImportedPageViews != 2540 || report.TrackedPageViews != 3 {
		t.Fatalf("report totals = %d imported, %d tracked", report.ImportedPageViews, report.TrackedPageViews)
	}

	if report.Gap == nil || report.Gap.Days < 1 {
		t.Fatalf("the gap between history and tracking was not reported: %+v", report.Gap)
	}

	var series struct {
		MigrationAt *time.Time `json:"migration_at"`
		Points      []struct {
			Date     string
			Imported struct {
				PageViews struct{ Value int64 } `json:"page_views"`
			}
			Tracked struct {
				PageViews struct{ Value int64 } `json:"page_views"`
			}
		}
	}
	env.mustStatus(env.do(http.MethodGet,
		"/v1/projects/"+project.ID+"/analytics/timeseries?from=2026-08-01&to="+today, nil),
		http.StatusOK).decode(t, &series)

	if series.MigrationAt == nil {
		t.Fatal("the timeseries does not carry the migration boundary")
	}
	if len(series.Points) < 3 {
		t.Fatalf("points = %d, want the imported days plus the tracked day", len(series.Points))
	}

	var export struct {
		ID     string
		Status string
	}
	env.mustStatus(env.do(http.MethodPost, "/v1/projects/"+project.ID+"/exports", map[string]any{
		"format":    "csv",
		"dataset":   "daily",
		"date_from": "2026-08-01",
		"date_to":   today,
		"metrics":   []string{"page_views", "unique_visitors", "sessions"},
	}), http.StatusAccepted).decode(t, &export)

	if export.Status != "pending" {
		t.Fatalf("export status = %q, want pending", export.Status)
	}
	env.queue.drain(t, env.ctx)

	env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+project.ID+"/exports/"+export.ID, nil),
		http.StatusOK).decode(t, &export)
	if export.Status != "completed" {
		t.Fatalf("export status = %q", export.Status)
	}

	download := env.mustStatus(env.do(http.MethodGet,
		"/v1/projects/"+project.ID+"/exports/"+export.ID+"/download", nil), http.StatusOK)
	body := string(download.Raw)

	if !strings.HasPrefix(body, "date,data_origin,page_views,unique_visitors,sessions,quality") {
		t.Fatalf("export header = %q", strings.SplitN(body, "\n", 2)[0])
	}
	if !strings.Contains(body, ",imported,") || !strings.Contains(body, ",tracked,") {
		t.Fatal("the export does not distinguish imported history from tracked traffic")
	}

	var entries []struct {
		Action       string
		ResourceType string `json:"resource_type"`
	}
	env.mustStatus(env.do(http.MethodGet,
		"/v1/organizations/"+session.Organization.ID+"/audit-logs?limit=100", nil),
		http.StatusOK).decode(t, &entries)

	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		seen[entry.Action] = true
	}
	for _, action := range []string{
		"user.registered", "organization.created", "project.created", "project.domain_added",
		"import.started", "import.completed", "migration.created", "migration.completed",
		"export.created", "export.completed",
	} {
		if !seen[action] {
			t.Errorf("audit trail is missing %q", action)
		}
	}

	var usage struct {
		Total struct {
			EventsReceived int64 `json:"events_received"`
			EventsStored   int64 `json:"events_stored"`
			ImportsStarted int64 `json:"imports_started"`
			ExportsCreated int64 `json:"exports_created"`
		}
	}
	env.mustStatus(env.do(http.MethodGet,
		"/v1/organizations/"+session.Organization.ID+"/usage?from=2026-01-01&to="+today, nil),
		http.StatusOK).decode(t, &usage)

	if usage.Total.EventsStored != 3 || usage.Total.ImportsStarted != 1 || usage.Total.ExportsCreated != 1 {
		t.Fatalf("usage = %+v", usage.Total)
	}
}

type overviewResponse struct {
	Period struct {
		From, To, Timezone string
	}
	Metrics originMetrics
	Sources struct {
		Imported originMetrics
		Tracked  originMetrics
	}
}

type originMetrics struct {
	PageViews      metricValue `json:"page_views"`
	UniqueVisitors metricValue `json:"unique_visitors"`
	Sessions       metricValue `json:"sessions"`
}

type metricValue struct {
	Value   int64
	Quality string
}

func (e *env) analyticsOverview(t *testing.T, projectID, from, to string) overviewResponse {
	t.Helper()

	var out overviewResponse
	e.mustStatus(e.do(http.MethodGet,
		"/v1/projects/"+projectID+"/analytics/overview?from="+from+"&to="+to, nil),
		http.StatusOK).decode(t, &out)
	return out
}

func (e *env) collect(event map[string]any) response {
	e.t.Helper()

	saved := e.token
	e.token = ""
	defer func() { e.token = saved }()

	return e.do(http.MethodPost, "/v1/collect", event, map[string]string{"User-Agent": browserUA})
}
