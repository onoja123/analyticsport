package imports

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/providers"
)

type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"

	StatusCompletedWithErrors Status = "completed_with_errors"
	StatusCompleted           Status = "completed"
	StatusFailed              Status = "failed"
	StatusCancelled           Status = "cancelled"
)

func (s Status) Terminal() bool {
	switch s {
	case StatusCompleted, StatusCompletedWithErrors, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

type Kind string

const (
	KindProvider Kind = "provider"
	KindCSV      Kind = "csv"
)

type Stage string

const (
	StageQueued      Stage = "queued"
	StageFetching    Stage = "fetching"
	StageNormalizing Stage = "normalizing"
	StagePersisting  Stage = "persisting"
	StageAggregating Stage = "aggregating"
	StageReconciling Stage = "reconciling"
	StageDone        Stage = "done"
)

type Import struct {
	ID                   uuid.UUID
	ProjectID            uuid.UUID
	ProviderConnectionID *uuid.UUID
	Provider             providers.Name
	SourceProjectID      string
	SourceProjectName    string
	Kind                 Kind
	Status               Status
	CancelRequested      bool
	DateFrom             *time.Time
	DateTo               *time.Time
	Dimensions           []analytics.Dimension
	Stage                Stage
	Attempt              int

	RecordsDiscovered int64
	RecordsImported   int64
	RecordsSkipped    int64
	RecordsFailed     int64

	Checkpoint     string
	Reconciliation *Reconciliation
	Warnings       []string
	ErrorCode      string
	ErrorMessage   string
	RawObjectKey   string

	StartedAt   *time.Time
	CompletedAt *time.Time
	CreatedBy   *uuid.UUID
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (i *Import) Range() (analytics.DateRange, bool) {
	if i.DateFrom == nil || i.DateTo == nil {
		return analytics.DateRange{}, false
	}
	return analytics.DateRange{From: *i.DateFrom, To: *i.DateTo}, true
}

type Progress struct {
	Percent           int   `json:"percent"`
	Stage             Stage `json:"stage"`
	RecordsDiscovered int64 `json:"records_discovered"`
	RecordsImported   int64 `json:"records_imported"`
	RecordsSkipped    int64 `json:"records_skipped"`
	RecordsFailed     int64 `json:"records_failed"`
}

var stageWeights = map[Stage]int{
	StageQueued:      0,
	StageFetching:    5,
	StageNormalizing: 70,
	StagePersisting:  75,
	StageAggregating: 90,
	StageReconciling: 96,
	StageDone:        100,
}

func (i *Import) Progress() Progress {
	p := Progress{
		Stage:             i.Stage,
		RecordsDiscovered: i.RecordsDiscovered,
		RecordsImported:   i.RecordsImported,
		RecordsSkipped:    i.RecordsSkipped,
		RecordsFailed:     i.RecordsFailed,
	}

	switch {
	case i.Status.Terminal():
		p.Percent = 100
	case i.Stage == StageFetching && i.DateFrom != nil && i.DateTo != nil:
		p.Percent = stageWeights[StageFetching] + int(float64(stageWeights[StageNormalizing]-stageWeights[StageFetching])*i.fetchFraction())
	default:
		p.Percent = stageWeights[i.Stage]
	}
	return p
}

func (i *Import) fetchFraction() float64 {
	r, ok := i.Range()
	if !ok {
		return 0
	}
	if i.Checkpoint == "" {
		return 0
	}
	reached, err := analytics.ParseDate(i.Checkpoint)
	if err != nil {
		return 0
	}
	total := float64(r.Days())
	done := float64(int(reached.Sub(r.From).Hours()/24) + 1)
	if total <= 0 {
		return 0
	}
	return min(max(done/total, 0), 1)
}

type Reconciliation struct {
	SourceReported map[analytics.Metric]int64 `json:"source_reported"`
	Imported       map[analytics.Metric]int64 `json:"imported"`
	Difference     map[analytics.Metric]int64 `json:"difference"`

	DiscrepancyPercent map[analytics.Metric]float64 `json:"discrepancy_percent"`

	UnsupportedMetrics []analytics.Metric `json:"unsupported_metrics,omitempty"`
	Summary            string             `json:"summary"`
	Matched            bool               `json:"matched"`
}

const (
	MaxImportRangeDays = 1100

	MaxWarnings = 50
)

func ValidateRange(from, to time.Time, now time.Time) (analytics.DateRange, error) {
	if from.After(to) {
		return analytics.DateRange{}, apperr.Validation("The start date must not be after the end date.")
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if to.After(today) {
		to = today
	}
	if from.After(to) {
		return analytics.DateRange{}, apperr.Validation("The start date is in the future.")
	}
	r := analytics.DateRange{From: from, To: to}
	if r.Days() > MaxImportRangeDays {
		return analytics.DateRange{}, apperr.Validation(
			fmt.Sprintf("An import may cover at most %d days; the request covers %d.", MaxImportRangeDays, r.Days()))
	}
	return r, nil
}
