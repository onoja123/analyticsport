package analytics

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onoja123/analyticsport/internal/database"
)

type Aggregator struct {
	pool *database.Pool
}

func NewAggregator(pool *database.Pool) *Aggregator { return &Aggregator{pool: pool} }

func (a *Aggregator) Recompute(ctx context.Context, projectID uuid.UUID, origin DataOrigin, r DateRange) error {
	return a.pool.InTx(ctx, func(tx pgx.Tx) error {
		if err := a.recomputeDaily(ctx, tx, projectID, origin, r); err != nil {
			return err
		}
		for _, dim := range BreakdownDimensions() {
			spec, err := LookupSpec(dim)
			if err != nil {
				return err
			}
			if err := a.recomputeDimension(ctx, tx, projectID, origin, r, spec); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *Aggregator) recomputeDaily(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, origin DataOrigin, r DateRange) error {
	if _, err := tx.Exec(ctx,
		`DELETE FROM analytics_daily WHERE project_id = $1 AND data_origin = $2 AND date BETWEEN $3 AND $4`,
		projectID, origin, r.From, r.To); err != nil {
		return fmt.Errorf("clear daily aggregates: %w", err)
	}

	var query string
	if origin == OriginTracked {
		query = `
			INSERT INTO analytics_daily
				(project_id, date, data_origin, page_views, unique_visitors, sessions, quality, sessions_quality, updated_at)
			SELECT project_id, local_date, $2,
			       COUNT(*) FILTER (WHERE event_type = 'page_view'),
			       COUNT(DISTINCT visitor_id),
			       COUNT(DISTINCT session_id),
			       'exact', 'exact', NOW()
			FROM analytics_events
			WHERE project_id = $1 AND data_origin = $2 AND local_date BETWEEN $3 AND $4
			GROUP BY project_id, local_date`
	} else {
		query = `
			INSERT INTO analytics_daily
				(project_id, date, data_origin, page_views, unique_visitors, sessions, quality, sessions_quality, updated_at)
			SELECT project_id, fact_date, $2,
			       SUM(page_views),
			       SUM(unique_visitors),
			       COALESCE(SUM(sessions) FILTER (WHERE sessions_supported), 0),
			       ` + worstQualityExpr + `,
			       CASE WHEN bool_or(sessions_supported) THEN 'exact' ELSE 'unsupported' END,
			       NOW()
			FROM imported_facts
			WHERE project_id = $1 AND fact_date BETWEEN $3 AND $4 AND dimension = 'total'
			GROUP BY project_id, fact_date`
	}

	if _, err := tx.Exec(ctx, query, projectID, origin, r.From, r.To); err != nil {
		return fmt.Errorf("rebuild daily aggregates: %w", err)
	}
	return nil
}

const worstQualityExpr = `
	CASE WHEN bool_or(quality = 'unsupported') THEN 'unsupported'
	     WHEN bool_or(quality = 'partial')     THEN 'partial'
	     WHEN bool_or(quality = 'estimated')   THEN 'estimated'
	     ELSE 'exact' END`

func (a *Aggregator) recomputeDimension(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, origin DataOrigin, r DateRange, spec Spec) error {
	deleteStmt := fmt.Sprintf(
		`DELETE FROM %s WHERE project_id = $1 AND data_origin = $2 AND date BETWEEN $3 AND $4`, spec.Table)

	if _, err := tx.Exec(ctx, deleteStmt, projectID, origin, r.From, r.To); err != nil {
		return fmt.Errorf("clear %s: %w", spec.Table, err)
	}

	var insertStmt string
	if origin == OriginTracked {
		insertStmt = fmt.Sprintf(`
			INSERT INTO %s (project_id, date, data_origin, %s, page_views, unique_visitors, quality, updated_at)
			SELECT project_id, local_date, $2, %s,
			       COUNT(*) FILTER (WHERE event_type = 'page_view'),
			       COUNT(DISTINCT visitor_id),
			       'exact', NOW()
			FROM analytics_events
			WHERE project_id = $1 AND data_origin = $2 AND local_date BETWEEN $3 AND $4
			GROUP BY project_id, local_date, %s`,
			spec.Table, spec.Column, spec.EventColumn, spec.EventColumn)
	} else {
		insertStmt = fmt.Sprintf(`
			INSERT INTO %s (project_id, date, data_origin, %s, page_views, unique_visitors, quality, updated_at)
			SELECT project_id, fact_date, $2, dimension_value,
			       SUM(page_views), SUM(unique_visitors), %s, NOW()
			FROM imported_facts
			WHERE project_id = $1 AND fact_date BETWEEN $3 AND $4 AND dimension = $5
			GROUP BY project_id, fact_date, dimension_value`,
			spec.Table, spec.Column, worstQualityExpr)
	}

	args := []any{projectID, origin, r.From, r.To}
	if origin == OriginImported {
		args = append(args, string(spec.Dimension))
	}

	if _, err := tx.Exec(ctx, insertStmt, args...); err != nil {
		return fmt.Errorf("rebuild %s: %w", spec.Table, err)
	}

	return nil
}
