package analytics

import (
	"testing"
	"time"
)

func mustDate(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := ParseDate(value)
	if err != nil {
		t.Fatalf("parse date %q: %v", value, err)
	}
	return parsed
}

func TestNewDateRange(t *testing.T) {
	lagos, err := time.LoadLocation("Africa/Lagos")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}

	now := time.Date(2026, 8, 20, 23, 30, 0, 0, time.UTC)

	tests := []struct {
		name     string
		from, to string
		loc      *time.Location
		wantFrom string
		wantTo   string
		wantErr  bool
	}{
		{name: "defaults to the last 30 days", loc: time.UTC, wantFrom: "2026-07-22", wantTo: "2026-08-20"},
		{name: "defaults use the project timezone", loc: lagos, wantFrom: "2026-07-23", wantTo: "2026-08-21"},
		{name: "explicit range", from: "2026-01-01", to: "2026-01-31", loc: time.UTC,
			wantFrom: "2026-01-01", wantTo: "2026-01-31"},
		{name: "only to", to: "2026-03-30", loc: time.UTC, wantFrom: "2026-03-01", wantTo: "2026-03-30"},
		{name: "single day", from: "2026-05-05", to: "2026-05-05", loc: time.UTC,
			wantFrom: "2026-05-05", wantTo: "2026-05-05"},
		{name: "reversed", from: "2026-05-05", to: "2026-05-01", loc: time.UTC, wantErr: true},
		{name: "malformed", from: "05/05/2026", loc: time.UTC, wantErr: true},
		{name: "too wide", from: "2000-01-01", to: "2026-01-01", loc: time.UTC, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewDateRange(tc.from, tc.to, tc.loc, now)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := FormatDate(r.From); got != tc.wantFrom {
				t.Errorf("from = %s, want %s", got, tc.wantFrom)
			}
			if got := FormatDate(r.To); got != tc.wantTo {
				t.Errorf("to = %s, want %s", got, tc.wantTo)
			}
		})
	}
}

func TestDateRangeDays(t *testing.T) {
	tests := []struct {
		from, to string
		want     int
		single   bool
	}{
		{"2026-01-01", "2026-01-01", 1, true},
		{"2026-01-01", "2026-01-02", 2, false},
		{"2026-01-01", "2026-01-31", 31, false},
		{"2026-02-01", "2026-03-01", 29, false},
		{"2025-01-01", "2026-01-01", 366, false},
	}

	for _, tc := range tests {
		t.Run(tc.from+"_"+tc.to, func(t *testing.T) {
			r := DateRange{From: mustDate(t, tc.from), To: mustDate(t, tc.to)}
			if got := r.Days(); got != tc.want {
				t.Errorf("days = %d, want %d", got, tc.want)
			}
			if got := r.IsSingleDay(); got != tc.single {
				t.Errorf("single day = %v, want %v", got, tc.single)
			}
		})
	}
}

func TestDateRangeDaysAcrossDST(t *testing.T) {
	r := DateRange{From: mustDate(t, "2026-03-01"), To: mustDate(t, "2026-04-01")}
	if got := r.Days(); got != 32 {
		t.Fatalf("days = %d, want 32", got)
	}
}

func TestWorstQuality(t *testing.T) {
	tests := []struct {
		name  string
		input []Quality
		want  Quality
	}{
		{"empty", nil, QualityExact},
		{"all exact", []Quality{QualityExact, QualityExact}, QualityExact},
		{"exact and estimated", []Quality{QualityExact, QualityEstimated}, QualityEstimated},
		{"estimated and partial", []Quality{QualityEstimated, QualityPartial}, QualityPartial},
		{"partial and unsupported", []Quality{QualityPartial, QualityUnsupported}, QualityUnsupported},
		{"blank values ignored", []Quality{"", QualityEstimated, ""}, QualityEstimated},
		{"order does not matter", []Quality{QualityUnsupported, QualityExact}, QualityUnsupported},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := WorstQuality(tc.input...); got != tc.want {
				t.Fatalf("quality = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseMetric(t *testing.T) {
	for _, valid := range []string{"page_views", "unique_visitors", "sessions"} {
		if _, err := ParseMetric(valid); err != nil {
			t.Errorf("ParseMetric(%q) failed: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "bounce_rate", "PAGE_VIEWS", "revenue"} {
		if _, err := ParseMetric(invalid); err == nil {
			t.Errorf("ParseMetric(%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestParseGranularity(t *testing.T) {
	tests := map[string]Granularity{"": GranularityDay, "day": GranularityDay,
		"week": GranularityWeek, "month": GranularityMonth}
	for input, want := range tests {
		got, err := ParseGranularity(input)
		if err != nil {
			t.Fatalf("ParseGranularity(%q): %v", input, err)
		}
		if got != want {
			t.Fatalf("ParseGranularity(%q) = %q, want %q", input, got, want)
		}
	}
	if _, err := ParseGranularity("hour"); err == nil {
		t.Fatal("hourly granularity was accepted but is not supported")
	}
}

func TestDedupeKeys(t *testing.T) {
	at := time.Date(2026, 8, 21, 10, 0, 0, 500_000_000, time.UTC)

	base := DedupeKeyForTrackedEvent("visitor", "session", "/pricing", EventPageView, "", at)
	if base == "" {
		t.Fatal("dedupe key is empty")
	}

	sameSecond := DedupeKeyForTrackedEvent("visitor", "session", "/pricing", EventPageView, "",
		at.Add(400*time.Millisecond))
	if base != sameSecond {
		t.Fatal("events within the same second produced different dedupe keys")
	}

	differentInputs := map[string]string{
		"different visitor": DedupeKeyForTrackedEvent("other", "session", "/pricing", EventPageView, "", at),
		"different session": DedupeKeyForTrackedEvent("visitor", "other", "/pricing", EventPageView, "", at),
		"different path":    DedupeKeyForTrackedEvent("visitor", "session", "/docs", EventPageView, "", at),
		"different type":    DedupeKeyForTrackedEvent("visitor", "session", "/pricing", EventCustom, "signup", at),
		"different second":  DedupeKeyForTrackedEvent("visitor", "session", "/pricing", EventPageView, "", at.Add(time.Second)),
	}
	for name, key := range differentInputs {
		if key == base {
			t.Errorf("%s produced the same dedupe key", name)
		}
	}
}

func TestParseDataOrigin(t *testing.T) {
	for _, valid := range []string{"imported", "tracked"} {
		if _, err := ParseDataOrigin(valid); err != nil {
			t.Errorf("ParseDataOrigin(%q): %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "synthetic", "TRACKED"} {
		if _, err := ParseDataOrigin(invalid); err == nil {
			t.Errorf("ParseDataOrigin(%q) unexpectedly succeeded", invalid)
		}
	}
}
