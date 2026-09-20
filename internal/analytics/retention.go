package analytics

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/database"
)

type Retention struct {
	pool *database.Pool
}

func NewRetention(pool *database.Pool) *Retention { return &Retention{pool: pool} }

type ProjectRetention struct {
	ProjectID uuid.UUID
	Days      int
	Timezone  string
}

func (r *Retention) Policies(ctx context.Context) ([]ProjectRetention, error) {
	rows, err := r.pool.Query(ctx,
		`SELECT id, retention_days, timezone FROM projects WHERE retention_days IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("query retention policies: %w", err)
	}
	defer rows.Close()

	var out []ProjectRetention
	for rows.Next() {
		var p ProjectRetention
		if err := rows.Scan(&p.ProjectID, &p.Days, &p.Timezone); err != nil {
			return nil, fmt.Errorf("scan retention policy: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate retention policies: %w", err)
	}
	return out, nil
}

type SweepResult struct {
	Events     int64
	Facts      int64
	Aggregates int64
}

func dimensionTablesForSweep() []string {
	tables := []string{"analytics_daily"}
	for _, dim := range BreakdownDimensions() {
		spec, err := LookupSpec(dim)
		if err != nil {
			continue
		}
		tables = append(tables, spec.Table)
	}
	return tables
}

const eventDeleteBatch = 10000

func (r *Retention) Sweep(ctx context.Context, projectID uuid.UUID, cutoff time.Time) (SweepResult, error) {
	var result SweepResult

	events := NewEventStore(r.pool)
	for {
		deleted, err := events.DeleteBefore(ctx, projectID, cutoff, eventDeleteBatch)
		if err != nil {
			return result, err
		}
		result.Events += deleted
		if deleted < eventDeleteBatch {
			break
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
	}

	tag, err := r.pool.Exec(ctx,
		`DELETE FROM imported_facts WHERE project_id = $1 AND fact_date < $2`, projectID, cutoff)
	if err != nil {
		return result, fmt.Errorf("delete expired imported facts: %w", err)
	}
	result.Facts = tag.RowsAffected()

	for _, table := range dimensionTablesForSweep() {
		tag, err := r.pool.Exec(ctx,
			fmt.Sprintf(`DELETE FROM %s WHERE project_id = $1 AND date < $2`, table), projectID, cutoff)
		if err != nil {
			return result, fmt.Errorf("delete expired rows from %s: %w", table, err)
		}
		result.Aggregates += tag.RowsAffected()
	}
	return result, nil
}
