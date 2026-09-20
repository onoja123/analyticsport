package analytics

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

type Fact struct {
	ProjectID       uuid.UUID
	ImportID        uuid.UUID
	Provider        string
	SourceProjectID string
	SourceRecordID  string
	Date            time.Time
	Dimension       Dimension
	DimensionValue  string

	PageViews      int64
	UniqueVisitors int64
	Sessions       int64

	SessionsSupported bool

	Quality Quality
}

func (f Fact) DedupeKey() string {
	return crypto.HashHex(
		"fact",
		f.ProjectID.String(),
		f.Provider,
		f.SourceProjectID,
		FormatDate(f.Date),
		string(f.Dimension),
		f.DimensionValue,
	)
}

type UpsertResult struct {
	Inserted int64
	Updated  int64
	Skipped  int64
}

func (r *UpsertResult) add(other UpsertResult) {
	r.Inserted += other.Inserted
	r.Updated += other.Updated
	r.Skipped += other.Skipped
}

type FactStore struct {
	db database.DB
}

func NewFactStore(db database.DB) *FactStore { return &FactStore{db: db} }

const MaxFactBatch = 1000

var factColumns = []string{
	"project_id", "import_id", "provider", "source_project_id", "source_record_id", "fact_date",
	"dimension", "dimension_value", "page_views", "unique_visitors", "sessions",
	"sessions_supported", "quality", "dedupe_key",
}

func (s *FactStore) Upsert(ctx context.Context, facts []Fact) (UpsertResult, error) {
	var total UpsertResult
	for start := 0; start < len(facts); start += MaxFactBatch {
		end := min(start+MaxFactBatch, len(facts))
		batch, err := s.upsertBatch(ctx, facts[start:end])
		if err != nil {
			return total, err
		}
		total.add(batch)
	}
	return total, nil
}

func (s *FactStore) upsertBatch(ctx context.Context, facts []Fact) (UpsertResult, error) {
	if len(facts) == 0 {
		return UpsertResult{}, nil
	}

	args := make([]any, 0, len(facts)*len(factColumns))
	placeholders := make([]string, 0, len(facts))
	for _, f := range facts {
		quality := f.Quality
		if quality == "" {
			quality = QualityExact
		}
		row := []any{
			f.ProjectID, f.ImportID, f.Provider, f.SourceProjectID, f.SourceRecordID, f.Date,
			string(f.Dimension), f.DimensionValue, f.PageViews, f.UniqueVisitors, f.Sessions,
			f.SessionsSupported, string(quality), f.DedupeKey(),
		}
		group := make([]string, len(row))
		for i := range row {
			group[i] = "$" + strconv.Itoa(len(args)+i+1)
		}
		args = append(args, row...)
		placeholders = append(placeholders, "("+strings.Join(group, ",")+")")
	}

	query := fmt.Sprintf(`
		INSERT INTO imported_facts (%s)
		VALUES %s
		ON CONFLICT (project_id, dedupe_key) DO UPDATE SET
			import_id = EXCLUDED.import_id,
			source_record_id = EXCLUDED.source_record_id,
			page_views = EXCLUDED.page_views,
			unique_visitors = EXCLUDED.unique_visitors,
			sessions = EXCLUDED.sessions,
			sessions_supported = EXCLUDED.sessions_supported,
			quality = EXCLUDED.quality,
			updated_at = NOW()
		WHERE imported_facts.page_views IS DISTINCT FROM EXCLUDED.page_views
		   OR imported_facts.unique_visitors IS DISTINCT FROM EXCLUDED.unique_visitors
		   OR imported_facts.sessions IS DISTINCT FROM EXCLUDED.sessions
		   OR imported_facts.sessions_supported IS DISTINCT FROM EXCLUDED.sessions_supported
		   OR imported_facts.quality IS DISTINCT FROM EXCLUDED.quality
		RETURNING (xmax = 0) AS inserted`,
		strings.Join(factColumns, ", "), strings.Join(placeholders, ", "))

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return UpsertResult{}, fmt.Errorf("upsert imported facts: %w", err)
	}
	defer rows.Close()

	var result UpsertResult
	for rows.Next() {
		var inserted bool
		if err := rows.Scan(&inserted); err != nil {
			return UpsertResult{}, fmt.Errorf("scan upsert result: %w", err)
		}
		if inserted {
			result.Inserted++
		} else {
			result.Updated++
		}
	}
	if err := rows.Err(); err != nil {
		return UpsertResult{}, fmt.Errorf("iterate upsert result: %w", err)
	}
	result.Skipped = int64(len(facts)) - result.Inserted - result.Updated
	return result, nil
}

type Totals struct {
	PageViews      int64
	UniqueVisitors int64
	Sessions       int64
	Rows           int64
}

func (s *FactStore) TotalsForImport(ctx context.Context, importID uuid.UUID) (Totals, error) {
	var t Totals
	err := s.db.QueryRow(ctx,
		`SELECT COALESCE(SUM(page_views), 0), COALESCE(SUM(unique_visitors), 0),
		        COALESCE(SUM(sessions) FILTER (WHERE sessions_supported), 0), COUNT(*)
		 FROM imported_facts
		 WHERE import_id = $1 AND dimension = $2`,
		importID, DimensionTotal).
		Scan(&t.PageViews, &t.UniqueVisitors, &t.Sessions, &t.Rows)
	if err != nil {
		return Totals{}, fmt.Errorf("sum imported facts: %w", err)
	}
	return t, nil
}

func (s *FactStore) DatesForImport(ctx context.Context, importID uuid.UUID) (*DateRange, error) {
	var from, to *time.Time
	err := s.db.QueryRow(ctx,
		`SELECT MIN(fact_date), MAX(fact_date) FROM imported_facts WHERE import_id = $1`, importID).
		Scan(&from, &to)
	if err != nil {
		return nil, fmt.Errorf("query import date range: %w", err)
	}
	if from == nil || to == nil {
		return nil, nil
	}
	return &DateRange{From: *from, To: *to}, nil
}
