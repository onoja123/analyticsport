package projects

import (
	"testing"
	"time"
)

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "bare hostname", input: "example.com", want: "example.com"},
		{name: "uppercase", input: "EXAMPLE.COM", want: "example.com"},
		{name: "www prefix", input: "www.example.com", want: "example.com"},
		{name: "https url", input: "https://example.com", want: "example.com"},
		{name: "url with path", input: "https://WWW.Example.com/app?x=1", want: "example.com"},
		{name: "url with port", input: "https://example.com:8443/", want: "example.com"},
		{name: "host with port", input: "example.com:8443", want: "example.com"},
		{name: "trailing dot", input: "example.com.", want: "example.com"},
		{name: "subdomain", input: "analytics.example.co.uk", want: "analytics.example.co.uk"},
		{name: "surrounding space", input: "  example.com  ", want: "example.com"},
		{name: "empty", input: "", wantErr: true},
		{name: "no tld", input: "localhost", wantErr: true},
		{name: "ip address", input: "192.168.0.1", wantErr: true},
		{name: "underscore", input: "bad_domain.com", wantErr: true},
		{name: "spaces inside", input: "bad domain.com", wantErr: true},
		{name: "scheme only", input: "https://", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeDomain(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeDomain(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestNormalizeDomainIsIdempotent(t *testing.T) {
	for _, input := range []string{"https://www.Example.com/app", "example.com:443", "WWW.EXAMPLE.COM"} {
		once, err := NormalizeDomain(input)
		if err != nil {
			t.Fatalf("normalize %q: %v", input, err)
		}
		twice, err := NormalizeDomain(once)
		if err != nil {
			t.Fatalf("re-normalize %q: %v", once, err)
		}
		if once != twice {
			t.Fatalf("normalizing %q twice gave %q then %q", input, once, twice)
		}
	}
}

func TestValidateTimezone(t *testing.T) {
	for _, valid := range []string{"UTC", "Africa/Lagos", "America/New_York", "Europe/London"} {
		if err := ValidateTimezone(valid); err != nil {
			t.Errorf("ValidateTimezone(%q): %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "Mars/Olympus", "GMT+1:30", "lagos"} {
		if err := ValidateTimezone(invalid); err == nil {
			t.Errorf("ValidateTimezone(%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestProjectLocalDate(t *testing.T) {
	tests := []struct {
		name     string
		timezone string
		instant  time.Time
		want     string
	}{
		{"utc midday", "UTC", time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC), "2026-08-21"},
		{"lagos is ahead", "Africa/Lagos", time.Date(2026, 8, 20, 23, 30, 0, 0, time.UTC), "2026-08-21"},
		{"new york is behind", "America/New_York", time.Date(2026, 8, 21, 3, 0, 0, 0, time.UTC), "2026-08-20"},
		{"unknown timezone falls back to utc", "Mars/Olympus", time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC), "2026-08-21"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := &Project{Timezone: tc.timezone}
			if got := p.LocalDate(tc.instant).Format("2006-01-02"); got != tc.want {
				t.Fatalf("LocalDate = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestParseTrackingMode(t *testing.T) {
	for _, valid := range []string{"anonymous", "cookie", "no_cookie"} {
		if _, err := ParseTrackingMode(valid); err != nil {
			t.Errorf("ParseTrackingMode(%q): %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "fingerprint", "Anonymous"} {
		if _, err := ParseTrackingMode(invalid); err == nil {
			t.Errorf("ParseTrackingMode(%q) unexpectedly succeeded", invalid)
		}
	}
}

func TestValidateRetentionDays(t *testing.T) {
	valid := []*int{nil, intPtr(1), intPtr(90), intPtr(3650)}
	for _, days := range valid {
		if err := ValidateRetentionDays(days); err != nil {
			t.Errorf("ValidateRetentionDays(%v): %v", days, err)
		}
	}
	for _, days := range []*int{intPtr(0), intPtr(-1), intPtr(3651)} {
		if err := ValidateRetentionDays(days); err == nil {
			t.Errorf("ValidateRetentionDays(%d) unexpectedly succeeded", *days)
		}
	}
}

func intPtr(v int) *int { return &v }

func TestTrackingStatusFor(t *testing.T) {
	now := time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour)
	old := now.Add(-72 * time.Hour)

	tests := []struct {
		name         string
		firstEventAt *time.Time
		lastEventAt  *time.Time
		want         string
	}{
		{"never tracked", nil, nil, TrackingStatusWaiting},
		{"recently active", &old, &recent, TrackingStatusActive},
		{"gone quiet", &old, &old, TrackingStatusStalled},
	}

	svc := &Service{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := &Project{FirstEventAt: tc.firstEventAt, LastEventAt: tc.lastEventAt}
			if got := svc.TrackingStatusFor(p, now).Status; got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}
