package analytics

import (
	"testing"
	"time"
)

func TestDimensionRegistryIsComplete(t *testing.T) {
	tables := make(map[string]Dimension)
	columns := make(map[string]Dimension)

	for _, dim := range BreakdownDimensions() {
		spec, err := LookupSpec(dim)
		if err != nil {
			t.Fatalf("dimension %q has no spec: %v", dim, err)
		}
		if spec.Table == "" || spec.Column == "" || spec.EventColumn == "" || spec.Label == "" {
			t.Fatalf("dimension %q has an incomplete spec: %+v", dim, spec)
		}
		if other, dup := tables[spec.Table]; dup {
			t.Fatalf("dimensions %q and %q share the table %q", dim, other, spec.Table)
		}
		tables[spec.Table] = dim

		if other, dup := columns[spec.EventColumn]; dup {
			t.Fatalf("dimensions %q and %q share the event column %q", dim, other, spec.EventColumn)
		}
		columns[spec.EventColumn] = dim
	}
}

func TestLookupSpecRejectsTotal(t *testing.T) {

	if _, err := LookupSpec(DimensionTotal); err == nil {
		t.Fatal("DimensionTotal resolved to a breakdown spec")
	}
}

func TestParseDimension(t *testing.T) {
	valid := []string{"total", "path", "country", "referrer", "device", "browser", "os"}
	for _, name := range valid {

		if _, err := ParseDimension(name); err != nil {
			t.Errorf("ParseDimension(%q): %v", name, err)
		}

	}

	for _, name := range []string{"", "city", "region", "PATH", "utm_source"} {

		if _, err := ParseDimension(name); err == nil {
			t.Errorf("ParseDimension(%q) unexpectedly succeeded", name)
		}

	}
}

func TestParseDimensions(t *testing.T) {
	tests := []struct {
		name    string
		input   []string
		wantLen int
		wantErr bool
	}{
		{"empty", nil, 0, false},
		{"valid list", []string{"total", "path", "country"}, 3, false},
		{"duplicate", []string{"path", "path"}, 0, true},
		{"unknown", []string{"path", "galaxy"}, 0, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDimensions(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != tc.wantLen {
				t.Fatalf("dimensions = %d, want %d", len(got), tc.wantLen)
			}
		})
	}
}

func TestFactDedupeKeyIdentity(t *testing.T) {
	base := Fact{
		Provider:       "vercel",
		Date:           mustDateForFact(t, "2026-08-21"),
		Dimension:      DimensionPath,
		DimensionValue: "/pricing",
	}

	corrected := base
	corrected.PageViews = 999

	if base.DedupeKey() != corrected.DedupeKey() {
		t.Fatal("changing a metric changed the dedupe key")
	}

	variations := map[string]Fact{
		"provider":  func() Fact { f := base; f.Provider = "netlify"; return f }(),
		"date":      func() Fact { f := base; f.Date = mustDateForFact(t, "2026-08-22"); return f }(),
		"dimension": func() Fact { f := base; f.Dimension = DimensionCountry; return f }(),
		"value":     func() Fact { f := base; f.DimensionValue = "/docs"; return f }(),
		"source":    func() Fact { f := base; f.SourceProjectID = "prj_other"; return f }(),
	}
	for name, variant := range variations {

		if variant.DedupeKey() == base.DedupeKey() {
			t.Errorf("changing the %s did not change the dedupe key", name)
		}

	}
}

func mustDateForFact(t *testing.T, value string) time.Time {
	t.Helper()
	d, err := ParseDate(value)

	if err != nil {
		t.Fatalf("parse date: %v", err)
	}

	return d
}
