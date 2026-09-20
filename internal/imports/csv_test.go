package imports

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
)

func TestParseCSVAcceptsTheDocumentedFormat(t *testing.T) {
	input := `date,path,page_views,unique_visitors,sessions
2026-01-01,/,1200,600,800
2026-01-01,/pricing,340,210,280
2026-01-02,/,900,500,700
`

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if report.Dimension != analytics.DimensionPath {
		t.Fatalf("dimension = %q, want path", report.Dimension)
	}
	if !report.HasSessions {
		t.Fatal("sessions column was not detected")
	}
	if report.RowsAccepted != 3 || report.RowsRejected != 0 {
		t.Fatalf("accepted/rejected = %d/%d, want 3/0", report.RowsAccepted, report.RowsRejected)
	}
	if got := report.Totals[analytics.MetricPageViews]; got != 2440 {
		t.Fatalf("total page views = %d, want 2440", got)
	}
	if report.DateFrom != "2026-01-01" || report.DateTo != "2026-01-02" {
		t.Fatalf("range = %s..%s", report.DateFrom, report.DateTo)
	}
}

func TestParseCSVWithoutADimensionProducesTotals(t *testing.T) {
	input := "date,page_views\n2026-01-01,1200\n2026-01-02,900\n"

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if report.Dimension != analytics.DimensionTotal {
		t.Fatalf("dimension = %q, want total", report.Dimension)
	}
	for _, row := range rows {
		if row.Dimension != analytics.DimensionTotal || row.DimensionValue != "" {
			t.Fatalf("unexpected dimension on row: %+v", row)
		}
	}
	if report.HasSessions {
		t.Fatal("sessions were reported present but the column is absent")
	}
}

func TestParseCSVAcceptsAliasesAndFormatting(t *testing.T) {

	input := "\ufeffDate,Page,Pageviews,Visitors\n2026/01/01,/,\"1,200\",600\n"

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].PageViews != 1200 || rows[0].UniqueVisitors != 600 {
		t.Fatalf("metrics = %+v", rows[0])
	}
	if report.Dimension != analytics.DimensionPath {
		t.Fatalf("dimension = %q, want path", report.Dimension)
	}
}

func TestParseCSVNormalizesDimensionValues(t *testing.T) {
	tests := []struct {
		name   string
		header string
		value  string
		want   string
	}{
		{"path gains a leading slash", "path", "pricing", "/pricing"},
		{"path loses its trailing slash", "path", "/pricing/", "/pricing"},
		{"path loses its query", "path", "/search?q=go", "/search"},
		{"country is upper-cased", "country", "ng", "NG"},
		{"referrer loses www", "referrer", "www.Google.com", "google.com"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := fmt.Sprintf("date,%s,page_views\n2026-01-01,%s,10\n", tc.header, tc.value)
			rows, _, err := ParseCSV(strings.NewReader(input))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if rows[0].DimensionValue != tc.want {
				t.Fatalf("value = %q, want %q", rows[0].DimensionValue, tc.want)
			}
		})
	}
}

func TestParseCSVMergesDuplicateRows(t *testing.T) {
	input := `date,path,page_views
2026-01-01,/,100
2026-01-01,/,50
2026-01-01,/pricing,10
`

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 after merging", len(rows))
	}
	if report.DuplicateRowsMerged != 1 {
		t.Fatalf("merged = %d, want 1", report.DuplicateRowsMerged)
	}

	var root int64
	for _, row := range rows {
		if row.DimensionValue == "/" {
			root = row.PageViews
		}
	}
	if root != 150 {
		t.Fatalf("merged page views = %d, want 150", root)
	}
	if !containsSubstring(report.Warnings, "duplicate rows were merged") {
		t.Fatalf("no warning about merged duplicates: %v", report.Warnings)
	}
}

func TestParseCSVReportsBadRowsWithoutFailingTheFile(t *testing.T) {
	input := `date,path,page_views
2026-01-01,/,100
not-a-date,/,50
2026-01-02,/,-5
2026-01-03,/,abc
2026-01-04,/,25
`

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want the 2 good rows", len(rows))
	}
	if report.RowsRejected != 3 {
		t.Fatalf("rejected = %d, want 3", report.RowsRejected)
	}
	if len(report.Errors) != 3 {
		t.Fatalf("reported errors = %d, want 3", len(report.Errors))
	}

	if report.Errors[0].Line != 3 {
		t.Fatalf("first error line = %d, want 3", report.Errors[0].Line)
	}
}

func TestParseCSVRejectsStructuralProblems(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty file", ""},
		{"header only", "date,path,page_views\n"},
		{"no date column", "path,page_views\n/,100\n"},
		{"no metric column", "date,path\n2026-01-01,/\n"},
		{"unknown column", "date,page_views,bounce_rate\n2026-01-01,100,0.5\n"},
		{"two dimension columns", "date,path,country,page_views\n2026-01-01,/,NG,100\n"},
		{"every row invalid", "date,page_views\nbad,1\nworse,2\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseCSV(strings.NewReader(tc.input))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !apperr.Is(err, apperr.CodeInvalidCSV) {
				t.Fatalf("error code = %v, want invalid_csv", apperr.From(err).Code)
			}
		})
	}
}

func TestParseCSVSkipsBlankLines(t *testing.T) {
	input := "date,page_views\n2026-01-01,100\n\n\n2026-01-02,200\n"

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(rows) != 2 || report.RowsRead != 2 {
		t.Fatalf("rows = %d, read = %d, want 2 and 2", len(rows), report.RowsRead)
	}
}

func TestParseCSVWarnsAboutImpossibleVisitorCounts(t *testing.T) {
	input := "date,page_views,unique_visitors\n2026-01-01,10,50\n"

	_, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !containsSubstring(report.Warnings, "more unique visitors than page views") {
		t.Fatalf("no warning about impossible visitor counts: %v", report.Warnings)
	}
}

func TestParseCSVSortsRowsByDate(t *testing.T) {
	input := "date,page_views\n2026-03-01,3\n2026-01-01,1\n2026-02-01,2\n"

	rows, report, err := ParseCSV(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].Date.Before(rows[i-1].Date) {
			t.Fatalf("rows are not sorted by date: %v", rows)
		}
	}
	if report.DateFrom != "2026-01-01" || report.DateTo != "2026-03-01" {
		t.Fatalf("range = %s..%s", report.DateFrom, report.DateTo)
	}
}

func containsSubstring(values []string, needle string) bool {
	for _, value := range values {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}
