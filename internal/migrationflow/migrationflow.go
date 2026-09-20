package migrationflow

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/providers"
)

type Status string

const (
	StatusPlanning  Status = "planning"
	StatusImporting Status = "importing"
	StatusTracking  Status = "tracking"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
)

func (s Status) Active() bool {
	switch s {
	case StatusPlanning, StatusImporting, StatusTracking:
		return true
	default:
		return false
	}
}

func ParseStatus(raw string) (Status, error) {
	switch Status(raw) {
	case StatusPlanning, StatusImporting, StatusTracking, StatusCompleted, StatusFailed:
		return Status(raw), nil
	default:
		return "", apperr.Validation(fmt.Sprintf(
			"Status must be one of planning, importing, tracking, completed, failed (got %q).", raw))
	}
}

var allowedTransitions = map[Status][]Status{
	StatusPlanning:  {StatusImporting, StatusTracking, StatusFailed},
	StatusImporting: {StatusTracking, StatusPlanning, StatusFailed},
	StatusTracking:  {StatusCompleted, StatusFailed, StatusImporting},
	StatusCompleted: {},
	StatusFailed:    {StatusPlanning},
}

func (s Status) canTransitionTo(next Status) bool {
	for _, candidate := range allowedTransitions[s] {
		if candidate == next {
			return true
		}
	}
	return s == next
}

type Migration struct {
	ID                      uuid.UUID
	ProjectID               uuid.UUID
	SourceProvider          providers.Name
	DestinationProvider     providers.Name
	SourceConnectionID      *uuid.UUID
	DestinationConnectionID *uuid.UUID

	MigrationAt        *time.Time
	Status             Status
	ImportID           *uuid.UUID
	TrackingVerifiedAt *time.Time
	Notes              string
	CreatedBy          *uuid.UUID
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

type Report struct {
	Migration           *Migration `json:"migration"`
	HistoryImported     bool       `json:"history_imported"`
	ImportedPageViews   int64      `json:"imported_page_views"`
	TrackedPageViews    int64      `json:"tracked_page_views"`
	TrackingStatus      string     `json:"tracking_status"`
	FirstTrackedEvent   *time.Time `json:"first_tracked_event_at"`
	AnalyticsContinuity bool       `json:"analytics_continuity"`

	Warnings []string `json:"warnings,omitempty"`

	Gap *Gap `json:"gap,omitempty"`
}

type Gap struct {
	From string `json:"from"`
	To   string `json:"to"`
	Days int    `json:"days"`
}
