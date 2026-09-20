package pxxl

import (
	"context"
	"net/http"
	"net/http/httptest"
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
		Provider: providers.NamePxxl, AccessToken: "pxxl-key",
	}
}

func TestHistoricalImportIsUnsupported(t *testing.T) {
	adapter := New(Options{BaseURL: "https://gateway.pxxl.dev/api/v3"})

	capabilities := adapter.Capabilities()
	if capabilities.HistoricalImport || capabilities.Source {
		t.Fatal("pxxl must not advertise historical import")
	}
	if !capabilities.Destination {
		t.Fatal("pxxl must be usable as a destination")
	}

	_, err := adapter.GetAnalytics(context.Background(), nil, providers.RemoteProject{ID: "p"},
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

func TestDecodeProjectsAcceptsBothEnvelopes(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int
	}{
		{"bare array", `[{"id":"p1","name":"one"},{"id":"p2","name":"two"}]`, 2},
		{"data envelope", `{"data":[{"id":"p1","name":"one"}]}`, 1},
		{"projects envelope", `{"projects":[{"id":"p1","name":"one"}]}`, 1},
		{"empty array", `[]`, 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			records, err := decodeProjects([]byte(tc.body))
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(records) != tc.want {
				t.Fatalf("records = %d, want %d", len(records), tc.want)
			}
		})
	}
}

func TestDecodeProjectsRejectsUnknownShapes(t *testing.T) {
	for _, body := range []string{`{"items":[{"id":"p1"}]}`, `<html>`, `{"data":{"id":"p1"}}`} {
		if _, err := decodeProjects([]byte(body)); err == nil {
			t.Errorf("an unrecognised body was accepted: %s", body)
		}
	}
}

func TestListProjectsNormalizesRecords(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != pathProjects {
			t.Errorf("path = %q, want %q", r.URL.Path, pathProjects)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer pxxl-key" {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"uuid":"p1","slug":"my-app","url":"https://my-app.pxxl.app","domain":"myapp.com"},
			{"name":"no-identifier"}
		]}`))
	}))

	projects, err := adapter.ListProjects(context.Background(), conn)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}

	if len(projects) != 1 {
		t.Fatalf("projects = %d, want 1", len(projects))
	}
	if projects[0].ID != "p1" || projects[0].Name != "my-app" {
		t.Fatalf("project = %+v", projects[0])
	}
	if len(projects[0].Domains) != 1 || projects[0].Domains[0] != "myapp.com" {
		t.Fatalf("domains = %v", projects[0].Domains)
	}
}

func TestConnectRequiresAnAPIKey(t *testing.T) {
	adapter := New(Options{BaseURL: "https://gateway.pxxl.dev/api/v3"})
	if _, err := adapter.Connect(context.Background(), providers.ConnectConfig{}); providers.Kind(err) != providers.KindAuthentication {
		t.Fatalf("kind = %v, want authentication_error", providers.Kind(err))
	}
}

func TestConnectValidatesTheKey(t *testing.T) {
	adapter, _ := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"invalid key"}`))
	}))

	if _, err := adapter.Connect(context.Background(), providers.ConnectConfig{Token: "bad"}); providers.Kind(err) != providers.KindAuthentication {
		t.Fatalf("kind = %v, want authentication_error", providers.Kind(err))
	}
}

func TestRateLimitIsRetryable(t *testing.T) {
	adapter, conn := newAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))

	_, err := adapter.ListProjects(context.Background(), conn)
	if !providers.Retryable(err) {
		t.Fatalf("a 429 was not retryable: %v", err)
	}
}

func fastClient() *httpclient.Client {
	return httpclient.New(
		httpclient.WithRetryPolicy(httpclient.RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}),
		httpclient.WithSleeper(func(context.Context, time.Duration) error { return nil }),
	)
}
