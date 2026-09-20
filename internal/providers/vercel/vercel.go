package vercel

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
	providerName = providers.NameVercel

	pathProjects  = "/v9/projects"
	pathUser      = "/v2/user"
	pathAggregate = "/v1/query/web-analytics/visits/aggregate"

	maxBreakdownLimit = 100

	othersBucket = "Others"

	projectsPageSize = 100
	docsURL          = "https://vercel.com/docs/analytics/web-analytics-api"
)

const metaTeamID = "team_id"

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
	return providers.Capabilities{
		Name:               providerName,
		Status:             providers.StatusAvailable,
		Source:             true,
		Destination:        true,
		HistoricalImport:   true,
		RequiresConnection: true,
		AuthMethods:        []providers.AuthMethod{providers.AuthToken, providers.AuthOAuth},
		Metrics: map[analytics.Metric]providers.MetricSupport{
			analytics.MetricPageViews:      {Supported: true, Quality: analytics.QualityExact},
			analytics.MetricUniqueVisitors: {Supported: true, Quality: analytics.QualityExact},
			analytics.MetricSessions: {
				Supported: false,
				Quality:   analytics.QualityUnsupported,
				Note:      "Vercel Web Analytics reports pageviews and visitors only; it has no session metric.",
			},
		},
		Dimensions: []analytics.Dimension{
			analytics.DimensionPath,
			analytics.DimensionCountry,
			analytics.DimensionReferrer,
			analytics.DimensionDevice,
			analytics.DimensionBrowser,
			analytics.DimensionOS,
		},
		Limitations: []string{
			"Sessions are not available from the Vercel Web Analytics API.",
			"Breakdowns return at most 100 distinct values per day; the remainder is reported by Vercel as a single \"Others\" row and the day is marked partial.",
			"Aggregate queries only reach as far back as the reporting window of the account's Vercel plan; days outside it come back empty rather than as an error.",
			"Web Analytics must be enabled on the Vercel project or every query returns no rows.",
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
		exchanged, err := a.exchangeCode(ctx, config)
		if err != nil {
			return nil, err
		}
		conn.AccessToken = exchanged.AccessToken
		if exchanged.TeamID != "" {
			conn.Metadata[metaTeamID] = exchanged.TeamID
		}
	case config.Token != "":
		conn.AccessToken = config.Token
	default:
		return nil, providers.NewError(providerName, providers.KindAuthentication,
			"A Vercel access token or OAuth authorization code is required.")
	}

	if teamID := strings.TrimSpace(config.Metadata["team_id"]); teamID != "" {
		conn.Metadata[metaTeamID] = teamID
	}

	account, err := a.currentUser(ctx, conn)
	if err != nil {
		return nil, err
	}
	conn.AccountIdentifier = account
	return conn, nil
}

type oauthTokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	TeamID      string `json:"team_id"`
}

func (a *Adapter) exchangeCode(ctx context.Context, config providers.ConnectConfig) (*oauthTokenResponse, error) {
	if a.clientID == "" || a.clientSecret == "" {
		return nil, providers.NewError(providerName, providers.KindUnsupported,
			"Vercel OAuth is not configured on this deployment; connect with an access token instead.")
	}

	form := url.Values{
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
		return req, nil
	}, classify)
	if err != nil {
		return nil, transportError(err)
	}
	if err := checkStatus(resp); err != nil {
		return nil, err
	}

	var out oauthTokenResponse
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, providers.NewError(providerName, providers.KindInvalidData,
			"Vercel returned an OAuth response that could not be parsed.").WithCause(err)
	}
	if out.AccessToken == "" {
		return nil, providers.NewError(providerName, providers.KindAuthentication,
			"Vercel did not return an access token for the supplied authorization code.")
	}
	return &out, nil
}

func (a *Adapter) currentUser(ctx context.Context, conn *providers.Connection) (string, error) {
	resp, err := a.get(ctx, conn, pathUser, nil)
	if err != nil {
		return "", err
	}

	var payload struct {
		User struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Email    string `json:"email"`
		} `json:"user"`
	}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return "", providers.NewError(providerName, providers.KindInvalidData,
			"Vercel returned an account response that could not be parsed.").WithCause(err)
	}

	for _, candidate := range []string{payload.User.Username, payload.User.Email, payload.User.ID} {
		if candidate != "" {
			return candidate, nil
		}
	}
	return "", providers.NewError(providerName, providers.KindInvalidData,
		"Vercel returned an account without any identifying field.")
}

type projectPayload struct {
	Projects []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Targets struct {
			Production struct {
				Alias []string `json:"alias"`
			} `json:"production"`
		} `json:"targets"`
	} `json:"projects"`
	Pagination struct {
		Next *int64 `json:"next"`
	} `json:"pagination"`
}

func (a *Adapter) ListProjects(ctx context.Context, conn *providers.Connection) ([]providers.RemoteProject, error) {
	var (
		out   []providers.RemoteProject
		until *int64
	)

	const maxPages = 100
	for page := 0; page < maxPages; page++ {
		query := url.Values{"limit": {strconv.Itoa(projectsPageSize)}}
		if until != nil {
			query.Set("until", strconv.FormatInt(*until, 10))
		}

		resp, err := a.get(ctx, conn, pathProjects, query)
		if err != nil {
			return nil, err
		}

		var payload projectPayload
		if err := json.Unmarshal(resp.Body, &payload); err != nil {
			return nil, providers.NewError(providerName, providers.KindInvalidData,
				"Vercel returned a project list that could not be parsed.").WithCause(err)
		}

		for _, p := range payload.Projects {
			project := providers.RemoteProject{ID: p.ID, Name: p.Name, Domains: p.Targets.Production.Alias}
			if len(project.Domains) > 0 {
				project.URL = "https://" + project.Domains[0]
			}
			out = append(out, project)
		}

		if payload.Pagination.Next == nil {
			return out, nil
		}
		until = payload.Pagination.Next
	}
	return out, nil
}

func (a *Adapter) get(ctx context.Context, conn *providers.Connection, path string, query url.Values) (*httpclient.Response, error) {
	if query == nil {
		query = url.Values{}
	}
	if teamID := conn.Meta(metaTeamID); teamID != "" {
		query.Set("teamId", teamID)
	}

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
	}, classify)
	if err != nil {
		return nil, transportError(err)
	}
	if err := checkStatus(resp); err != nil {
		return nil, err
	}
	return resp, nil
}

var classify = providers.RetryTransient

func transportError(err error) error { return providers.TransportError(providerName, err) }

type errorPayload struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func checkStatus(resp *httpclient.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	var payload errorPayload
	_ = json.Unmarshal(resp.Body, &payload)

	switch resp.StatusCode {
	case http.StatusPaymentRequired, http.StatusGone:
		message := payload.Error.Message
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return providers.NewError(providerName, providers.KindUnsupported,
			"Vercel Web Analytics is not available for this project or plan: "+message)
	}
	return providers.ClassifyStatus(providerName, resp.StatusCode, payload.Error.Message, resp.Header)
}
