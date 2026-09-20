package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

func DedupeKeyForProviderEvent(provider, providerEventID string) string {
	return crypto.HashHex("event", provider, providerEventID)
}

func DedupeKeyForTrackedEvent(visitorID, sessionID, path string, eventType EventType, eventName string, at time.Time) string {
	return crypto.HashHex("tracked", visitorID, sessionID, path, string(eventType), eventName,
		strconv.FormatInt(at.Truncate(time.Second).Unix(), 10))
}

type EventStore struct {
	db database.DB
}

func NewEventStore(db database.DB) *EventStore { return &EventStore{db: db} }

var eventColumns = []string{
	"id", "project_id", "occurred_at", "local_date", "event_type", "event_name", "path", "url",
	"referrer", "referrer_host", "hostname", "country", "region", "city", "device_type", "browser",
	"browser_version", "os", "screen_width", "screen_height", "language", "client_timezone",
	"session_id", "visitor_id", "utm_source", "utm_medium", "utm_campaign", "data_origin",
	"source_provider", "source_project_id", "source_record_id", "import_id", "dedupe_key", "metadata",
}

func (s *EventStore) InsertBatch(ctx context.Context, events []Event) (int64, error) {
	if len(events) == 0 {
		return 0, nil
	}

	args := make([]any, 0, len(events)*len(eventColumns))
	placeholders := make([]string, 0, len(events))

	for _, e := range events {
		metadata, err := json.Marshal(orEmptyMap(e.Metadata))
		if err != nil {
			return 0, fmt.Errorf("encode event metadata: %w", err)
		}
		row := []any{
			e.ID, e.ProjectID, e.Timestamp, e.LocalDate, string(e.EventType), e.EventName, e.Path, e.URL,
			e.Referrer, e.ReferrerHost, e.Hostname, e.Country, e.Region, e.City, e.DeviceType, e.Browser,
			e.BrowserVersion, e.OS, e.ScreenWidth, e.ScreenHeight, e.Language, e.ClientTZ,
			e.SessionID, e.VisitorID, e.Source, e.Medium, e.Campaign, string(e.Origin),
			e.Provider, e.SourceProjectID, e.ProviderEventID, e.ImportID, e.DedupeKey, metadata,
		}
		group := make([]string, len(row))
		for i := range row {
			group[i] = "$" + strconv.Itoa(len(args)+i+1)
		}
		args = append(args, row...)
		placeholders = append(placeholders, "("+strings.Join(group, ",")+")")
	}

	query := fmt.Sprintf(
		`INSERT INTO analytics_events (%s) VALUES %s ON CONFLICT (project_id, dedupe_key) DO NOTHING`,
		strings.Join(eventColumns, ", "), strings.Join(placeholders, ", "))

	tag, err := s.db.Exec(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("insert analytics events: %w", err)
	}
	return tag.RowsAffected(), nil
}

func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

type DistinctTotals struct {
	Visitors int64
	Sessions int64
}

func (s *EventStore) DistinctTotals(ctx context.Context, projectID uuid.UUID, r DateRange) (DistinctTotals, error) {
	var out DistinctTotals
	err := s.db.QueryRow(ctx,
		`SELECT COUNT(DISTINCT visitor_id), COUNT(DISTINCT session_id)
		 FROM analytics_events
		 WHERE project_id = $1 AND data_origin = $2 AND local_date BETWEEN $3 AND $4`,
		projectID, OriginTracked, r.From, r.To).Scan(&out.Visitors, &out.Sessions)
	if err != nil {
		return DistinctTotals{}, fmt.Errorf("count distinct visitors: %w", err)
	}
	return out, nil
}

func (s *EventStore) DeleteBefore(ctx context.Context, projectID uuid.UUID, cutoff time.Time, batchSize int) (int64, error) {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM analytics_events WHERE ctid IN (
			SELECT ctid FROM analytics_events
			WHERE project_id = $1 AND local_date < $2
			LIMIT $3
		)`, projectID, cutoff, batchSize)
	if err != nil {
		return 0, fmt.Errorf("delete expired events: %w", err)
	}
	return tag.RowsAffected(), nil
}

type ExportRow struct {
	Timestamp    time.Time
	LocalDate    time.Time
	EventType    string
	EventName    string
	Path         string
	Referrer     string
	ReferrerHost string
	Country      string
	DeviceType   string
	Browser      string
	OS           string
	SessionID    string
	VisitorID    string
	Origin       string
	Provider     string
}

func (s *EventStore) StreamEvents(ctx context.Context, projectID uuid.UUID, r DateRange, batchSize int, fn func(ExportRow) error) error {
	var (
		lastTime time.Time
		lastID   uuid.UUID
		first    = true
	)

	for {
		var (
			rows pgx.Rows
			err  error
		)
		if first {
			rows, err = s.db.Query(ctx,
				`SELECT occurred_at, id, local_date, event_type, event_name, path, referrer, referrer_host,
				        country, device_type, browser, os, session_id, visitor_id, data_origin, source_provider
				 FROM analytics_events
				 WHERE project_id = $1 AND local_date BETWEEN $2 AND $3
				 ORDER BY occurred_at ASC, id ASC
				 LIMIT $4`, projectID, r.From, r.To, batchSize)
		} else {
			rows, err = s.db.Query(ctx,
				`SELECT occurred_at, id, local_date, event_type, event_name, path, referrer, referrer_host,
				        country, device_type, browser, os, session_id, visitor_id, data_origin, source_provider
				 FROM analytics_events
				 WHERE project_id = $1 AND local_date BETWEEN $2 AND $3 AND (occurred_at, id) > ($4, $5)
				 ORDER BY occurred_at ASC, id ASC
				 LIMIT $6`, projectID, r.From, r.To, lastTime, lastID, batchSize)
		}
		if err != nil {
			return fmt.Errorf("query events for export: %w", err)
		}

		count := 0
		for rows.Next() {
			var (
				row ExportRow
				id  uuid.UUID
			)
			if err := rows.Scan(&row.Timestamp, &id, &row.LocalDate, &row.EventType, &row.EventName,
				&row.Path, &row.Referrer, &row.ReferrerHost, &row.Country, &row.DeviceType,
				&row.Browser, &row.OS, &row.SessionID, &row.VisitorID, &row.Origin, &row.Provider); err != nil {
				rows.Close()
				return fmt.Errorf("scan event for export: %w", err)
			}
			if err := fn(row); err != nil {
				rows.Close()
				return err
			}
			lastTime, lastID = row.Timestamp, id
			count++
		}
		iterErr := rows.Err()
		rows.Close()
		if iterErr != nil {
			return fmt.Errorf("iterate events for export: %w", iterErr)
		}

		first = false
		if count < batchSize {
			return nil
		}
	}
}
