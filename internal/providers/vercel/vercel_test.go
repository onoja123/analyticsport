package vercel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/pkg/httpclient"
)

func newAdapter(t *testing.T, handler http.Handler) (*Adapter, *providers.Connection) {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	adapter := New(Options{
		BaseURL: server.URL,
		HTTP: httpclient.New(
			httpclient.WithRetryPolicy(httpclient.RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}),
			httpclient.WithSleeper(func(context.Context, time.Duration) error { return nil }),
		),
	})
	return adapter, &providers.Connection{
		Provider:    providers.NameVercel,
		AccessToken: "test-token",
		Metadata:    map[string]string{},
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, payload any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Fatalf("write response: %v", err)
	}
}

func TestCapabilitiesReportSessionsAsUnsupported(t *testing.T) {
	adapter := New(Options{BaseURL: "https://api.vercel.com"})
	capabilities := adapter.Capabilities()

	if !capabilities.Supports(analytics.MetricPageViews) || !capabilities.Supports(analytics.MetricUniqueVisitors) {
		t.Fatal("page views and visitors should be supported")
	}

	if capabilities.Supports(analytics.MetricSessions) {
		t.Fatal("sessions must be reported as unsupported")
	}
	if len(capabilities.Limitations) == 0 {
		t.Fatal("the adapter must document its limitations")
	}
}

func TestConnectValidatesTheToken(t *testing.T) {
	adapter, _ := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != pathUser {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer pat-123" {
			t.Errorf("authorization = %q", got)
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"user": map[string]any{"id": "usr_1", "username": "godwin", "email": "godwin@example.com"},
		})
	}))

	conn, err := adapter.Connect(context.Background(), providers.ConnectConfig{Token: "pat-123"})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if conn.AccountIdentifier != "godwin" {
		t.Fatalf("account = %q, want godwin", conn.AccountIdentifier)
	}
}

func TestConnectPropagatesTheTeamID(t *testing.T) {
	var seenTeam string
	adapter, _ := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTeam = r.URL.Query().Get("teamId")
		writeJSON(t, w, http.StatusOK, map[string]any{"user": map[string]any{"username": "team-user"}})
	}))

	conn, err := adapter.Connect(context.Background(), providers.ConnectConfig{
		Token:    "pat-123",
		Metadata: map[string]string{"team_id": "team_1234567890"},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if seenTeam != "team_1234567890" {
		t.Fatalf("teamId query = %q", seenTeam)
	}
	if conn.Meta(metaTeamID) != "team_1234567890" {
		t.Fatalf("team id was not stored on the connection")
	}
}

func TestConnectRequiresACredential(t *testing.T) {
	adapter := New(Options{BaseURL: "https://api.vercel.com"})
	_, err := adapter.Connect(context.Background(), providers.ConnectConfig{})
	if providers.Kind(err) != providers.KindAuthentication {
		t.Fatalf("error kind = %v, want authentication_error", providers.Kind(err))
	}
}

func TestListProjectsFollowsPagination(t *testing.T) {
	var calls atomic.Int32
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			writeJSON(t, w, http.StatusOK, map[string]any{
				"projects": []map[string]any{
					{"id": "prj_1", "name": "first", "targets": map[string]any{
						"production": map[string]any{"alias": []string{"first.example.com"}}}},
				},
				"pagination": map[string]any{"next": 1700000000000},
			})
		default:
			if r.URL.Query().Get("until") != "1700000000000" {
				t.Errorf("until = %q, want the cursor from the first page", r.URL.Query().Get("until"))
			}
			writeJSON(t, w, http.StatusOK, map[string]any{
				"projects":   []map[string]any{{"id": "prj_2", "name": "second"}},
				"pagination": map[string]any{"next": nil},
			})
		}
	}))

	projects, err := adapter.ListProjects(context.Background(), conn)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	if len(projects) != 2 {
		t.Fatalf("projects = %d, want 2 across both pages", len(projects))
	}
	if projects[0].URL != "https://first.example.com" {
		t.Fatalf("url = %q, want the production alias", projects[0].URL)
	}
}

func dailyTotals(days []string, views, visitors int) map[string]any {
	rows := make([]map[string]any, 0, len(days))
	for _, day := range days {
		rows = append(rows, map[string]any{
			"timestamp": day + "T00:00:00.000Z",
			"pageviews": views,
			"visitors":  visitors,
		})
	}
	return map[string]any{"version": 1, "data": rows}
}

func TestGetAnalyticsNormalizesDailyTotals(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("by") != "day" {
			t.Errorf("by = %q, want day", query.Get("by"))
		}
		if query.Get("projectId") != "prj_1" {
			t.Errorf("projectId = %q", query.Get("projectId"))
		}
		writeJSON(t, w, http.StatusOK, dailyTotals([]string{"2026-01-01", "2026-01-02"}, 220, 180))
	}))

	page, err := adapter.GetAnalytics(context.Background(), conn,
		providers.RemoteProject{ID: "prj_1"},
		providers.AnalyticsQuery{
			StartDate:  mustDate(t, "2026-01-01"),
			EndDate:    mustDate(t, "2026-01-02"),
			Dimensions: []analytics.Dimension{analytics.DimensionTotal},
		})
	if err != nil {
		t.Fatalf("get analytics: %v", err)
	}

	if len(page.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(page.Rows))
	}
	row := page.Rows[0]
	if row.Dimension != analytics.DimensionTotal {
		t.Fatalf("dimension = %q, want total", row.Dimension)
	}
	if row.PageViews != 220 || row.UniqueVisitors != 180 {
		t.Fatalf("metrics = %+v", row)
	}

	if row.SessionsSupported {
		t.Fatal("sessions were marked supported")
	}
	if analytics.FormatDate(row.Date) != "2026-01-01" {
		t.Fatalf("date = %s", analytics.FormatDate(row.Date))
	}
	if page.HasMore {
		t.Fatal("a totals-only query should finish in one page")
	}
}

func TestGetAnalyticsWalksDaysAndDimensions(t *testing.T) {
	var requests []url.Values
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Query())
		if r.URL.Query().Get("by") == "day" {
			writeJSON(t, w, http.StatusOK, dailyTotals([]string{"2026-01-01", "2026-01-02"}, 10, 8))
			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"version": 1, "data": []map[string]any{
			{r.URL.Query().Get("by"): "value-a", "pageviews": 5, "visitors": 4},
		}})
	}))

	query := providers.AnalyticsQuery{
		StartDate: mustDate(t, "2026-01-01"),
		EndDate:   mustDate(t, "2026-01-02"),
		Dimensions: []analytics.Dimension{
			analytics.DimensionTotal, analytics.DimensionPath, analytics.DimensionCountry,
		},
	}

	var (
		rows   []providers.Row
		cursor string
		pages  int
	)
	for {
		query.Cursor = cursor
		page, err := adapter.GetAnalytics(context.Background(), conn, providers.RemoteProject{ID: "prj_1"}, query)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		rows = append(rows, page.Rows...)
		pages++
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
		if pages > 20 {
			t.Fatal("pagination did not terminate")
		}
	}

	if len(requests) != 5 {
		t.Fatalf("requests = %d, want 5", len(requests))
	}
	if len(rows) != 6 {
		t.Fatalf("rows = %d, want 2 totals plus 4 dimension rows", len(rows))
	}

	counts := map[analytics.Dimension]int{}
	for _, row := range rows {
		counts[row.Dimension]++
	}
	if counts[analytics.DimensionTotal] != 2 || counts[analytics.DimensionPath] != 2 || counts[analytics.DimensionCountry] != 2 {
		t.Fatalf("dimension counts = %v", counts)
	}
}

func TestGetAnalyticsMarksTruncatedBreakdownsPartial(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"version": 1, "data": []map[string]any{
			{"requestPath": "/", "pageviews": 100, "visitors": 80},
			{"requestPath": othersBucket, "pageviews": 40, "visitors": 30},
		}})
	}))

	page, err := adapter.GetAnalytics(context.Background(), conn, providers.RemoteProject{ID: "prj_1"},
		providers.AnalyticsQuery{
			StartDate:  mustDate(t, "2026-01-01"),
			EndDate:    mustDate(t, "2026-01-01"),
			Dimensions: []analytics.Dimension{analytics.DimensionPath},
		})
	if err != nil {
		t.Fatalf("get analytics: %v", err)
	}

	for _, row := range page.Rows {
		if row.Quality != analytics.QualityPartial {
			t.Fatalf("quality = %q, want partial when the provider truncated", row.Quality)
		}
	}
	if len(page.Warnings) == 0 {
		t.Fatal("truncation was not reported as a warning")
	}
}

func TestGetAnalyticsRejectsUnsupportedRequests(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the provider should not have been called")
	}))

	tests := []struct {
		name  string
		query providers.AnalyticsQuery
		proj  providers.RemoteProject
	}{
		{
			name: "sessions",
			proj: providers.RemoteProject{ID: "prj_1"},
			query: providers.AnalyticsQuery{
				StartDate: mustDate(t, "2026-01-01"), EndDate: mustDate(t, "2026-01-01"),
				Metrics: []analytics.Metric{analytics.MetricSessions},
			},
		},
		{
			name: "unsupported dimension",
			proj: providers.RemoteProject{ID: "prj_1"},
			query: providers.AnalyticsQuery{
				StartDate: mustDate(t, "2026-01-01"), EndDate: mustDate(t, "2026-01-01"),
				Dimensions: []analytics.Dimension{analytics.Dimension("city")},
			},
		},
		{
			name: "reversed range",
			proj: providers.RemoteProject{ID: "prj_1"},
			query: providers.AnalyticsQuery{
				StartDate: mustDate(t, "2026-01-02"), EndDate: mustDate(t, "2026-01-01"),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := adapter.GetAnalytics(context.Background(), conn, tc.proj, tc.query); err == nil {
				t.Fatal("expected an error")
			}
		})
	}

	t.Run("missing project id", func(t *testing.T) {
		_, err := adapter.GetAnalytics(context.Background(), conn, providers.RemoteProject{},
			providers.AnalyticsQuery{StartDate: mustDate(t, "2026-01-01"), EndDate: mustDate(t, "2026-01-01")})
		if providers.Kind(err) != providers.KindInvalidProject {
			t.Fatalf("error kind = %v, want invalid_project", providers.Kind(err))
		}
	})
}

func TestErrorClassification(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantKind  providers.ErrorKind
		wantRetry bool
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":{"message":"bad token"}}`, providers.KindAuthentication, false},
		{"forbidden", http.StatusForbidden, `{"error":{"message":"no access"}}`, providers.KindPermission, false},
		{"payment required is a capability problem", http.StatusPaymentRequired, `{"error":{"message":"upgrade"}}`, providers.KindUnsupported, false},
		{"gone is a capability problem", http.StatusGone, `{}`, providers.KindUnsupported, false},
		{"not found", http.StatusNotFound, `{"error":{"message":"no project"}}`, providers.KindInvalidProject, false},
		{"bad request", http.StatusBadRequest, `{"error":{"message":"bad filter"}}`, providers.KindInvalidData, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))

			_, err := adapter.ListProjects(context.Background(), conn)
			if providers.Kind(err) != tc.wantKind {
				t.Fatalf("kind = %v, want %v (error: %v)", providers.Kind(err), tc.wantKind, err)
			}
			if providers.Retryable(err) != tc.wantRetry {
				t.Fatalf("retryable = %v, want %v", providers.Retryable(err), tc.wantRetry)
			}
		})
	}
}

func TestRateLimitIsRetriedThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"projects": []map[string]any{{"id": "prj_1", "name": "app"}},
		})
	}))

	projects, err := adapter.ListProjects(context.Background(), conn)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	if len(projects) != 1 {
		t.Fatalf("projects = %d, want 1 after the retry succeeded", len(projects))
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestServerErrorsAreRetriedAndClassified(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))

	_, err := adapter.ListProjects(context.Background(), conn)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !providers.Retryable(err) && providers.Kind(err) != providers.KindUnavailable {
		t.Fatalf("kind = %v, want a retryable unavailable error", providers.Kind(err))
	}
}

func TestMalformedResponsesAreRejected(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"not json", "<html>maintenance</html>"},
		{"truncated json", `{"projects":[{"id":`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))

			_, err := adapter.ListProjects(context.Background(), conn)
			if providers.Kind(err) != providers.KindInvalidData {
				t.Fatalf("kind = %v, want invalid_response", providers.Kind(err))
			}
		})
	}
}

func TestMalformedTimestampIsRejected(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"version": 1, "data": []map[string]any{
			{"timestamp": "not-a-timestamp", "pageviews": 10, "visitors": 5},
		}})
	}))

	_, err := adapter.GetAnalytics(context.Background(), conn, providers.RemoteProject{ID: "prj_1"},
		providers.AnalyticsQuery{
			StartDate:  mustDate(t, "2026-01-01"),
			EndDate:    mustDate(t, "2026-01-01"),
			Dimensions: []analytics.Dimension{analytics.DimensionTotal},
		})
	if providers.Kind(err) != providers.KindInvalidData {
		t.Fatalf("kind = %v, want invalid_response", providers.Kind(err))
	}
}

func TestCursorRoundTrip(t *testing.T) {
	original := cursor{Phase: phaseDimension, Date: "2026-01-01", DimensionIndex: 2}

	decoded, err := decodeCursor(original.encode())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded != original {
		t.Fatalf("round trip mismatch: %+v vs %+v", decoded, original)
	}

	if _, err := decodeCursor("!!!not-a-cursor"); err == nil {
		t.Fatal("an invalid cursor was accepted")
	}
}

func TestOAuthExchangeRequiresConfiguration(t *testing.T) {
	adapter := New(Options{BaseURL: "https://api.vercel.com"})
	_, err := adapter.Connect(context.Background(), providers.ConnectConfig{OAuthCode: "code-123"})
	if providers.Kind(err) != providers.KindUnsupported {
		t.Fatalf("kind = %v, want unsupported when OAuth is not configured", providers.Kind(err))
	}
}

func TestOAuthExchange(t *testing.T) {
	var body string
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(raw)
		body = string(raw)
		writeJSON(t, w, http.StatusOK, map[string]any{
			"access_token": "vercel-oauth-token", "team_id": "team_9",
		})
	}))
	defer tokenServer.Close()

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"user": map[string]any{"username": "godwin"}})
	}))
	defer apiServer.Close()

	adapter := New(Options{
		BaseURL:       apiServer.URL,
		OAuthTokenURL: tokenServer.URL,
		ClientID:      "client",
		ClientSecret:  "secret",
	})

	conn, err := adapter.Connect(context.Background(), providers.ConnectConfig{
		OAuthCode:   "code-123",
		RedirectURI: "https://app.example.com/callback",
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if conn.AccessToken != "vercel-oauth-token" {
		t.Fatalf("token = %q", conn.AccessToken)
	}
	if conn.Meta(metaTeamID) != "team_9" {
		t.Fatalf("team id = %q, want the one returned by the exchange", conn.Meta(metaTeamID))
	}
	if !strings.Contains(body, "client_id=client") || !strings.Contains(body, "code=code-123") {
		t.Fatalf("exchange body = %q", body)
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
