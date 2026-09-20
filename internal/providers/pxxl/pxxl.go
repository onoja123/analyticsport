package pxxl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/pkg/httpclient"
)

const (
	providerName = providers.NamePxxl

	pathProjects = "/projects"
	docsURL      = "https://docs.pxxl.app/api/overview"
)

type Options struct {
	BaseURL string
	HTTP    *httpclient.Client
}

type Adapter struct {
	baseURL string
	http    *httpclient.Client
}

func New(opts Options) *Adapter {
	client := opts.HTTP
	if client == nil {
		client = httpclient.New()
	}
	return &Adapter{baseURL: strings.TrimRight(opts.BaseURL, "/"), http: client}
}

func (a *Adapter) Name() providers.Name { return providerName }

func (a *Adapter) Capabilities() providers.Capabilities {
	unsupported := providers.MetricSupport{
		Supported: false,
		Quality:   analytics.QualityUnsupported,
		Note:      "The Pxxl Platform API does not expose web analytics.",
	}
	return providers.Capabilities{
		Name:               providerName,
		Status:             providers.StatusAvailable,
		Source:             false,
		Destination:        true,
		HistoricalImport:   false,
		RequiresConnection: false,
		AuthMethods:        []providers.AuthMethod{providers.AuthToken, providers.AuthNone},
		Metrics: map[analytics.Metric]providers.MetricSupport{
			analytics.MetricPageViews:      unsupported,
			analytics.MetricUniqueVisitors: unsupported,
			analytics.MetricSessions:       unsupported,
		},
		Limitations: []string{
			"The Pxxl Platform API covers deployments, projects, domains, CDN and usage; it has no analytics or pageview endpoint, so history cannot be imported from Pxxl.",
			"Connecting Pxxl is optional and only enables project discovery.",
			"AnalyticsPort tracking works on Pxxl exactly as on any other host, because the tracker reports directly to AnalyticsPort.",
		},
		DocsURL: docsURL,
	}
}

func (a *Adapter) Supports(metric analytics.Metric) bool {
	return a.Capabilities().Supports(metric)
}

func (a *Adapter) Connect(ctx context.Context, config providers.ConnectConfig) (*providers.Connection, error) {
	if strings.TrimSpace(config.Token) == "" {
		return nil, providers.NewError(providerName, providers.KindAuthentication,
			"A Pxxl platform API key is required. Create one under Dashboard > API Keys.")
	}

	conn := &providers.Connection{
		Provider:    providerName,
		AccessToken: config.Token,
		Metadata:    map[string]string{},
	}
	projects, err := a.ListProjects(ctx, conn)
	if err != nil {
		return nil, err
	}

	conn.AccountIdentifier = fmt.Sprintf("%d project(s)", len(projects))
	if workspace := strings.TrimSpace(config.Metadata["workspace"]); workspace != "" {
		conn.AccountIdentifier = workspace
		conn.Metadata["workspace"] = workspace
	}
	return conn, nil
}

type projectPayload struct {
	Data     []projectRecord `json:"data"`
	Projects []projectRecord `json:"projects"`
}

type projectRecord struct {
	ID     string   `json:"id"`
	UUID   string   `json:"uuid"`
	Name   string   `json:"name"`
	Slug   string   `json:"slug"`
	URL    string   `json:"url"`
	Domain string   `json:"domain"`
	Alias  []string `json:"domains"`
}

func (p projectRecord) identifier() string {
	if p.ID != "" {
		return p.ID
	}
	return p.UUID
}

func (p projectRecord) displayName() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Slug
}

func (a *Adapter) ListProjects(ctx context.Context, conn *providers.Connection) ([]providers.RemoteProject, error) {
	resp, err := a.get(ctx, conn, pathProjects, nil)
	if err != nil {
		return nil, err
	}

	records, err := decodeProjects(resp.Body)
	if err != nil {
		return nil, err
	}

	out := make([]providers.RemoteProject, 0, len(records))
	for _, r := range records {
		id := r.identifier()
		if id == "" {
			continue
		}
		project := providers.RemoteProject{ID: id, Name: r.displayName(), URL: r.URL, Domains: r.Alias}
		if r.Domain != "" {
			project.Domains = append(project.Domains, r.Domain)
		}
		out = append(out, project)
	}
	return out, nil
}

func decodeProjects(body []byte) ([]projectRecord, error) {
	var bare []projectRecord
	if err := json.Unmarshal(body, &bare); err == nil {
		return bare, nil
	}

	var wrapped projectPayload
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return nil, providers.NewError(providerName, providers.KindInvalidData,
			"Pxxl returned a project list that could not be parsed.").WithCause(err)
	}
	if wrapped.Data != nil {
		return wrapped.Data, nil
	}
	if wrapped.Projects != nil {
		return wrapped.Projects, nil
	}
	return nil, providers.NewError(providerName, providers.KindInvalidData,
		"Pxxl returned a project list in an unrecognised shape.")
}

func (a *Adapter) GetAnalytics(context.Context, *providers.Connection, providers.RemoteProject, providers.AnalyticsQuery) (providers.AnalyticsPage, error) {
	return providers.AnalyticsPage{}, providers.Unsupported(providerName, "historical analytics import")
}

func (a *Adapter) get(ctx context.Context, conn *providers.Connection, path string, query url.Values) (*httpclient.Response, error) {
	endpoint := a.baseURL + path
	if encoded := query.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}

	resp, err := a.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+conn.AccessToken)
		req.Header.Set("Accept", "application/json")
		return req, nil
	}, providers.RetryTransient)
	if err != nil {
		return nil, providers.TransportError(providerName, err)
	}

	var payload struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(resp.Body, &payload)
	message := payload.Message
	if message == "" {
		message = payload.Error
	}
	if err := providers.ClassifyStatus(providerName, resp.StatusCode, message, resp.Header); err != nil {
		return nil, err
	}
	return resp, nil
}
