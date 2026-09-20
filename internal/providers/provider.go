package providers

import (
	"context"
	"fmt"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
)

type Name string

const (
	NameVercel     Name = "vercel"
	NameNetlify    Name = "netlify"
	NameCloudflare Name = "cloudflare"
	NameBrimble    Name = "brimble"
	NamePxxl       Name = "pxxl"
	NameManual     Name = "manual"
)

func (n Name) String() string { return string(n) }

type Status string

const (
	StatusAvailable Status = "available"
	StatusPlanned   Status = "planned"
)

type AuthMethod string

const (
	AuthToken AuthMethod = "token"

	AuthOAuth AuthMethod = "oauth"

	AuthNone AuthMethod = "none"
)

type MetricSupport struct {
	Supported bool              `json:"supported"`
	Quality   analytics.Quality `json:"quality,omitempty"`
	Note      string            `json:"note,omitempty"`
}

type Capabilities struct {
	Name   Name   `json:"name"`
	Status Status `json:"status"`

	Source bool `json:"source"`

	Destination bool `json:"destination"`

	HistoricalImport bool `json:"historical_import"`

	RequiresConnection bool         `json:"requires_connection"`
	AuthMethods        []AuthMethod `json:"auth_methods"`

	Metrics    map[analytics.Metric]MetricSupport `json:"metrics"`
	Dimensions []analytics.Dimension              `json:"dimensions"`

	MaxHistoryDays int `json:"max_history_days,omitempty"`

	Limitations []string `json:"limitations,omitempty"`

	DocsURL string `json:"docs_url,omitempty"`
}

func (c Capabilities) SupportedMetrics() []analytics.Metric {
	var out []analytics.Metric
	for _, m := range analytics.AllMetrics() {
		if support, ok := c.Metrics[m]; ok && support.Supported {
			out = append(out, m)
		}
	}
	return out
}

func (c Capabilities) Supports(metric analytics.Metric) bool {
	support, ok := c.Metrics[metric]
	return ok && support.Supported
}

func (c Capabilities) SupportsDimension(d analytics.Dimension) bool {
	if d == analytics.DimensionTotal {
		return c.HistoricalImport
	}
	for _, candidate := range c.Dimensions {
		if candidate == d {
			return true
		}
	}
	return false
}

type Connection struct {
	Provider          Name
	AccountIdentifier string
	AccessToken       string
	RefreshToken      string
	ExpiresAt         *time.Time
	Metadata          map[string]string
}

func (c *Connection) Meta(key string) string {
	if c == nil || c.Metadata == nil {
		return ""
	}
	return c.Metadata[key]
}

func (c *Connection) Expired(now time.Time) bool {
	return c != nil && c.ExpiresAt != nil && !c.ExpiresAt.After(now)
}

type ConnectConfig struct {
	Token       string
	OAuthCode   string
	RedirectURI string
	Metadata    map[string]string
}

type RemoteProject struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	URL      string            `json:"url,omitempty"`
	Domains  []string          `json:"domains,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

type AnalyticsQuery struct {
	StartDate   time.Time
	EndDate     time.Time
	Granularity analytics.Granularity
	Metrics     []analytics.Metric
	Dimensions  []analytics.Dimension
	Cursor      string
	Limit       int
}

type Row struct {
	Date           time.Time
	Dimension      analytics.Dimension
	DimensionValue string

	PageViews         int64
	UniqueVisitors    int64
	Sessions          int64
	SessionsSupported bool

	Quality analytics.Quality

	SourceRecordID string
}

type AnalyticsPage struct {
	Rows       []Row
	NextCursor string
	HasMore    bool

	Warnings []string
}

type Provider interface {
	Name() Name
	Capabilities() Capabilities

	Connect(ctx context.Context, config ConnectConfig) (*Connection, error)

	ListProjects(ctx context.Context, conn *Connection) ([]RemoteProject, error)

	GetAnalytics(ctx context.Context, conn *Connection, project RemoteProject, query AnalyticsQuery) (AnalyticsPage, error)

	Supports(metric analytics.Metric) bool
}

type Registry struct {
	byName map[Name]Provider
	order  []Name
}

func NewRegistry(providers ...Provider) *Registry {
	r := &Registry{byName: make(map[Name]Provider, len(providers))}
	for _, p := range providers {
		r.byName[p.Name()] = p
		r.order = append(r.order, p.Name())
	}
	return r
}

func (r *Registry) Get(name Name) (Provider, error) {
	p, ok := r.byName[name]
	if !ok {
		return nil, apperr.New(apperr.CodeUnknownProvider, 404,
			fmt.Sprintf("Provider %q is not known to this deployment.", name))
	}
	return p, nil
}

func (r *Registry) All() []Provider {
	out := make([]Provider, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.byName[name])
	}
	return out
}

func (r *Registry) Capabilities() []Capabilities {
	out := make([]Capabilities, 0, len(r.order))
	for _, p := range r.All() {
		out = append(out, p.Capabilities())
	}
	return out
}
