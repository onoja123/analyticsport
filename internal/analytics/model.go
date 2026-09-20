package analytics

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
)

type DataOrigin string

const (
	OriginImported DataOrigin = "imported"
	OriginTracked  DataOrigin = "tracked"
)

func ParseDataOrigin(raw string) (DataOrigin, error) {
	switch DataOrigin(raw) {
	case OriginImported:
		return OriginImported, nil
	case OriginTracked:
		return OriginTracked, nil
	default:
		return "", apperr.Validation(fmt.Sprintf("Data origin must be one of imported, tracked (got %q).", raw))
	}
}

type EventType string

const (
	EventPageView EventType = "page_view"
	EventCustom   EventType = "custom"
)

func ParseEventType(raw string) (EventType, error) {
	switch EventType(raw) {
	case EventPageView:
		return EventPageView, nil
	case EventCustom:
		return EventCustom, nil
	default:
		return "", apperr.Validation(fmt.Sprintf("Event type must be one of page_view, custom (got %q).", raw))
	}
}

const ProviderAnalyticsPort = "analyticsport"

type Event struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	Timestamp time.Time
	LocalDate time.Time

	EventType EventType
	EventName string

	Path         string
	URL          string
	Hostname     string
	Referrer     string
	ReferrerHost string

	Country string
	Region  string
	City    string

	DeviceType     string
	Browser        string
	BrowserVersion string
	OS             string

	ScreenWidth  *int
	ScreenHeight *int
	Language     string
	ClientTZ     string

	SessionID string
	VisitorID string

	Source   string
	Medium   string
	Campaign string

	Origin          DataOrigin
	Provider        string
	SourceProjectID string
	ProviderEventID string
	ImportID        *uuid.UUID

	DedupeKey string

	Metadata map[string]any
}

type Metric string

const (
	MetricPageViews      Metric = "page_views"
	MetricUniqueVisitors Metric = "unique_visitors"
	MetricSessions       Metric = "sessions"
)

func AllMetrics() []Metric {
	return []Metric{MetricPageViews, MetricUniqueVisitors, MetricSessions}
}

func ParseMetric(raw string) (Metric, error) {
	for _, m := range AllMetrics() {
		if Metric(raw) == m {
			return m, nil
		}
	}
	return "", apperr.New(apperr.CodeUnsupportedMetric, 422,
		fmt.Sprintf("Metric must be one of page_views, unique_visitors, sessions (got %q).", raw))
}

type Quality string

const (
	QualityExact Quality = "exact"

	QualityEstimated Quality = "estimated"

	QualityPartial Quality = "partial"

	QualityUnsupported Quality = "unsupported"
)

var qualityRank = map[Quality]int{
	QualityExact:       0,
	QualityEstimated:   1,
	QualityPartial:     2,
	QualityUnsupported: 3,
}

func WorstQuality(qualities ...Quality) Quality {
	worst := QualityExact
	for _, q := range qualities {
		if q == "" {
			continue
		}
		if qualityRank[q] > qualityRank[worst] {
			worst = q
		}
	}
	return worst
}

type MetricValue struct {
	Value   int64   `json:"value"`
	Quality Quality `json:"quality"`
}

type Granularity string

const (
	GranularityDay   Granularity = "day"
	GranularityWeek  Granularity = "week"
	GranularityMonth Granularity = "month"
)

func ParseGranularity(raw string) (Granularity, error) {
	switch Granularity(raw) {
	case GranularityDay, "":
		return GranularityDay, nil
	case GranularityWeek:
		return GranularityWeek, nil
	case GranularityMonth:
		return GranularityMonth, nil
	default:
		return "", apperr.Validation(fmt.Sprintf("Granularity must be one of day, week, month (got %q).", raw))
	}
}

func (g Granularity) truncFunc() string {
	switch g {
	case GranularityWeek:
		return "week"
	case GranularityMonth:
		return "month"
	default:
		return "day"
	}
}

type DateRange struct {
	From time.Time
	To   time.Time
}

const (
	dateLayout = "2006-01-02"

	MaxRangeDays = 1100
)

func ParseDate(raw string) (time.Time, error) {
	t, err := time.Parse(dateLayout, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, apperr.Validation(fmt.Sprintf("Date %q must use the YYYY-MM-DD format.", raw))
	}
	return t, nil
}

func FormatDate(t time.Time) string { return t.Format(dateLayout) }

func NewDateRange(from, to string, loc *time.Location, now time.Time) (DateRange, error) {
	const defaultWindowDays = 29

	today := startOfDay(now.In(loc))
	r := DateRange{From: today.AddDate(0, 0, -defaultWindowDays), To: today}

	if to != "" {
		parsed, err := ParseDate(to)
		if err != nil {
			return DateRange{}, err
		}
		r.To = parsed
	}
	if from != "" {
		parsed, err := ParseDate(from)
		if err != nil {
			return DateRange{}, err
		}
		r.From = parsed
	} else if to != "" {
		r.From = r.To.AddDate(0, 0, -defaultWindowDays)
	}

	if r.From.After(r.To) {
		return DateRange{}, apperr.Validation("The start date must not be after the end date.")
	}
	if r.Days() > MaxRangeDays {
		return DateRange{}, apperr.Validation(fmt.Sprintf("The requested range covers %d days; the maximum is %d.", r.Days(), MaxRangeDays))
	}
	return r, nil
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func (r DateRange) Days() int {
	return int(r.To.Sub(r.From).Hours()/24) + 1
}

func (r DateRange) IsSingleDay() bool { return r.Days() == 1 }
