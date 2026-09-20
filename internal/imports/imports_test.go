package imports

import (
	"testing"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
)

func date(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := analytics.ParseDate(value)
	if err != nil {
		t.Fatalf("parse date %q: %v", value, err)
	}
	return parsed
}

func TestValidateRange(t *testing.T) {
	now := time.Date(2026, 8, 21, 15, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		from, to string
		wantFrom string
		wantTo   string
		wantErr  bool
	}{
		{name: "normal range", from: "2026-01-01", to: "2026-06-30", wantFrom: "2026-01-01", wantTo: "2026-06-30"},
		{name: "single day", from: "2026-08-21", to: "2026-08-21", wantFrom: "2026-08-21", wantTo: "2026-08-21"},

		{name: "future end is clamped", from: "2026-08-01", to: "2027-01-01", wantFrom: "2026-08-01", wantTo: "2026-08-21"},
		{name: "reversed", from: "2026-06-30", to: "2026-01-01", wantErr: true},
		{name: "entirely in the future", from: "2027-01-01", to: "2027-06-01", wantErr: true},
		{name: "too wide", from: "2000-01-01", to: "2026-08-21", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateRange(date(t, tc.from), date(t, tc.to), now)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if analytics.FormatDate(got.From) != tc.wantFrom || analytics.FormatDate(got.To) != tc.wantTo {
				t.Fatalf("range = %s..%s, want %s..%s",
					analytics.FormatDate(got.From), analytics.FormatDate(got.To), tc.wantFrom, tc.wantTo)
			}
		})
	}
}

func TestStatusTerminal(t *testing.T) {
	terminal := []Status{StatusCompleted, StatusCompletedWithErrors, StatusFailed, StatusCancelled}
	for _, status := range terminal {
		if !status.Terminal() {
			t.Errorf("%s should be terminal", status)
		}
	}
	for _, status := range []Status{StatusPending, StatusRunning} {
		if status.Terminal() {
			t.Errorf("%s should not be terminal", status)
		}
	}
}

func TestImportProgress(t *testing.T) {
	from, to := date(t, "2026-01-01"), date(t, "2026-01-10")

	tests := []struct {
		name        string
		imp         Import
		wantPercent int
	}{
		{
			name:        "queued",
			imp:         Import{Status: StatusPending, Stage: StageQueued},
			wantPercent: 0,
		},
		{
			name:        "fetching with no checkpoint",
			imp:         Import{Status: StatusRunning, Stage: StageFetching, DateFrom: &from, DateTo: &to},
			wantPercent: 5,
		},
		{
			name: "fetching halfway",
			imp: Import{Status: StatusRunning, Stage: StageFetching,
				DateFrom: &from, DateTo: &to, Checkpoint: "2026-01-05"},
			wantPercent: 37,
		},
		{
			name:        "aggregating",
			imp:         Import{Status: StatusRunning, Stage: StageAggregating},
			wantPercent: 90,
		},
		{
			name:        "completed is always 100",
			imp:         Import{Status: StatusCompleted, Stage: StageDone},
			wantPercent: 100,
		},
		{

			name:        "failed is also 100",
			imp:         Import{Status: StatusFailed, Stage: StageFetching},
			wantPercent: 100,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.imp.Progress()
			if got.Percent != tc.wantPercent {
				t.Fatalf("percent = %d, want %d", got.Percent, tc.wantPercent)
			}
			if got.Percent < 0 || got.Percent > 100 {
				t.Fatalf("percent %d is out of range", got.Percent)
			}
		})
	}
}

func TestImportProgressNeverExceedsRange(t *testing.T) {
	from, to := date(t, "2026-01-01"), date(t, "2026-01-10")

	imp := Import{Status: StatusRunning, Stage: StageFetching,
		DateFrom: &from, DateTo: &to, Checkpoint: "2026-06-01"}

	if got := imp.Progress().Percent; got > 100 {
		t.Fatalf("percent = %d, want at most 100", got)
	}
}

func TestResolveDimensions(t *testing.T) {
	capabilities := providers.Capabilities{
		Name:             providers.NameVercel,
		HistoricalImport: true,
		Dimensions: []analytics.Dimension{
			analytics.DimensionPath, analytics.DimensionCountry,
		},
	}

	t.Run("defaults to everything the provider supports", func(t *testing.T) {
		got, err := resolveDimensions(nil, capabilities)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if len(got) != 3 || got[0] != analytics.DimensionTotal {
			t.Fatalf("dimensions = %v, want total plus the supported ones", got)
		}
	})

	t.Run("total is always included", func(t *testing.T) {
		got, err := resolveDimensions([]string{"path"}, capabilities)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if len(got) != 2 || got[0] != analytics.DimensionTotal {
			t.Fatalf("dimensions = %v, want total prepended", got)
		}
	})

	t.Run("an unsupported dimension is refused rather than dropped", func(t *testing.T) {
		if _, err := resolveDimensions([]string{"browser"}, capabilities); err == nil {
			t.Fatal("an unsupported dimension was accepted")
		}
	})

	t.Run("an unknown dimension is refused", func(t *testing.T) {
		if _, err := resolveDimensions([]string{"galaxy"}, capabilities); err == nil {
			t.Fatal("an unknown dimension was accepted")
		}
	})
}

func TestCSVFactsDeriveDailyTotals(t *testing.T) {
	imp := &Import{Provider: providers.NameManual}
	rows := []ParsedRow{
		{Date: date(t, "2026-01-01"), Dimension: analytics.DimensionPath, DimensionValue: "/", PageViews: 100, UniqueVisitors: 60, Sessions: 80},
		{Date: date(t, "2026-01-01"), Dimension: analytics.DimensionPath, DimensionValue: "/pricing", PageViews: 40, UniqueVisitors: 20, Sessions: 30},
		{Date: date(t, "2026-01-02"), Dimension: analytics.DimensionPath, DimensionValue: "/", PageViews: 10, UniqueVisitors: 5, Sessions: 7},
	}

	facts := csvFacts(imp, rows, &CSVReport{HasSessions: true})

	var totals []analytics.Fact
	for _, fact := range facts {
		if fact.Dimension == analytics.DimensionTotal {
			totals = append(totals, fact)
		}
	}
	if len(totals) != 2 {
		t.Fatalf("derived totals = %d, want one per day", len(totals))
	}

	for _, total := range totals {
		if total.Quality != analytics.QualityEstimated {
			t.Fatalf("derived total quality = %q, want estimated", total.Quality)
		}
		if analytics.FormatDate(total.Date) == "2026-01-01" {
			if total.PageViews != 140 || total.UniqueVisitors != 80 || total.Sessions != 110 {
				t.Fatalf("derived total = %+v, want the sum of the day's rows", total)
			}
		}
	}
}

func TestCSVFactsDoesNotDeriveTotalsFromTotals(t *testing.T) {
	imp := &Import{Provider: providers.NameManual}
	rows := []ParsedRow{
		{Date: date(t, "2026-01-01"), Dimension: analytics.DimensionTotal, PageViews: 100},
	}

	facts := csvFacts(imp, rows, &CSVReport{})
	if len(facts) != 1 {
		t.Fatalf("facts = %d, want exactly the row itself", len(facts))
	}
	if facts[0].Quality != analytics.QualityExact {
		t.Fatalf("quality = %q, want exact for a stated total", facts[0].Quality)
	}
}

func TestCSVFactsMarksSessionsUnsupported(t *testing.T) {
	imp := &Import{Provider: providers.NameManual}
	rows := []ParsedRow{{Date: date(t, "2026-01-01"), Dimension: analytics.DimensionTotal, PageViews: 100}}

	facts := csvFacts(imp, rows, &CSVReport{HasSessions: false})
	if facts[0].SessionsSupported {
		t.Fatal("sessions were marked supported for a file without a sessions column")
	}
}
