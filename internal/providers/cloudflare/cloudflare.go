package cloudflare

import (
	"context"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
)

const (
	providerName = providers.NameCloudflare
	docsURL      = "https://developers.cloudflare.com/analytics/graphql-api/"
)

type Adapter struct{}

func New() *Adapter { return &Adapter{} }

func (a *Adapter) Name() providers.Name { return providerName }

func (a *Adapter) Capabilities() providers.Capabilities {
	planned := providers.MetricSupport{
		Supported: false,
		Quality:   analytics.QualityUnsupported,
		Note:      "The Cloudflare integration is planned and not implemented.",
	}
	return providers.Capabilities{
		Name:               providerName,
		Status:             providers.StatusPlanned,
		Source:             false,
		Destination:        true,
		HistoricalImport:   false,
		RequiresConnection: false,
		AuthMethods:        []providers.AuthMethod{providers.AuthNone},
		Metrics: map[analytics.Metric]providers.MetricSupport{
			analytics.MetricPageViews:      planned,
			analytics.MetricUniqueVisitors: planned,
			analytics.MetricSessions:       planned,
		},
		Limitations: []string{
			"The Cloudflare integration is planned. Connecting an account and importing history are not implemented.",
			"Cloudflare Pages already works as a migration destination, because the AnalyticsPort tracker is hosting independent.",
			"To bring history from Cloudflare today, export it from the Cloudflare dashboard and upload it through the CSV import.",
		},
		DocsURL: docsURL,
	}
}

func (a *Adapter) Supports(analytics.Metric) bool { return false }

func (a *Adapter) Connect(context.Context, providers.ConnectConfig) (*providers.Connection, error) {
	return nil, providers.Unsupported(providerName, "account connection")
}

func (a *Adapter) ListProjects(context.Context, *providers.Connection) ([]providers.RemoteProject, error) {
	return nil, providers.Unsupported(providerName, "project discovery")
}

func (a *Adapter) GetAnalytics(context.Context, *providers.Connection, providers.RemoteProject, providers.AnalyticsQuery) (providers.AnalyticsPage, error) {
	return providers.AnalyticsPage{}, providers.Unsupported(providerName, "historical analytics import")
}
