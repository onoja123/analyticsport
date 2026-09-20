package imports

import (
	"context"
	"fmt"
	"math"

	"github.com/onoja123/analyticsport/internal/analytics"
)

const discrepancyTolerance = 0.0

func (p *Pipeline) reconcile(ctx context.Context, imp *Import) (*Reconciliation, error) {
	stored, err := p.facts.TotalsForImport(ctx, imp.ID)
	if err != nil {
		return nil, err
	}

	provider, err := p.registry.Get(imp.Provider)
	if err != nil {
		return nil, err
	}
	capabilities := provider.Capabilities()

	rec := &Reconciliation{
		SourceReported:     map[analytics.Metric]int64{},
		Imported:           map[analytics.Metric]int64{},
		Difference:         map[analytics.Metric]int64{},
		DiscrepancyPercent: map[analytics.Metric]float64{},
	}

	rec.Imported[analytics.MetricPageViews] = stored.PageViews
	rec.Imported[analytics.MetricUniqueVisitors] = stored.UniqueVisitors
	rec.Imported[analytics.MetricSessions] = stored.Sessions

	for _, metric := range analytics.AllMetrics() {
		if !capabilities.Supports(metric) {
			rec.UnsupportedMetrics = append(rec.UnsupportedMetrics, metric)
		}
	}

	recordsAccounted := imp.RecordsImported + imp.RecordsSkipped
	rec.SourceReported[recordsMetric] = imp.RecordsDiscovered
	rec.Imported[recordsMetric] = recordsAccounted
	rec.Difference[recordsMetric] = imp.RecordsDiscovered - recordsAccounted
	rec.DiscrepancyPercent[recordsMetric] = percentOf(rec.Difference[recordsMetric], imp.RecordsDiscovered)

	rec.Matched = imp.RecordsFailed == 0 && math.Abs(rec.DiscrepancyPercent[recordsMetric]) <= discrepancyTolerance
	rec.Summary = summarize(imp, rec)
	return rec, nil
}

const recordsMetric analytics.Metric = "records"

func percentOf(difference, total int64) float64 {
	if total == 0 {
		if difference == 0 {
			return 0
		}
		return 100
	}
	return float64(difference) / float64(total) * 100
}

func summarize(imp *Import, rec *Reconciliation) string {
	if rec.Matched {
		return fmt.Sprintf("Import completed. %d records discovered and %d accounted for, with no discrepancy.",
			imp.RecordsDiscovered, imp.RecordsImported+imp.RecordsSkipped)
	}

	discrepancy := rec.DiscrepancyPercent[recordsMetric]
	if imp.RecordsFailed > 0 {
		return fmt.Sprintf(
			"Import completed with a discrepancy of %.2f%%. %d records failed and were not stored.",
			math.Abs(discrepancy), imp.RecordsFailed)
	}
	return fmt.Sprintf(
		"Import completed with a discrepancy of %.2f%%. %d records were discovered but %d were accounted for.",
		math.Abs(discrepancy), imp.RecordsDiscovered, imp.RecordsImported+imp.RecordsSkipped)
}
