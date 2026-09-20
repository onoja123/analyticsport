package analytics

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/database"
)

type QueryService struct {
	db     database.DB
	events *EventStore
}

func NewQueryService(db database.DB, events *EventStore) *QueryService {
	return &QueryService{db: db, events: events}
}

type OriginMetrics struct {
	PageViews      MetricValue `json:"page_views"`
	UniqueVisitors MetricValue `json:"unique_visitors"`
	Sessions       MetricValue `json:"sessions"`
}

type Overview struct {
	Range    DateRange
	Total    OriginMetrics
	Imported OriginMetrics
	Tracked  OriginMetrics
}

func (q *QueryService) Overview(ctx context.Context, projectID uuid.UUID, r DateRange) (*Overview, error) {
	rows, err := q.db.Query(ctx,
		`SELECT data_origin,
		        COALESCE(SUM(page_views), 0),
		        COALESCE(SUM(unique_visitors), 0),
		        COALESCE(SUM(sessions), 0),
		        `+worstQualityExpr+`,
		        CASE WHEN bool_or(sessions_quality = 'unsupported') THEN 'unsupported' ELSE 'exact' END
		 FROM analytics_daily
		 WHERE project_id = $1 AND date BETWEEN $2 AND $3
		 GROUP BY data_origin`,
		projectID, r.From, r.To)
	if err != nil {
		return nil, fmt.Errorf("query overview: %w", err)
	}
	defer rows.Close()

	zero := OriginMetrics{
		PageViews:      MetricValue{Quality: QualityExact},
		UniqueVisitors: MetricValue{Quality: QualityExact},
		Sessions:       MetricValue{Quality: QualityExact},
	}
	overview := &Overview{Range: r, Imported: zero, Tracked: zero}
	for rows.Next() {
		var (
			origin                    DataOrigin
			pageViews, visitors, sess int64
			quality, sessionsQuality  Quality
		)
		if err := rows.Scan(&origin, &pageViews, &visitors, &sess, &quality, &sessionsQuality); err != nil {
			return nil, fmt.Errorf("scan overview row: %w", err)
		}

		visitorQuality := quality
		if !r.IsSingleDay() {
			visitorQuality = WorstQuality(quality, QualityEstimated)
		}
		metrics := OriginMetrics{
			PageViews:      MetricValue{Value: pageViews, Quality: quality},
			UniqueVisitors: MetricValue{Value: visitors, Quality: visitorQuality},
			Sessions:       MetricValue{Value: sess, Quality: WorstQuality(sessionsQuality, visitorQuality)},
		}
		if sessionsQuality == QualityUnsupported {
			metrics.Sessions = MetricValue{Value: sess, Quality: QualityUnsupported}
		}

		switch origin {
		case OriginImported:
			overview.Imported = metrics
		case OriginTracked:
			overview.Tracked = metrics
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate overview rows: %w", err)
	}

	if overview.Tracked.PageViews.Value > 0 || overview.Tracked.UniqueVisitors.Value > 0 {
		distinct, err := q.events.DistinctTotals(ctx, projectID, r)
		if err != nil {
			return nil, err
		}
		overview.Tracked.UniqueVisitors = MetricValue{Value: distinct.Visitors, Quality: QualityExact}
		overview.Tracked.Sessions = MetricValue{Value: distinct.Sessions, Quality: QualityExact}
	}

	overview.Total = OriginMetrics{
		PageViews:      combine(overview.Imported.PageViews, overview.Tracked.PageViews),
		UniqueVisitors: combine(overview.Imported.UniqueVisitors, overview.Tracked.UniqueVisitors),
		Sessions:       combineSessions(overview.Imported.Sessions, overview.Tracked.Sessions),
	}
	return overview, nil
}

func combine(a, b MetricValue) MetricValue {
	return MetricValue{Value: a.Value + b.Value, Quality: WorstQuality(a.Quality, b.Quality)}
}

func combineSessions(imported, tracked MetricValue) MetricValue {
	switch {
	case imported.Quality == QualityUnsupported && tracked.Quality == QualityUnsupported:
		return MetricValue{Value: 0, Quality: QualityUnsupported}
	case imported.Quality == QualityUnsupported:
		return MetricValue{Value: tracked.Value, Quality: WorstQuality(tracked.Quality, QualityPartial)}
	case tracked.Quality == QualityUnsupported:
		return MetricValue{Value: imported.Value, Quality: WorstQuality(imported.Quality, QualityPartial)}
	default:
		return combine(imported, tracked)
	}
}

type TimeseriesPoint struct {
	Date     time.Time     `json:"date"`
	Imported OriginMetrics `json:"imported"`
	Tracked  OriginMetrics `json:"tracked"`
	Total    OriginMetrics `json:"total"`
}

func (q *QueryService) Timeseries(ctx context.Context, projectID uuid.UUID, r DateRange, g Granularity) ([]TimeseriesPoint, error) {
	query := fmt.Sprintf(`
		SELECT date_trunc('%s', date)::date AS bucket, data_origin,
		       COALESCE(SUM(page_views), 0),
		       COALESCE(SUM(unique_visitors), 0),
		       COALESCE(SUM(sessions), 0),
		       %s,
		       CASE WHEN bool_or(sessions_quality = 'unsupported') THEN 'unsupported' ELSE 'exact' END
		FROM analytics_daily
		WHERE project_id = $1 AND date BETWEEN $2 AND $3
		GROUP BY bucket, data_origin
		ORDER BY bucket ASC`, g.truncFunc(), worstQualityExpr)

	rows, err := q.db.Query(ctx, query, projectID, r.From, r.To)
	if err != nil {
		return nil, fmt.Errorf("query timeseries: %w", err)
	}
	defer rows.Close()

	visitorQuality := QualityExact
	if g != GranularityDay {
		visitorQuality = QualityEstimated
	}

	byBucket := make(map[time.Time]*TimeseriesPoint)
	var order []time.Time

	for rows.Next() {
		var (
			bucket                    time.Time
			origin                    DataOrigin
			pageViews, visitors, sess int64
			quality, sessionsQuality  Quality
		)
		if err := rows.Scan(&bucket, &origin, &pageViews, &visitors, &sess, &quality, &sessionsQuality); err != nil {
			return nil, fmt.Errorf("scan timeseries row: %w", err)
		}

		point, ok := byBucket[bucket]
		if !ok {
			point = &TimeseriesPoint{Date: bucket}
			byBucket[bucket] = point
			order = append(order, bucket)
		}

		metrics := OriginMetrics{
			PageViews:      MetricValue{Value: pageViews, Quality: quality},
			UniqueVisitors: MetricValue{Value: visitors, Quality: WorstQuality(quality, visitorQuality)},
			Sessions:       MetricValue{Value: sess, Quality: WorstQuality(quality, sessionsQuality)},
		}
		if origin == OriginImported {
			point.Imported = metrics
		} else {
			point.Tracked = metrics
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate timeseries rows: %w", err)
	}

	points := make([]TimeseriesPoint, 0, len(order))
	for _, bucket := range order {
		p := byBucket[bucket]
		p.Total = OriginMetrics{
			PageViews:      combine(p.Imported.PageViews, p.Tracked.PageViews),
			UniqueVisitors: combine(p.Imported.UniqueVisitors, p.Tracked.UniqueVisitors),
			Sessions:       combineSessions(p.Imported.Sessions, p.Tracked.Sessions),
		}
		points = append(points, *p)
	}
	return points, nil
}

type BreakdownRow struct {
	Value          string      `json:"value"`
	PageViews      MetricValue `json:"page_views"`
	UniqueVisitors MetricValue `json:"unique_visitors"`
}

type Breakdown struct {
	Dimension Dimension      `json:"dimension"`
	Rows      []BreakdownRow `json:"rows"`

	Truncated bool `json:"truncated"`
}

const (
	DefaultBreakdownLimit = 20
	MaxBreakdownLimit     = 200
)

type BreakdownFilter struct {
	Origin *DataOrigin
	Limit  int
}

func (q *QueryService) Breakdown(ctx context.Context, projectID uuid.UUID, dim Dimension, r DateRange, f BreakdownFilter) (*Breakdown, error) {
	spec, err := LookupSpec(dim)
	if err != nil {
		return nil, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = DefaultBreakdownLimit
	}
	if limit > MaxBreakdownLimit {
		limit = MaxBreakdownLimit
	}

	args := []any{projectID, r.From, r.To}
	originFilter := ""
	if f.Origin != nil {
		args = append(args, string(*f.Origin))
		originFilter = fmt.Sprintf(" AND data_origin = $%d", len(args))
	}
	args = append(args, limit+1)

	query := fmt.Sprintf(`
		SELECT %s,
		       COALESCE(SUM(page_views), 0),
		       COALESCE(SUM(unique_visitors), 0),
		       %s
		FROM %s
		WHERE project_id = $1 AND date BETWEEN $2 AND $3%s
		GROUP BY %s
		ORDER BY 2 DESC, 1 ASC
		LIMIT $%d`,
		spec.Column, worstQualityExpr, spec.Table, originFilter, spec.Column, len(args))

	rows, err := q.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query %s breakdown: %w", dim, err)
	}
	defer rows.Close()

	visitorQuality := QualityExact
	if !r.IsSingleDay() {
		visitorQuality = QualityEstimated
	}

	out := &Breakdown{Dimension: dim}
	for rows.Next() {
		var (
			row     BreakdownRow
			views   int64
			uniques int64
			quality Quality
		)
		if err := rows.Scan(&row.Value, &views, &uniques, &quality); err != nil {
			return nil, fmt.Errorf("scan %s breakdown row: %w", dim, err)
		}
		row.PageViews = MetricValue{Value: views, Quality: quality}
		row.UniqueVisitors = MetricValue{Value: uniques, Quality: WorstQuality(quality, visitorQuality)}
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s breakdown rows: %w", dim, err)
	}

	if len(out.Rows) > limit {
		out.Rows = out.Rows[:limit]
		out.Truncated = true
	}
	return out, nil
}

type DailyRow struct {
	Date           time.Time
	Origin         DataOrigin
	PageViews      int64
	UniqueVisitors int64
	Sessions       int64
	Quality        Quality
}

func (q *QueryService) Daily(ctx context.Context, projectID uuid.UUID, r DateRange) ([]DailyRow, error) {
	rows, err := q.db.Query(ctx,
		`SELECT date, data_origin, page_views, unique_visitors, sessions, quality
		 FROM analytics_daily
		 WHERE project_id = $1 AND date BETWEEN $2 AND $3
		 ORDER BY date ASC, data_origin ASC`,
		projectID, r.From, r.To)
	if err != nil {
		return nil, fmt.Errorf("query daily rows: %w", err)
	}
	defer rows.Close()

	var out []DailyRow
	for rows.Next() {
		var row DailyRow
		if err := rows.Scan(&row.Date, &row.Origin, &row.PageViews, &row.UniqueVisitors, &row.Sessions, &row.Quality); err != nil {
			return nil, fmt.Errorf("scan daily row: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate daily rows: %w", err)
	}
	return out, nil
}

func (q *QueryService) DimensionRows(ctx context.Context, projectID uuid.UUID, dim Dimension, r DateRange) ([]DimensionExportRow, error) {
	spec, err := LookupSpec(dim)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(
		`SELECT date, data_origin, %s, page_views, unique_visitors, quality
		 FROM %s
		 WHERE project_id = $1 AND date BETWEEN $2 AND $3
		 ORDER BY date ASC, page_views DESC, %s ASC`,
		spec.Column, spec.Table, spec.Column)

	rows, err := q.db.Query(ctx, query, projectID, r.From, r.To)
	if err != nil {
		return nil, fmt.Errorf("query %s rows: %w", dim, err)
	}
	defer rows.Close()

	var out []DimensionExportRow
	for rows.Next() {
		var row DimensionExportRow
		if err := rows.Scan(&row.Date, &row.Origin, &row.Value, &row.PageViews, &row.UniqueVisitors, &row.Quality); err != nil {
			return nil, fmt.Errorf("scan %s row: %w", dim, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s rows: %w", dim, err)
	}
	return out, nil
}

type DimensionExportRow struct {
	Date           time.Time
	Origin         DataOrigin
	Value          string
	PageViews      int64
	UniqueVisitors int64
	Quality        Quality
}

func (q *QueryService) LastDateForOrigin(ctx context.Context, projectID uuid.UUID, origin DataOrigin) (*time.Time, error) {
	var last *time.Time
	err := q.db.QueryRow(ctx,
		`SELECT MAX(date) FROM analytics_daily WHERE project_id = $1 AND data_origin = $2 AND page_views > 0`,
		projectID, origin).Scan(&last)
	if err != nil {
		return nil, fmt.Errorf("query last %s date: %w", origin, err)
	}
	return last, nil
}
