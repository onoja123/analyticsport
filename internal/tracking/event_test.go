package tracking

import (
	"strings"
	"testing"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
)

var referenceNow = time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC)

func TestNormalizeAcceptsValidEvents(t *testing.T) {
	tests := []struct {
		name         string
		event        IncomingEvent
		wantPath     string
		wantHost     string
		wantReferrer string
		wantSource   string
	}{
		{
			name:     "url supplies path and hostname",
			event:    IncomingEvent{Type: "page_view", URL: "https://example.com/pricing"},
			wantPath: "/pricing", wantHost: "example.com",
		},
		{
			name:     "query and fragment are stripped from the path",
			event:    IncomingEvent{Type: "page_view", URL: "https://example.com/docs?page=2#intro"},
			wantPath: "/docs", wantHost: "example.com",
		},
		{
			name:     "trailing slash is normalised away",
			event:    IncomingEvent{Type: "page_view", URL: "https://example.com/pricing/"},
			wantPath: "/pricing", wantHost: "example.com",
		},
		{
			name:     "root keeps its slash",
			event:    IncomingEvent{Type: "page_view", URL: "https://example.com/"},
			wantPath: "/", wantHost: "example.com",
		},
		{
			name:     "path is used when no url is supplied",
			event:    IncomingEvent{Type: "page_view", Path: "pricing"},
			wantPath: "/pricing",
		},
		{
			name:     "referrer host drops www",
			event:    IncomingEvent{Type: "page_view", URL: "https://example.com/", Referrer: "https://www.google.com/search?q=x"},
			wantPath: "/", wantHost: "example.com", wantReferrer: "google.com",
		},
		{
			name:     "utm parameters come from the url",
			event:    IncomingEvent{Type: "page_view", URL: "https://example.com/?utm_source=twitter&utm_medium=social"},
			wantPath: "/", wantHost: "example.com", wantSource: "twitter",
		},
		{
			name:     "hostname is lowercased",
			event:    IncomingEvent{Type: "page_view", URL: "https://EXAMPLE.COM/Pricing"},
			wantPath: "/Pricing", wantHost: "example.com",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalize(tc.event, referenceNow)
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			if got.Path != tc.wantPath {
				t.Errorf("path = %q, want %q", got.Path, tc.wantPath)
			}
			if tc.wantHost != "" && got.Hostname != tc.wantHost {
				t.Errorf("hostname = %q, want %q", got.Hostname, tc.wantHost)
			}
			if tc.wantReferrer != "" && got.ReferrerHost != tc.wantReferrer {
				t.Errorf("referrer host = %q, want %q", got.ReferrerHost, tc.wantReferrer)
			}
			if tc.wantSource != "" && got.Source != tc.wantSource {
				t.Errorf("utm source = %q, want %q", got.Source, tc.wantSource)
			}
		})
	}
}

func TestNormalizePrefersURLOverPath(t *testing.T) {
	got, err := normalize(IncomingEvent{
		Type: "page_view",
		URL:  "https://example.com/real",
		Path: "/spoofed",
	}, referenceNow)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.Path != "/real" {
		t.Fatalf("path = %q, want %q", got.Path, "/real")
	}
}

func TestNormalizeRejectsInvalidEvents(t *testing.T) {
	tests := []struct {
		name  string
		event IncomingEvent
	}{
		{"unknown type", IncomingEvent{Type: "conversion", URL: "https://example.com/"}},
		{"empty type", IncomingEvent{URL: "https://example.com/"}},
		{"custom without name", IncomingEvent{Type: "custom", URL: "https://example.com/"}},
		{"no path or url", IncomingEvent{Type: "page_view"}},
		{"relative url", IncomingEvent{Type: "page_view", URL: "/pricing"}},
		{"javascript scheme", IncomingEvent{Type: "page_view", URL: "javascript:alert(1)"}},
		{"data scheme", IncomingEvent{Type: "page_view", URL: "data:text/html,x"}},
		{"bad timestamp", IncomingEvent{Type: "page_view", URL: "https://example.com/", Timestamp: "yesterday"}},
		{"oversized path", IncomingEvent{Type: "page_view", Path: "/" + strings.Repeat("a", MaxPathLength+1)}},
		{"oversized url", IncomingEvent{Type: "page_view", URL: "https://example.com/" + strings.Repeat("a", MaxURLLength)}},
		{"oversized name", IncomingEvent{Type: "custom", URL: "https://example.com/", Name: strings.Repeat("n", MaxNameLength+1)}},
		{"oversized identifier", IncomingEvent{Type: "page_view", URL: "https://example.com/", VisitorID: strings.Repeat("v", MaxIdentifierLen+1)}},
		{"negative screen", IncomingEvent{Type: "page_view", URL: "https://example.com/", Screen: &Screen{Width: -1}}},
		{"absurd screen", IncomingEvent{Type: "page_view", URL: "https://example.com/", Screen: &Screen{Width: MaxScreenDimension + 1}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := normalize(tc.event, referenceNow); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestNormalizeReplacesImplausibleTimestamps(t *testing.T) {
	tests := []struct {
		name         string
		timestamp    string
		wantAdjusted bool
	}{
		{"within tolerance", referenceNow.Add(-time.Hour).Format(time.RFC3339), false},
		{"far in the past", referenceNow.AddDate(-1, 0, 0).Format(time.RFC3339), true},
		{"far in the future", referenceNow.AddDate(0, 0, 30).Format(time.RFC3339), true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalize(IncomingEvent{
				Type: "page_view", URL: "https://example.com/", Timestamp: tc.timestamp,
			}, referenceNow)
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			if got.ClockAdjusted != tc.wantAdjusted {
				t.Fatalf("clock adjusted = %v, want %v", got.ClockAdjusted, tc.wantAdjusted)
			}
			if tc.wantAdjusted && !got.OccurredAt.Equal(referenceNow) {
				t.Fatalf("timestamp = %v, want server time %v", got.OccurredAt, referenceNow)
			}
		})
	}
}

func TestValidateMetadata(t *testing.T) {
	tests := []struct {
		name     string
		metadata map[string]any
		wantErr  bool
	}{
		{"nil", nil, false},
		{"scalars", map[string]any{"plan": "pro", "count": 3.0, "trial": true, "note": nil}, false},
		{"too many entries", tooManyEntries(), true},
		{"oversized key", map[string]any{strings.Repeat("k", MaxMetadataKeyLen+1): "v"}, true},
		{"oversized value", map[string]any{"k": strings.Repeat("v", MaxMetadataValLen+1)}, true},
		{"nested object", map[string]any{"k": map[string]any{"nested": true}}, true},
		{"array", map[string]any{"k": []any{1, 2}}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateMetadata(tc.metadata)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error = %v", err, tc.wantErr)
			}
		})
	}
}

func tooManyEntries() map[string]any {
	out := make(map[string]any, MaxMetadataEntries+1)
	for i := 0; i <= MaxMetadataEntries; i++ {
		out[string(rune('a'+i%26))+strings.Repeat("x", i)] = "v"
	}
	return out
}

func TestNormalizePathEdgeCases(t *testing.T) {
	tests := []struct{ input, want string }{
		{"", ""},
		{"/", "/"},
		{"//", "/"},
		{"pricing", "/pricing"},
		{"/pricing/", "/pricing"},
		{"/a/b/c/", "/a/b/c"},
		{"/search?q=1", "/search"},
		{"/page#top", "/page"},
	}

	for _, tc := range tests {
		if got := normalizePath(tc.input); got != tc.want {
			t.Errorf("normalizePath(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestCheckDomain(t *testing.T) {
	allowed := []string{"example.com", "iamthecode.xyz"}

	tests := []struct {
		name     string
		hostname string
		enforce  bool
		wantErr  bool
	}{
		{"enforcement off accepts anything", "evil.test", false, false},
		{"exact match", "example.com", true, false},
		{"www is stripped before comparison", "www.example.com", true, false},
		{"subdomain is allowed", "app.example.com", true, false},
		{"unrelated domain is rejected", "evil.test", true, true},
		{"suffix collision is rejected", "notexample.com", true, true},
		{"empty hostname is accepted", "", true, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkDomain(tc.hostname, allowed, tc.enforce)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error = %v", err, tc.wantErr)
			}
		})
	}
}

func TestEventTypeParsing(t *testing.T) {
	if _, err := analytics.ParseEventType("page_view"); err != nil {
		t.Fatalf("page_view rejected: %v", err)
	}
	if _, err := analytics.ParseEventType("purchase"); err == nil {
		t.Fatal("an unsupported event type was accepted")
	}
}
