package brimble

import (
	"context"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
)

const (
	providerName = providers.NameBrimble
	docsURL      = "https://paper.brimble.io/analytics/web-analytics"
)

type Adapter struct{}

func New() *Adapter { return &Adapter{} }

func (a *Adapter) Name() providers.Name { return providerName }

func (a *Adapter) Capabilities() providers.Capabilities {
	unsupported := providers.MetricSupport{
		Supported: false,
		Quality:   analytics.QualityUnsupported,
		Note:      "Brimble Web Analytics has no documented public query API.",
	}
	return providers.Capabilities{
		Name:               providerName,
		Status:             providers.StatusAvailable,
		Source:             false,
		Destination:        true,
		HistoricalImport:   false,
		RequiresConnection: false,
		AuthMethods:        []providers.AuthMethod{providers.AuthNone},
		Metrics: map[analytics.Metric]providers.MetricSupport{
			analytics.MetricPageViews:      unsupported,
			analytics.MetricUniqueVisitors: unsupported,
			analytics.MetricSessions:       unsupported,
		},
		Limitations: []string{
			"Brimble's published API reference covers sandboxes, volumes and snapshots; it documents no analytics or project endpoints, so nothing can be read from Brimble.",
			"Brimble needs no connection: selecting it as a destination produces a tracking snippet, and AnalyticsPort collects traffic directly.",
			"If Brimble Web Analytics stays enabled alongside the AnalyticsPort tracker, the same traffic is counted in two independent systems. The two dashboards will not agree; treat them as separate datasets rather than comparing them.",
		},
		DocsURL: docsURL,
	}
}

func (a *Adapter) Supports(analytics.Metric) bool { return false }

func (a *Adapter) Connect(context.Context, providers.ConnectConfig) (*providers.Connection, error) {
	return nil, providers.Unsupported(providerName,
		"account connection; select Brimble as a migration destination and install the tracking snippet instead")
}

func (a *Adapter) ListProjects(context.Context, *providers.Connection) ([]providers.RemoteProject, error) {
	return nil, providers.Unsupported(providerName, "project discovery")
}

func (a *Adapter) GetAnalytics(context.Context, *providers.Connection, providers.RemoteProject, providers.AnalyticsQuery) (providers.AnalyticsPage, error) {
	return providers.AnalyticsPage{}, providers.Unsupported(providerName, "historical analytics import")
}
