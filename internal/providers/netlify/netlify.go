package netlify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/pkg/httpclient"
)

const (
	providerName = providers.NameNetlify

	pathSites = "/api/v1/sites"
	pathUser  = "/api/v1/user"

	sitesPageSize = 100
	maxSitePages  = 50

	docsURL = "https://docs.netlify.com/api/get-started/"
)

const userAgent = "AnalyticsPort (https://github.com/onoja123/analyticsport)"

type Options struct {
	BaseURL       string
	OAuthTokenURL string
	ClientID      string
	ClientSecret  string
	HTTP          *httpclient.Client
}

type Adapter struct {
	baseURL       string
	oauthTokenURL string
	clientID      string
	clientSecret  string
	http          *httpclient.Client
}

func New(opts Options) *Adapter {
	client := opts.HTTP
	if client == nil {
		client = httpclient.New()
	}
	return &Adapter{
		baseURL:       strings.TrimRight(opts.BaseURL, "/"),
		oauthTokenURL: opts.OAuthTokenURL,
		clientID:      opts.ClientID,
		clientSecret:  opts.ClientSecret,
		http:          client,
	}
}

func (a *Adapter) Name() providers.Name { return providerName }

func (a *Adapter) Capabilities() providers.Capabilities {
	unsupported := providers.MetricSupport{
		Supported: false,
		Quality:   analytics.QualityUnsupported,
		Note:      "Netlify Analytics is a dashboard add-on with no public query API.",
	}
	return providers.Capabilities{
		Name:               providerName,
		Status:             providers.StatusAvailable,
		Source:             false,
		Destination:        true,
		HistoricalImport:   false,
		RequiresConnection: false,
		AuthMethods:        []providers.AuthMethod{providers.AuthToken, providers.AuthOAuth, providers.AuthNone},
		Metrics: map[analytics.Metric]providers.MetricSupport{
			analytics.MetricPageViews:      unsupported,
			analytics.MetricUniqueVisitors: unsupported,
			analytics.MetricSessions:       unsupported,
		},
		Limitations: []string{
			"Netlify does not publish a REST API for Netlify Analytics, so historical analytics cannot be imported from Netlify.",
			"Connecting Netlify is optional and only enables site discovery, which helps confirm where the tracker should be installed.",
			"To bring history into a Netlify migration, import it from the previous provider or upload it as CSV.",
		},
		DocsURL: docsURL,
	}
}

func (a *Adapter) Supports(metric analytics.Metric) bool {
	return a.Capabilities().Supports(metric)
}

func (a *Adapter) Connect(ctx context.Context, config providers.ConnectConfig) (*providers.Connection, error) {
	conn := &providers.Connection{Provider: providerName, Metadata: map[string]string{}}

	switch {
	case config.OAuthCode != "":
		token, err := a.exchangeCode(ctx, config)
		if err != nil {
			return nil, err
		}
		conn.AccessToken = token
	case config.Token != "":
		conn.AccessToken = config.Token
	default:
		return nil, providers.NewError(providerName, providers.KindAuthentication,
			"A Netlify personal access token or OAuth authorization code is required.")
	}

	account, err := a.currentUser(ctx, conn)
	if err != nil {
		return nil, err
	}
	conn.AccountIdentifier = account
	return conn, nil
}

func (a *Adapter) exchangeCode(ctx context.Context, config providers.ConnectConfig) (string, error) {
	if a.clientID == "" || a.clientSecret == "" {
		return "", providers.NewError(providerName, providers.KindUnsupported,
			"Netlify OAuth is not configured on this deployment; connect with a personal access token instead.")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {a.clientID},
		"client_secret": {a.clientSecret},
		"code":          {config.OAuthCode},
		"redirect_uri":  {config.RedirectURI},
	}

	resp, err := a.http.Do(ctx, func(ctx context.Context) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.oauthTokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)
		return req, nil
	}, providers.RetryTransient)
	if err != nil {
		return "", providers.TransportError(providerName, err)
	}
	if err := a.checkStatus(resp); err != nil {
		return "", err
	}

	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return "", providers.NewError(providerName, providers.KindInvalidData,
			"Netlify returned an OAuth response that could not be parsed.").WithCause(err)
	}
	if payload.AccessToken == "" {
		return "", providers.NewError(providerName, providers.KindAuthentication,
			"Netlify did not return an access token for the supplied authorization code.")
	}
	return payload.AccessToken, nil
}

func (a *Adapter) currentUser(ctx context.Context, conn *providers.Connection) (string, error) {
	resp, err := a.get(ctx, conn, pathUser, nil)
	if err != nil {
		return "", err
	}
	var payload struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		FullName string `json:"full_name"`
		Slug     string `json:"slug"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return "", providers.NewError(providerName, providers.KindInvalidData,
			"Netlify returned an account response that could not be parsed.").WithCause(err)
	}
	for _, candidate := range []string{payload.Slug, payload.Email, payload.FullName, payload.ID} {
		if candidate != "" {
			return candidate, nil
		}
	}
	return "", providers.NewError(providerName, providers.KindInvalidData,
		"Netlify returned an account without any identifying field.")
}

type site struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	CustomDomain string `json:"custom_domain"`
}

func (a *Adapter) ListProjects(ctx context.Context, conn *providers.Connection) ([]providers.RemoteProject, error) {
	var out []providers.RemoteProject

	for page := 1; page <= maxSitePages; page++ {
		query := url.Values{
			"page":     {strconv.Itoa(page)},
			"per_page": {strconv.Itoa(sitesPageSize)},
		}
		resp, err := a.get(ctx, conn, pathSites, query)
		if err != nil {
			return nil, err
		}

		var sites []site
		if err := json.Unmarshal(resp.Body, &sites); err != nil {
			return nil, providers.NewError(providerName, providers.KindInvalidData,
				"Netlify returned a site list that could not be parsed.").WithCause(err)
		}

		for _, s := range sites {
			project := providers.RemoteProject{ID: s.ID, Name: s.Name, URL: s.URL}
			if s.CustomDomain != "" {
				project.Domains = append(project.Domains, s.CustomDomain)
			}
			out = append(out, project)
		}

		if len(sites) < sitesPageSize {
			return out, nil
		}
	}
	return out, nil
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
		req.Header.Set("User-Agent", userAgent)
		return req, nil
	}, providers.RetryTransient)
	if err != nil {
		return nil, providers.TransportError(providerName, err)
	}
	if err := a.checkStatus(resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func (a *Adapter) checkStatus(resp *httpclient.Response) error {
	var payload struct {
		Message string `json:"message"`
		Code    int    `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &payload)
	message := payload.Message
	if message == "" && resp.StatusCode >= 400 {
		message = fmt.Sprintf("Netlify returned HTTP %d.", resp.StatusCode)
	}
	return providers.ClassifyStatus(providerName, resp.StatusCode, message, resp.Header)
}
