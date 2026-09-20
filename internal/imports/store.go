package imports

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Store struct {
	db database.DB
}

func NewStore(db database.DB) *Store { return &Store{db: db} }

const importColumns = `id, project_id, provider_connection_id, provider, source_project_id,
	source_project_name, kind, status, cancel_requested, date_from, date_to, dimensions, stage,
	attempt, records_discovered, records_imported, records_skipped, records_failed, checkpoint,
	reconciliation, warnings, error_code, error_message, raw_object_key, started_at, completed_at,
	created_by, created_at, updated_at`

func (s *Store) Create(ctx context.Context, imp *Import) error {
	warnings, err := json.Marshal(orEmptySlice(imp.Warnings))
	if err != nil {
		return fmt.Errorf("encode import warnings: %w", err)
	}
	_, err = s.db.Exec(ctx,
		`INSERT INTO analytics_imports
			(id, project_id, provider_connection_id, provider, source_project_id, source_project_name,
			 kind, status, date_from, date_to, dimensions, stage, warnings, created_by, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15)`,
		imp.ID, imp.ProjectID, imp.ProviderConnectionID, string(imp.Provider), imp.SourceProjectID,
		imp.SourceProjectName, string(imp.Kind), string(imp.Status), imp.DateFrom, imp.DateTo,
		dimensionStrings(imp.Dimensions), string(imp.Stage), warnings, imp.CreatedBy, imp.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert import: %w", err)
	}
	return nil
}

func (s *Store) ByID(ctx context.Context, id uuid.UUID) (*Import, error) {
	row := s.db.QueryRow(ctx, `SELECT `+importColumns+` FROM analytics_imports WHERE id = $1`, id)
	imp, err := scanImport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Import")
		}
		return nil, err
	}
	return imp, nil
}

func (s *Store) ByProjectAndID(ctx context.Context, projectID, id uuid.UUID) (*Import, error) {
	row := s.db.QueryRow(ctx,
		`SELECT `+importColumns+` FROM analytics_imports WHERE project_id = $1 AND id = $2`, projectID, id)
	imp, err := scanImport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Import")
		}
		return nil, err
	}
	return imp, nil
}

func (s *Store) List(ctx context.Context, projectID uuid.UUID, p pagination.Params) (pagination.Page[*Import], error) {
	args := []any{projectID, p.Limit + 1}
	query := `SELECT ` + importColumns + ` FROM analytics_imports WHERE project_id = $1`
	if p.Cursor != nil {
		args = append(args, p.Cursor.CreatedAt, p.Cursor.ID)
		query += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $2`

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return pagination.Page[*Import]{}, fmt.Errorf("query imports: %w", err)
	}
	defer rows.Close()

	var out []*Import
	for rows.Next() {
		imp, err := scanImport(rows)
		if err != nil {
			return pagination.Page[*Import]{}, err
		}
		out = append(out, imp)
	}
	if err := rows.Err(); err != nil {
		return pagination.Page[*Import]{}, fmt.Errorf("iterate imports: %w", err)
	}

	return pagination.Build(out, p.Limit, func(i *Import) pagination.Cursor {
		return pagination.Cursor{CreatedAt: i.CreatedAt, ID: i.ID.String()}
	}), nil
}

func (s *Store) HasActive(ctx context.Context, projectID uuid.UUID, provider providers.Name) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx,
		`SELECT EXISTS (
			SELECT 1 FROM analytics_imports
			WHERE project_id = $1 AND provider = $2 AND status IN ('pending', 'running'))`,
		projectID, string(provider)).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check active imports: %w", err)
	}
	return exists, nil
}

func (s *Store) Claim(ctx context.Context, id uuid.UUID) (*Import, error) {
	row := s.db.QueryRow(ctx,
		`UPDATE analytics_imports
		 SET status = $2,
		     stage = $3,
		     attempt = attempt + 1,
		     started_at = COALESCE(started_at, NOW()),
		     error_code = '',
		     error_message = '',
		     updated_at = NOW()
		 WHERE id = $1 AND status IN ($4, $2) AND cancel_requested = FALSE
		 RETURNING `+importColumns,
		id, string(StatusRunning), string(StageFetching), string(StatusPending))
	imp, err := scanImport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return imp, nil
}

type ProgressUpdate struct {
	Stage             Stage
	Checkpoint        string
	RecordsDiscovered int64
	RecordsImported   int64
	RecordsSkipped    int64
	RecordsFailed     int64
	Warnings          []string
}

func (s *Store) AdvanceProgress(ctx context.Context, id uuid.UUID, u ProgressUpdate) error {
	warnings, err := json.Marshal(orEmptySlice(u.Warnings))
	if err != nil {
		return fmt.Errorf("encode import warnings: %w", err)
	}
	_, err = s.db.Exec(ctx,
		`UPDATE analytics_imports SET
			stage = $2,
			checkpoint = CASE WHEN $3 = '' THEN checkpoint ELSE $3 END,
			records_discovered = records_discovered + $4,
			records_imported = records_imported + $5,
			records_skipped = records_skipped + $6,
			records_failed = records_failed + $7,
			warnings = (
				SELECT COALESCE(jsonb_agg(value), '[]'::jsonb)
				FROM (
					SELECT value FROM jsonb_array_elements(warnings || $8::jsonb) LIMIT $9
				) AS combined
			),
			updated_at = NOW()
		 WHERE id = $1`,
		id, string(u.Stage), u.Checkpoint, u.RecordsDiscovered, u.RecordsImported,
		u.RecordsSkipped, u.RecordsFailed, warnings, MaxWarnings)
	if err != nil {
		return fmt.Errorf("update import progress: %w", err)
	}
	return nil
}

func (s *Store) SetStage(ctx context.Context, id uuid.UUID, stage Stage) error {
	_, err := s.db.Exec(ctx,
		`UPDATE analytics_imports SET stage = $2, updated_at = NOW() WHERE id = $1`, id, string(stage))
	if err != nil {
		return fmt.Errorf("update import stage: %w", err)
	}
	return nil
}

func (s *Store) SetRawObjectKey(ctx context.Context, id uuid.UUID, key string) error {
	_, err := s.db.Exec(ctx,
		`UPDATE analytics_imports SET raw_object_key = $2, updated_at = NOW() WHERE id = $1`, id, key)
	if err != nil {
		return fmt.Errorf("update import raw object key: %w", err)
	}
	return nil
}

func (s *Store) Finish(ctx context.Context, id uuid.UUID, status Status, rec *Reconciliation, errCode, errMessage string) error {
	var encoded []byte
	if rec != nil {
		raw, err := json.Marshal(rec)
		if err != nil {
			return fmt.Errorf("encode reconciliation: %w", err)
		}
		encoded = raw
	}
	_, err := s.db.Exec(ctx,
		`UPDATE analytics_imports SET
			status = $2,
			stage = $3,
			reconciliation = COALESCE($4, reconciliation),
			error_code = $5,
			error_message = $6,
			completed_at = NOW(),
			updated_at = NOW()
		 WHERE id = $1 AND status NOT IN ($7, $8)`,
		id, string(status), string(StageDone), encoded, errCode, truncateError(errMessage),
		string(StatusCompleted), string(StatusCancelled))
	if err != nil {
		return fmt.Errorf("finish import: %w", err)
	}
	return nil
}

func (s *Store) RequestCancel(ctx context.Context, projectID, id uuid.UUID) (*Import, error) {
	row := s.db.QueryRow(ctx,
		`UPDATE analytics_imports
		 SET cancel_requested = TRUE,
		     status = CASE WHEN status = $3 THEN $4 ELSE status END,
		     completed_at = CASE WHEN status = $3 THEN NOW() ELSE completed_at END,
		     updated_at = NOW()
		 WHERE project_id = $1 AND id = $2 AND status IN ($3, $5)
		 RETURNING `+importColumns,
		projectID, id, string(StatusPending), string(StatusCancelled), string(StatusRunning))
	imp, err := scanImport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.New(apperr.CodeImportNotCancellable, 409,
				"Only a pending or running import can be cancelled.")
		}
		return nil, err
	}
	return imp, nil
}

func (s *Store) CancelRequested(ctx context.Context, id uuid.UUID) (bool, error) {
	var requested bool
	err := s.db.QueryRow(ctx, `SELECT cancel_requested FROM analytics_imports WHERE id = $1`, id).Scan(&requested)
	if err != nil {
		if database.IsNoRows(err) {
			return false, apperr.NotFound("Import")
		}
		return false, fmt.Errorf("check import cancellation: %w", err)
	}
	return requested, nil
}

const maxStoredErrorLength = 1000

func truncateError(message string) string {
	if len(message) <= maxStoredErrorLength {
		return message
	}
	return message[:maxStoredErrorLength]
}

type scanner interface{ Scan(dest ...any) error }

func scanImport(row scanner) (*Import, error) {
	var (
		imp        Import
		dimensions []string
		rawRecon   []byte
		rawWarn    []byte
	)
	err := row.Scan(&imp.ID, &imp.ProjectID, &imp.ProviderConnectionID, &imp.Provider,
		&imp.SourceProjectID, &imp.SourceProjectName, &imp.Kind, &imp.Status, &imp.CancelRequested,
		&imp.DateFrom, &imp.DateTo, &dimensions, &imp.Stage, &imp.Attempt,
		&imp.RecordsDiscovered, &imp.RecordsImported, &imp.RecordsSkipped, &imp.RecordsFailed,
		&imp.Checkpoint, &rawRecon, &rawWarn, &imp.ErrorCode, &imp.ErrorMessage, &imp.RawObjectKey,
		&imp.StartedAt, &imp.CompletedAt, &imp.CreatedBy, &imp.CreatedAt, &imp.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, err
		}
		return nil, fmt.Errorf("scan import: %w", err)
	}

	for _, d := range dimensions {
		imp.Dimensions = append(imp.Dimensions, analytics.Dimension(d))
	}
	if len(rawRecon) > 0 {
		var rec Reconciliation
		if err := json.Unmarshal(rawRecon, &rec); err != nil {
			return nil, fmt.Errorf("decode reconciliation: %w", err)
		}
		imp.Reconciliation = &rec
	}
	if len(rawWarn) > 0 {
		if err := json.Unmarshal(rawWarn, &imp.Warnings); err != nil {
			return nil, fmt.Errorf("decode import warnings: %w", err)
		}
	}
	return &imp, nil
}

func dimensionStrings(dims []analytics.Dimension) []string {
	out := make([]string, 0, len(dims))
	for _, d := range dims {
		out = append(out, string(d))
	}
	return out
}

func orEmptySlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Store) SetReconciliation(ctx context.Context, id uuid.UUID, rec *Reconciliation) error {
	encoded, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode reconciliation: %w", err)
	}
	if _, err := s.db.Exec(ctx,
		`UPDATE analytics_imports SET reconciliation = $2, updated_at = NOW() WHERE id = $1`, id, encoded); err != nil {
		return fmt.Errorf("update reconciliation: %w", err)
	}
	return nil
}
