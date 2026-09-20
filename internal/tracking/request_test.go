package tracking

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func newExtractor(t *testing.T, cidrs ...string) *Extractor {
	t.Helper()
	proxies, err := NewTrustedProxies(cidrs)
	if err != nil {
		t.Fatalf("parse trusted proxies: %v", err)
	}
	return NewExtractor(proxies, []string{"CF-IPCountry", "X-Vercel-IP-Country"})
}

func TestExtractIgnoresForwardedHeadersFromUntrustedPeers(t *testing.T) {
	extractor := newExtractor(t)

	r := httptest.NewRequest(http.MethodPost, "/v1/collect", nil)
	r.RemoteAddr = "203.0.113.9:5555"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	r.Header.Set("CF-IPCountry", "NG")

	got := extractor.Extract(r)
	if got.IP != "203.0.113.9" {
		t.Fatalf("ip = %q, want the peer address", got.IP)
	}
	if got.Country != "" {
		t.Fatalf("country = %q, want it ignored from an untrusted peer", got.Country)
	}
}

func TestExtractTrustsConfiguredProxies(t *testing.T) {
	extractor := newExtractor(t, "10.0.0.0/8")

	r := httptest.NewRequest(http.MethodPost, "/v1/collect", nil)
	r.RemoteAddr = "10.1.2.3:4444"
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 10.1.2.3")
	r.Header.Set("CF-IPCountry", "ng")
	r.Header.Set("X-Vercel-IP-City", "Lagos")

	got := extractor.Extract(r)
	if got.IP != "198.51.100.7" {
		t.Fatalf("ip = %q, want the left-most forwarded address", got.IP)
	}
	if got.Country != "NG" {
		t.Fatalf("country = %q, want NG", got.Country)
	}
	if got.City != "Lagos" {
		t.Fatalf("city = %q, want Lagos", got.City)
	}
}

func TestExtractHandlesForwardedForVariants(t *testing.T) {
	extractor := newExtractor(t, "10.0.0.0/8")

	tests := []struct {
		name   string
		header string
		wantIP string
	}{
		{"single address", "198.51.100.7", "198.51.100.7"},
		{"chain", "198.51.100.7, 10.1.2.3, 10.4.5.6", "198.51.100.7"},
		{"with port", "198.51.100.7:1234", "198.51.100.7"},
		{"ipv6", "2001:db8::1", "2001:db8::1"},
		{"garbage falls back to the peer", "not-an-ip", "10.1.2.3"},
		{"empty falls back to the peer", "", "10.1.2.3"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/v1/collect", nil)
			r.RemoteAddr = "10.1.2.3:4444"
			if tc.header != "" {
				r.Header.Set("X-Forwarded-For", tc.header)
			}
			if got := extractor.Extract(r).IP; got != tc.wantIP {
				t.Fatalf("ip = %q, want %q", got, tc.wantIP)
			}
		})
	}
}

func TestExtractIgnoresUnknownCountryPlaceholder(t *testing.T) {
	extractor := newExtractor(t, "10.0.0.0/8")

	r := httptest.NewRequest(http.MethodPost, "/v1/collect", nil)
	r.RemoteAddr = "10.1.2.3:4444"

	r.Header.Set("CF-IPCountry", "XX")

	if got := extractor.Extract(r).Country; got != "" {
		t.Fatalf("country = %q, want it treated as unknown", got)
	}
}

func TestExtractReadsDoNotTrack(t *testing.T) {
	extractor := newExtractor(t)

	r := httptest.NewRequest(http.MethodPost, "/v1/collect", nil)
	r.RemoteAddr = "203.0.113.9:5555"
	r.Header.Set("DNT", "1")

	if !extractor.Extract(r).DoNotTrack {
		t.Fatal("DNT header was not observed")
	}
}

func TestNewTrustedProxies(t *testing.T) {
	tests := []struct {
		name    string
		cidrs   []string
		wantErr bool
	}{
		{"empty", nil, false},
		{"cidr", []string{"10.0.0.0/8"}, false},
		{"bare address", []string{"10.1.2.3"}, false},
		{"ipv6 cidr", []string{"2001:db8::/32"}, false},
		{"blank entries ignored", []string{"", "  ", "10.0.0.0/8"}, false},
		{"invalid cidr", []string{"10.0.0.0/99"}, true},
		{"invalid address", []string{"not-an-ip"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewTrustedProxies(tc.cidrs)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error = %v", err, tc.wantErr)
			}
		})
	}
}

func TestTrustedProxiesMatching(t *testing.T) {
	proxies, err := NewTrustedProxies([]string{"10.0.0.0/8", "192.168.1.5"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	tests := map[string]bool{
		"10.1.2.3":       true,
		"10.255.255.255": true,
		"192.168.1.5":    true,
		"192.168.1.6":    false,
		"203.0.113.9":    false,
		"not-an-ip":      false,
	}
	for addr, want := range tests {
		if got := proxies.trusts(addr); got != want {
			t.Errorf("trusts(%q) = %v, want %v", addr, got, want)
		}
	}

	var none *TrustedProxies
	if none.trusts("10.1.2.3") {
		t.Fatal("a nil trusted-proxy set trusted an address")
	}
}
