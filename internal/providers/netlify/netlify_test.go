package netlify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	return New(Options{BaseURL: server.URL, HTTP: fastClient()}), &providers.Connection{
		Provider: providers.NameNetlify, AccessToken: "netlify-pat",
	}
}

func TestHistoricalImportIsUnsupported(t *testing.T) {
	adapter := New(Options{BaseURL: "https://api.netlify.com"})

	capabilities := adapter.Capabilities()
	if capabilities.HistoricalImport || capabilities.Source {
		t.Fatal("netlify must not advertise historical import")
	}
	if !capabilities.Destination {
		t.Fatal("netlify must be usable as a destination")
	}

	_, err := adapter.GetAnalytics(context.Background(), nil, providers.RemoteProject{ID: "site"},
		providers.AnalyticsQuery{})
	if providers.Kind(err) != providers.KindUnsupported {
		t.Fatalf("kind = %v, want unsupported", providers.Kind(err))
	}

	for _, metric := range analytics.AllMetrics() {
		if adapter.Supports(metric) {
			t.Errorf("metric %q must not be reported as supported", metric)
		}
	}
}

func TestListProjectsPagesThroughSites(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got == "" {
			t.Error("netlify requires callers to identify themselves with a User-Agent")
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))

		var sites []map[string]any
		if page == 1 {
			for i := 0; i < sitesPageSize; i++ {
				sites = append(sites, map[string]any{
					"id": "site-" + strconv.Itoa(i), "name": "site" + strconv.Itoa(i),
					"url": "https://site.example.com",
				})
			}
		} else {
			sites = []map[string]any{{
				"id": "last", "name": "last-site",
				"url": "https://last.example.com", "custom_domain": "www.example.com",
			}}
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(sites); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}))

	projects, err := adapter.ListProjects(context.Background(), conn)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	if len(projects) != sitesPageSize+1 {
		t.Fatalf("projects = %d, want %d", len(projects), sitesPageSize+1)
	}

	last := projects[len(projects)-1]
	if len(last.Domains) != 1 || last.Domains[0] != "www.example.com" {
		t.Fatalf("custom domain was not carried through: %+v", last)
	}
}

func TestConnectRequiresACredential(t *testing.T) {
	adapter := New(Options{BaseURL: "https://api.netlify.com"})
	if _, err := adapter.Connect(context.Background(), providers.ConnectConfig{}); providers.Kind(err) != providers.KindAuthentication {
		t.Fatalf("kind = %v, want authentication_error", providers.Kind(err))
	}
}

func TestConnectIdentifiesTheAccount(t *testing.T) {
	adapter, _ := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"u1","slug":"godwin","email":"godwin@example.com"}`))
	}))

	conn, err := adapter.Connect(context.Background(), providers.ConnectConfig{Token: "netlify-pat"})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if conn.AccountIdentifier != "godwin" {
		t.Fatalf("account = %q", conn.AccountIdentifier)
	}
}

func TestRateLimitIsClassified(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "500")
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))

	_, err := adapter.ListProjects(context.Background(), conn)
	if providers.Kind(err) != providers.KindRateLimit {
		t.Fatalf("kind = %v, want rate_limit", providers.Kind(err))
	}
	if !providers.Retryable(err) {
		t.Fatal("a rate limit should be retryable")
	}
}

func fastClient() *httpclient.Client {
	return httpclient.New(
		httpclient.WithRetryPolicy(httpclient.RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}),
		httpclient.WithSleeper(func(context.Context, time.Duration) error { return nil }),
	)
}
