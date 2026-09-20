package tracking

import (
	"net"
	"net/http"
	"strings"
)

type ClientContext struct {
	IP        string
	UserAgent string
	Origin    string

	Country string
	Region  string
	City    string

	DoNotTrack bool
}

type TrustedProxies struct {
	networks []*net.IPNet
}

func NewTrustedProxies(cidrs []string) (*TrustedProxies, error) {
	tp := &TrustedProxies{}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "/") {

			ip := net.ParseIP(raw)
			if ip == nil {
				return nil, &net.ParseError{Type: "trusted proxy address", Text: raw}
			}
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			tp.networks = append(tp.networks, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, network, err := net.ParseCIDR(raw)
		if err != nil {
			return nil, err
		}
		tp.networks = append(tp.networks, network)
	}
	return tp, nil
}

func (t *TrustedProxies) trusts(addr string) bool {
	if t == nil || len(t.networks) == 0 {
		return false
	}
	ip := net.ParseIP(addr)
	if ip == nil {
		return false
	}
	for _, network := range t.networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

type Extractor struct {
	proxies    *TrustedProxies
	geoHeaders []string
}

func NewExtractor(proxies *TrustedProxies, geoHeaders []string) *Extractor {
	return &Extractor{proxies: proxies, geoHeaders: geoHeaders}
}

var (
	regionHeaders = []string{"X-Vercel-IP-Country-Region", "CF-Region-Code"}
	cityHeaders   = []string{"X-Vercel-IP-City", "CF-IPCity"}
)

func (e *Extractor) Extract(r *http.Request) ClientContext {
	remote := remoteIP(r)
	ctx := ClientContext{
		IP:         remote,
		UserAgent:  r.Header.Get("User-Agent"),
		Origin:     r.Header.Get("Origin"),
		DoNotTrack: r.Header.Get("DNT") == "1",
	}

	if !e.proxies.trusts(remote) {
		return ctx
	}

	if forwarded := clientFromForwardedFor(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		ctx.IP = forwarded
	} else if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); real != "" {
		ctx.IP = real
	}

	ctx.Country = strings.ToUpper(firstHeader(r, e.geoHeaders))
	ctx.Region = firstHeader(r, regionHeaders)
	ctx.City = firstHeader(r, cityHeaders)
	return ctx
}

func firstHeader(r *http.Request, names []string) string {
	for _, name := range names {
		if v := strings.TrimSpace(r.Header.Get(name)); v != "" && v != "XX" {
			return v
		}
	}
	return ""
}

func clientFromForwardedFor(header string) string {
	first, _, _ := strings.Cut(header, ",")
	first = strings.TrimSpace(first)
	if first == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(first); err == nil {
		first = host
	}
	if net.ParseIP(first) == nil {
		return ""
	}
	return first
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
