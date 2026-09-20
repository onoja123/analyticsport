package vercel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
)

var byDimension = map[analytics.Dimension]string{
	analytics.DimensionPath:     "requestPath",
	analytics.DimensionCountry:  "country",
	analytics.DimensionReferrer: "referrerHostname",
	analytics.DimensionDevice:   "deviceType",
	analytics.DimensionBrowser:  "browserName",
	analytics.DimensionOS:       "osName",
}

const totalChunkDays = 31

type cursor struct {
	Phase string `json:"p"`

	Date string `json:"d"`

	DimensionIndex int `json:"i"`
}

func (c cursor) encode() string {
	raw, err := json.Marshal(c)
	if err != nil {

		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(raw string) (cursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return cursor{}, providers.NewError(providerName, providers.KindInvalidData,
			"The import cursor is not valid.").WithCause(err)
	}
	var c cursor
	if err := json.Unmarshal(decoded, &c); err != nil {
		return cursor{}, providers.NewError(providerName, providers.KindInvalidData,
			"The import cursor is not valid.").WithCause(err)
	}
	return c, nil
}

const (
	phaseTotal     = "total"
	phaseDimension = "dimension"
)

func (a *Adapter) GetAnalytics(ctx context.Context, conn *providers.Connection, project providers.RemoteProject, query providers.AnalyticsQuery) (providers.AnalyticsPage, error) {
	if project.ID == "" {
		return providers.AnalyticsPage{}, providers.NewError(providerName, providers.KindInvalidProject,
			"A Vercel project id is required.")
	}
	if err := a.validateQuery(query); err != nil {
		return providers.AnalyticsPage{}, err
	}

	dimensions := breakdownDimensions(query.Dimensions)
	wantsTotals := wantsTotal(query.Dimensions)

	position, err := startPosition(query, wantsTotals, dimensions)
	if err != nil {
		return providers.AnalyticsPage{}, err
	}

	if position.Phase == phaseTotal {
		return a.fetchTotals(ctx, conn, project, query, position, dimensions)
	}
	return a.fetchDimension(ctx, conn, project, query, position, dimensions)
}

func (a *Adapter) validateQuery(query providers.AnalyticsQuery) error {
	if query.StartDate.After(query.EndDate) {
		return providers.NewError(providerName, providers.KindInvalidData,
			"The start date must not be after the end date.")
	}
	capabilities := a.Capabilities()
	for _, metric := range query.Metrics {
		if !capabilities.Supports(metric) {
			return providers.Unsupported(providerName, "the "+string(metric)+" metric")
		}
	}
	for _, dim := range query.Dimensions {
		if dim == analytics.DimensionTotal {
			continue
		}
		if _, ok := byDimension[dim]; !ok {
			return providers.Unsupported(providerName, "the "+string(dim)+" dimension")
		}
	}
	return nil
}

func breakdownDimensions(requested []analytics.Dimension) []analytics.Dimension {
	out := make([]analytics.Dimension, 0, len(requested))
	for _, d := range requested {
		if d != analytics.DimensionTotal {
			out = append(out, d)
		}
	}
	return out
}

func wantsTotal(requested []analytics.Dimension) bool {
	if len(requested) == 0 {
		return true
	}
	for _, d := range requested {
		if d == analytics.DimensionTotal {
			return true
		}
	}
	return false
}

func startPosition(query providers.AnalyticsQuery, wantsTotals bool, dimensions []analytics.Dimension) (cursor, error) {
	if query.Cursor == "" {
		if wantsTotals {
			return cursor{Phase: phaseTotal, Date: analytics.FormatDate(query.StartDate)}, nil
		}
		if len(dimensions) == 0 {
			return cursor{}, providers.NewError(providerName, providers.KindInvalidData,
				"At least one metric dimension must be requested.")
		}
		return cursor{Phase: phaseDimension, Date: analytics.FormatDate(query.StartDate)}, nil
	}

	position, err := decodeCursor(query.Cursor)
	if err != nil {
		return cursor{}, err
	}
	if _, err := analytics.ParseDate(position.Date); err != nil {
		return cursor{}, providers.NewError(providerName, providers.KindInvalidData,
			"The import cursor contains an invalid date.")
	}
	return position, nil
}

func (a *Adapter) fetchTotals(ctx context.Context, conn *providers.Connection, project providers.RemoteProject, query providers.AnalyticsQuery, position cursor, dimensions []analytics.Dimension) (providers.AnalyticsPage, error) {
	from, err := analytics.ParseDate(position.Date)
	if err != nil {
		return providers.AnalyticsPage{}, providers.NewError(providerName, providers.KindInvalidData,
			"The import cursor contains an invalid date.")
	}
	to := from.AddDate(0, 0, totalChunkDays-1)
	if to.After(query.EndDate) {
		to = query.EndDate
	}

	params := url.Values{
		"projectId": {project.ID},
		"by":        {"day"},
		"since":     {analytics.FormatDate(from)},
		"until":     {analytics.FormatDate(to)},
	}
	rows, err := a.queryAggregate(ctx, conn, params)
	if err != nil {
		return providers.AnalyticsPage{}, err
	}

	page := providers.AnalyticsPage{}
	for _, raw := range rows {
		day, err := raw.day()
		if err != nil {
			return providers.AnalyticsPage{}, err
		}
		page.Rows = append(page.Rows, providers.Row{
			Date:              day,
			Dimension:         analytics.DimensionTotal,
			PageViews:         raw.pageViews(),
			UniqueVisitors:    raw.visitors(),
			SessionsSupported: false,
			Quality:           analytics.QualityExact,
		})
	}

	next := to.AddDate(0, 0, 1)
	if !next.After(query.EndDate) {
		page.NextCursor = cursor{Phase: phaseTotal, Date: analytics.FormatDate(next)}.encode()
		page.HasMore = true
		return page, nil
	}
	if len(dimensions) > 0 {
		page.NextCursor = cursor{Phase: phaseDimension, Date: analytics.FormatDate(query.StartDate)}.encode()
		page.HasMore = true
	}
	return page, nil
}

func (a *Adapter) fetchDimension(ctx context.Context, conn *providers.Connection, project providers.RemoteProject, query providers.AnalyticsQuery, position cursor, dimensions []analytics.Dimension) (providers.AnalyticsPage, error) {
	if position.DimensionIndex < 0 || position.DimensionIndex >= len(dimensions) {
		return providers.AnalyticsPage{}, providers.NewError(providerName, providers.KindInvalidData,
			"The import cursor refers to a dimension that was not requested.")
	}
	day, err := analytics.ParseDate(position.Date)
	if err != nil {
		return providers.AnalyticsPage{}, providers.NewError(providerName, providers.KindInvalidData,
			"The import cursor contains an invalid date.")
	}

	dimension := dimensions[position.DimensionIndex]
	by := byDimension[dimension]

	limit := query.Limit
	if limit <= 0 || limit > maxBreakdownLimit {
		limit = maxBreakdownLimit
	}

	params := url.Values{
		"projectId": {project.ID},
		"by":        {by},
		"since":     {analytics.FormatDate(day)},
		"until":     {analytics.FormatDate(day)},
		"limit":     {strconv.Itoa(limit)},
	}
	rows, err := a.queryAggregate(ctx, conn, params)
	if err != nil {
		return providers.AnalyticsPage{}, err
	}

	page := providers.AnalyticsPage{}
	truncated := len(rows) >= limit
	for _, raw := range rows {
		value := raw.dimensionValue(by)
		if value == othersBucket {
			truncated = true
		}
		page.Rows = append(page.Rows, providers.Row{
			Date:              day,
			Dimension:         dimension,
			DimensionValue:    value,
			PageViews:         raw.pageViews(),
			UniqueVisitors:    raw.visitors(),
			SessionsSupported: false,
			Quality:           analytics.QualityExact,
		})
	}

	if truncated {
		for i := range page.Rows {
			page.Rows[i].Quality = analytics.QualityPartial
		}
		page.Warnings = append(page.Warnings, fmt.Sprintf(
			"Vercel returned only the top %d %s values for %s; the remainder is reported as \"Others\".",
			limit, dimension, analytics.FormatDate(day)))
	}

	next := advance(position, day, query.StartDate, query.EndDate, dimensions)
	if next != nil {
		page.NextCursor = next.encode()
		page.HasMore = true
	}
	return page, nil
}

func advance(position cursor, day, start, end time.Time, dimensions []analytics.Dimension) *cursor {
	nextDay := day.AddDate(0, 0, 1)
	if !nextDay.After(end) {
		return &cursor{Phase: phaseDimension, Date: analytics.FormatDate(nextDay), DimensionIndex: position.DimensionIndex}
	}
	if position.DimensionIndex+1 < len(dimensions) {
		return &cursor{Phase: phaseDimension, Date: analytics.FormatDate(start), DimensionIndex: position.DimensionIndex + 1}
	}
	return nil
}

type aggregateRow map[string]json.RawMessage

type aggregateResponse struct {
	Version int            `json:"version"`
	Data    []aggregateRow `json:"data"`
}

func (a *Adapter) queryAggregate(ctx context.Context, conn *providers.Connection, params url.Values) ([]aggregateRow, error) {
	resp, err := a.get(ctx, conn, pathAggregate, params)
	if err != nil {
		return nil, err
	}
	var payload aggregateResponse
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		return nil, providers.NewError(providerName, providers.KindInvalidData,
			"Vercel returned analytics data that could not be parsed.").WithCause(err)
	}
	return payload.Data, nil
}

func (r aggregateRow) number(key string) int64 {
	raw, ok := r[key]
	if !ok {
		return 0
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0
	}
	if value < 0 {
		return 0
	}
	return int64(value)
}

func (r aggregateRow) pageViews() int64 { return r.number("pageviews") }
func (r aggregateRow) visitors() int64  { return r.number("visitors") }

func (r aggregateRow) day() (time.Time, error) {
	raw, ok := r["timestamp"]
	if !ok {
		return time.Time{}, providers.NewError(providerName, providers.KindInvalidData,
			"Vercel returned a time-grouped row without a timestamp.")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return time.Time{}, providers.NewError(providerName, providers.KindInvalidData,
			"Vercel returned a timestamp that could not be parsed.").WithCause(err)
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, providers.NewError(providerName, providers.KindInvalidData,
			fmt.Sprintf("Vercel returned the unparsable timestamp %q.", value)).WithCause(err)
	}
	utc := parsed.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC), nil
}

func (r aggregateRow) dimensionValue(key string) string {
	raw, ok := r[key]
	if !ok {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		return value
	}
	return string(raw)
}
