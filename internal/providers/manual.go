package providers

import (
	"context"

	"github.com/onoja123/analyticsport/internal/analytics"
)

type Manual struct{}

func NewManual() *Manual { return &Manual{} }

const manualDocsURL = "/docs/csv-import.md"

func (m *Manual) Name() Name { return NameManual }

func (m *Manual) Capabilities() Capabilities {
	return Capabilities{
		Name:               NameManual,
		Status:             StatusAvailable,
		Source:             true,
		Destination:        false,
		HistoricalImport:   true,
		RequiresConnection: false,
		AuthMethods:        []AuthMethod{AuthNone},
		Metrics: map[analytics.Metric]MetricSupport{
			analytics.MetricPageViews: {Supported: true, Quality: analytics.QualityExact},
			analytics.MetricUniqueVisitors: {
				Supported: true,
				Quality:   analytics.QualityExact,
				Note:      "Accuracy is whatever the uploaded file provides.",
			},
			analytics.MetricSessions: {
				Supported: true,
				Quality:   analytics.QualityExact,
				Note:      "Only counted when the file has a sessions column.",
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
			"Numbers are only as good as the uploaded file; AnalyticsPort validates the structure, not the accuracy.",
			"A file that breaks a day down by a dimension does not also establish that day's totals unless it includes rows without a dimension value.",
		},
		DocsURL: manualDocsURL,
	}
}

func (m *Manual) Supports(metric analytics.Metric) bool { return m.Capabilities().Supports(metric) }

func (m *Manual) Connect(context.Context, ConnectConfig) (*Connection, error) {
	return nil, Unsupported(NameManual, "account connection; upload a CSV file instead")
}

func (m *Manual) ListProjects(context.Context, *Connection) ([]RemoteProject, error) {
	return nil, Unsupported(NameManual, "project discovery")
}

func (m *Manual) GetAnalytics(context.Context, *Connection, RemoteProject, AnalyticsQuery) (AnalyticsPage, error) {
	return AnalyticsPage{}, Unsupported(NameManual, "pulling analytics from a remote API")
}
