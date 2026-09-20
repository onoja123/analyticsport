package imports

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
)

const (
	MaxCSVBytes       = 16 << 20
	MaxCSVRows        = 500_000
	MaxReportedErrors = 50
)

const (
	colDate           = "date"
	colPageViews      = "page_views"
	colUniqueVisitors = "unique_visitors"
	colSessions       = "sessions"
)

var (
	metricColumns = map[string]analytics.Metric{
		colPageViews:      analytics.MetricPageViews,
		colUniqueVisitors: analytics.MetricUniqueVisitors,
		colSessions:       analytics.MetricSessions,
	}
	dimensionColumns = map[string]analytics.Dimension{
		"path":     analytics.DimensionPath,
		"country":  analytics.DimensionCountry,
		"referrer": analytics.DimensionReferrer,
		"device":   analytics.DimensionDevice,
		"browser":  analytics.DimensionBrowser,
		"os":       analytics.DimensionOS,
	}

	columnAliases = map[string]string{
		"pageviews":   colPageViews,
		"page views":  colPageViews,
		"views":       colPageViews,
		"visitors":    colUniqueVisitors,
		"uniques":     colUniqueVisitors,
		"visits":      colSessions,
		"page":        "path",
		"pathname":    "path",
		"url":         "path",
		"referer":     "referrer",
		"source":      "referrer",
		"device_type": "device",
	}
)

type ParsedRow struct {
	Date           time.Time
	Dimension      analytics.Dimension
	DimensionValue string
	PageViews      int64
	UniqueVisitors int64
	Sessions       int64
	Quality        analytics.Quality
}

type RowError struct {
	Line    int    `json:"line"`
	Column  string `json:"column,omitempty"`
	Message string `json:"message"`
}

type CSVReport struct {
	RowsRead            int                        `json:"rows_read"`
	RowsAccepted        int                        `json:"rows_accepted"`
	RowsRejected        int                        `json:"rows_rejected"`
	DuplicateRowsMerged int                        `json:"duplicate_rows_merged"`
	Dimension           analytics.Dimension        `json:"dimension"`
	HasSessions         bool                       `json:"has_sessions"`
	Totals              map[analytics.Metric]int64 `json:"totals"`
	DateFrom            string                     `json:"date_from"`
	DateTo              string                     `json:"date_to"`
	Errors              []RowError                 `json:"errors,omitempty"`
	Warnings            []string                   `json:"warnings,omitempty"`
}

type csvLayout struct {
	dateIndex      int
	dimension      analytics.Dimension
	dimensionIndex int
	metrics        map[analytics.Metric]int
}

func ParseCSV(r io.Reader) ([]ParsedRow, *CSVReport, error) {
	reader := csv.NewReader(io.LimitReader(r, MaxCSVBytes+1))
	reader.TrimLeadingSpace = true
	reader.ReuseRecord = true

	reader.FieldsPerRecord = -1

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, apperr.New(apperr.CodeInvalidCSV, 422, "The CSV file is empty.")
		}
		return nil, nil, apperr.New(apperr.CodeInvalidCSV, 422, "The CSV header could not be read.").WithCause(err)
	}

	layout, err := parseHeader(header)
	if err != nil {
		return nil, nil, err
	}

	report := &CSVReport{
		Dimension: layout.dimension,
		Totals:    map[analytics.Metric]int64{},
	}
	if _, ok := layout.metrics[analytics.MetricSessions]; ok {
		report.HasSessions = true
	}

	merged := make(map[string]*ParsedRow)
	var order []string

	for line := 2; ; line++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var parseErr *csv.ParseError
			if errors.As(err, &parseErr) {
				return nil, nil, apperr.New(apperr.CodeInvalidCSV, 422,
					fmt.Sprintf("The CSV file is malformed on line %d: %v", parseErr.Line, parseErr.Err))
			}
			return nil, nil, apperr.New(apperr.CodeInvalidCSV, 422, "The CSV file could not be read.").WithCause(err)
		}

		report.RowsRead++
		if report.RowsRead > MaxCSVRows {
			return nil, nil, apperr.New(apperr.CodeInvalidCSV, 422,
				fmt.Sprintf("The CSV file has more than %d rows.", MaxCSVRows))
		}
		if isBlank(record) {
			report.RowsRead--
			continue
		}

		row, rowErr := layout.parseRow(record, line)
		if rowErr != nil {
			report.RowsRejected++
			if len(report.Errors) < MaxReportedErrors {
				report.Errors = append(report.Errors, *rowErr)
			}
			continue
		}

		key := analytics.FormatDate(row.Date) + "\x1f" + row.DimensionValue
		if existing, ok := merged[key]; ok {
			existing.PageViews += row.PageViews
			existing.UniqueVisitors += row.UniqueVisitors
			existing.Sessions += row.Sessions
			report.DuplicateRowsMerged++
		} else {
			copied := row
			merged[key] = &copied
			order = append(order, key)
		}
		report.RowsAccepted++
	}

	if report.RowsAccepted == 0 {
		return nil, report, apperr.New(apperr.CodeInvalidCSV, 422,
			"The CSV file contained no usable rows.").WithDetail("errors", report.Errors)
	}

	rows := make([]ParsedRow, 0, len(order))
	for _, key := range order {
		rows = append(rows, *merged[key])
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].Date.Equal(rows[j].Date) {
			return rows[i].Date.Before(rows[j].Date)
		}
		return rows[i].DimensionValue < rows[j].DimensionValue
	})

	finalize(rows, report)
	return rows, report, nil
}

func parseHeader(header []string) (csvLayout, error) {
	layout := csvLayout{dateIndex: -1, dimensionIndex: -1, metrics: map[analytics.Metric]int{}}

	var unknown []string
	for i, raw := range header {
		name := canonicalColumn(raw)
		switch {
		case name == colDate:
			layout.dateIndex = i
		case metricColumns[name] != "":
			layout.metrics[metricColumns[name]] = i
		case dimensionColumns[name] != "":
			if layout.dimensionIndex >= 0 {
				return csvLayout{}, apperr.New(apperr.CodeInvalidCSV, 422, fmt.Sprintf(
					"The file has more than one dimension column (%s and %s). Upload one dimension per file so each number can be attributed unambiguously.",
					layout.dimension, dimensionColumns[name]))
			}
			layout.dimension = dimensionColumns[name]
			layout.dimensionIndex = i
		default:
			unknown = append(unknown, raw)
		}
	}

	if layout.dateIndex < 0 {
		return csvLayout{}, apperr.New(apperr.CodeInvalidCSV, 422,
			"The CSV file must have a \"date\" column.")
	}
	if len(layout.metrics) == 0 {
		return csvLayout{}, apperr.New(apperr.CodeInvalidCSV, 422,
			"The CSV file must have at least one of the columns page_views, unique_visitors or sessions.")
	}
	if len(unknown) > 0 {
		return csvLayout{}, apperr.New(apperr.CodeInvalidCSV, 422, fmt.Sprintf(
			"The CSV file has unrecognised columns: %s. Remove them or rename them to a supported column.",
			strings.Join(unknown, ", ")))
	}
	if layout.dimension == "" {
		layout.dimension = analytics.DimensionTotal
	}
	return layout, nil
}

func canonicalColumn(raw string) string {
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff")))
	name = strings.ReplaceAll(name, "-", "_")
	if alias, ok := columnAliases[name]; ok {
		return alias
	}
	return name
}

func (l csvLayout) parseRow(record []string, line int) (ParsedRow, *RowError) {
	value := func(index int) string {
		if index < 0 || index >= len(record) {
			return ""
		}
		return strings.TrimSpace(record[index])
	}

	rawDate := value(l.dateIndex)
	date, err := parseCSVDate(rawDate)
	if err != nil {
		return ParsedRow{}, &RowError{Line: line, Column: colDate, Message: err.Error()}
	}

	row := ParsedRow{Date: date, Dimension: l.dimension, Quality: analytics.QualityExact}
	if l.dimensionIndex >= 0 {
		row.DimensionValue = normalizeDimensionValue(l.dimension, value(l.dimensionIndex))
	}

	for metric, index := range l.metrics {
		parsed, err := parseCount(value(index))
		if err != nil {
			return ParsedRow{}, &RowError{Line: line, Column: string(metric), Message: err.Error()}
		}
		switch metric {
		case analytics.MetricPageViews:
			row.PageViews = parsed
		case analytics.MetricUniqueVisitors:
			row.UniqueVisitors = parsed
		case analytics.MetricSessions:
			row.Sessions = parsed
		}
	}
	return row, nil
}

var acceptedDateLayouts = []string{"2006-01-02", time.RFC3339, "2006/01/02", "02/01/2006"}

func parseCSVDate(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, errors.New("date is required")
	}
	for _, layout := range acceptedDateLayouts {
		if parsed, err := time.Parse(layout, raw); err == nil {
			utc := parsed.UTC()
			return time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date in YYYY-MM-DD format", raw)
}

func parseCount(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}

	cleaned := strings.ReplaceAll(strings.ReplaceAll(raw, ",", ""), " ", "")
	parsed, err := strconv.ParseInt(cleaned, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a whole number", raw)
	}
	if parsed < 0 {
		return 0, fmt.Errorf("%q is negative", raw)
	}
	return parsed, nil
}

func normalizeDimensionValue(dim analytics.Dimension, raw string) string {
	value := strings.TrimSpace(raw)
	switch dim {
	case analytics.DimensionPath:
		if value == "" {
			return ""
		}
		if idx := strings.IndexAny(value, "?#"); idx >= 0 {
			value = value[:idx]
		}
		if !strings.HasPrefix(value, "/") {
			value = "/" + value
		}
		if len(value) > 1 {
			value = strings.TrimRight(value, "/")
			if value == "" {
				value = "/"
			}
		}
	case analytics.DimensionCountry:
		value = strings.ToUpper(value)
	case analytics.DimensionReferrer:
		value = strings.TrimPrefix(strings.ToLower(value), "www.")
	}
	const maxDimensionValueLength = 512
	if len(value) > maxDimensionValueLength {
		value = value[:maxDimensionValueLength]
	}
	return value
}

func finalize(rows []ParsedRow, report *CSVReport) {
	var suspiciousVisitorRows int
	for _, row := range rows {
		report.Totals[analytics.MetricPageViews] += row.PageViews
		report.Totals[analytics.MetricUniqueVisitors] += row.UniqueVisitors
		report.Totals[analytics.MetricSessions] += row.Sessions
		if row.UniqueVisitors > row.PageViews && row.PageViews > 0 {
			suspiciousVisitorRows++
		}
	}

	report.DateFrom = analytics.FormatDate(rows[0].Date)
	report.DateTo = analytics.FormatDate(rows[len(rows)-1].Date)

	if report.DuplicateRowsMerged > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"%d duplicate rows were merged by summing their metrics.", report.DuplicateRowsMerged))
	}
	if suspiciousVisitorRows > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"%d rows report more unique visitors than page views, which is not possible for real traffic. The values were imported unchanged.",
			suspiciousVisitorRows))
	}
	if !report.HasSessions {
		report.Warnings = append(report.Warnings,
			"The file has no sessions column, so sessions are reported as unsupported for these dates rather than as zero.")
	}
	if report.Dimension != analytics.DimensionTotal {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"The file breaks traffic down by %s. Daily totals are derived by summing those rows and are marked estimated, because a partial breakdown would understate the day.",
			report.Dimension))
	}
}

func isBlank(record []string) bool {
	for _, field := range record {
		if strings.TrimSpace(field) != "" {
			return false
		}
	}
	return true
}
