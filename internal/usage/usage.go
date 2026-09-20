package usage

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/database"
)

type Counters struct {
	EventsReceived int64
	EventsStored   int64
	EventsRejected int64
	ImportsStarted int64
	ExportsCreated int64
}

func (c Counters) isZero() bool {
	return c == Counters{}
}

type Recorder struct {
	db database.DB
}

func NewRecorder(db database.DB) *Recorder { return &Recorder{db: db} }

func (r *Recorder) Add(ctx context.Context, orgID uuid.UUID, day time.Time, c Counters) error {
	if c.isZero() {
		return nil
	}
	_, err := r.db.Exec(ctx,
		`INSERT INTO usage_daily (organization_id, date, events_received, events_stored, events_rejected, imports_started, exports_created)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (organization_id, date) DO UPDATE SET
			events_received = usage_daily.events_received + EXCLUDED.events_received,
			events_stored   = usage_daily.events_stored   + EXCLUDED.events_stored,
			events_rejected = usage_daily.events_rejected + EXCLUDED.events_rejected,
			imports_started = usage_daily.imports_started + EXCLUDED.imports_started,
			exports_created = usage_daily.exports_created + EXCLUDED.exports_created,
			updated_at = NOW()`,
		orgID, day, c.EventsReceived, c.EventsStored, c.EventsRejected, c.ImportsStarted, c.ExportsCreated)
	if err != nil {
		return fmt.Errorf("record usage: %w", err)
	}
	return nil
}

type DailyUsage struct {
	Date           time.Time `json:"date"`
	EventsReceived int64     `json:"events_received"`
	EventsStored   int64     `json:"events_stored"`
	EventsRejected int64     `json:"events_rejected"`
	ImportsStarted int64     `json:"imports_started"`
	ExportsCreated int64     `json:"exports_created"`
}

type Summary struct {
	From  time.Time    `json:"from"`
	To    time.Time    `json:"to"`
	Total DailyUsage   `json:"total"`
	Days  []DailyUsage `json:"days"`
}

func (r *Recorder) Summary(ctx context.Context, orgID uuid.UUID, from, to time.Time) (*Summary, error) {
	rows, err := r.db.Query(ctx,
		`SELECT date, events_received, events_stored, events_rejected, imports_started, exports_created
		 FROM usage_daily
		 WHERE organization_id = $1 AND date BETWEEN $2 AND $3
		 ORDER BY date ASC`,
		orgID, from, to)
	if err != nil {
		return nil, fmt.Errorf("query usage: %w", err)
	}
	defer rows.Close()

	summary := &Summary{From: from, To: to}
	for rows.Next() {
		var d DailyUsage
		if err := rows.Scan(&d.Date, &d.EventsReceived, &d.EventsStored, &d.EventsRejected,
			&d.ImportsStarted, &d.ExportsCreated); err != nil {
			return nil, fmt.Errorf("scan usage row: %w", err)
		}
		summary.Days = append(summary.Days, d)
		summary.Total.EventsReceived += d.EventsReceived
		summary.Total.EventsStored += d.EventsStored
		summary.Total.EventsRejected += d.EventsRejected
		summary.Total.ImportsStarted += d.ImportsStarted
		summary.Total.ExportsCreated += d.ExportsCreated
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage rows: %w", err)
	}
	return summary, nil
}
