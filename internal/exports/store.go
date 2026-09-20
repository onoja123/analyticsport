package exports

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Store struct {
	db database.DB
}

func NewStore(db database.DB) *Store { return &Store{db: db} }

const exportColumns = `id, project_id, format, dataset, date_from, date_to, metrics, status,
	row_count, byte_size, object_key, error_code, error_message, expires_at, completed_at,
	created_by, created_at, updated_at`

func (s *Store) Create(ctx context.Context, e *Export) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO analytics_exports
			(id, project_id, format, dataset, date_from, date_to, metrics, status, created_by, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10)`,
		e.ID, e.ProjectID, string(e.Format), string(e.Dataset), e.DateFrom, e.DateTo,
		metricStrings(e.Metrics), string(e.Status), e.CreatedBy, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert export: %w", err)
	}
	return nil
}

func (s *Store) ByID(ctx context.Context, id uuid.UUID) (*Export, error) {
	row := s.db.QueryRow(ctx, `SELECT `+exportColumns+` FROM analytics_exports WHERE id = $1`, id)
	e, err := scanExport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Export")
		}
		return nil, err
	}
	return e, nil
}

func (s *Store) ByProjectAndID(ctx context.Context, projectID, id uuid.UUID) (*Export, error) {
	row := s.db.QueryRow(ctx,
		`SELECT `+exportColumns+` FROM analytics_exports WHERE project_id = $1 AND id = $2`, projectID, id)
	e, err := scanExport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Export")
		}
		return nil, err
	}
	return e, nil
}

func (s *Store) List(ctx context.Context, projectID uuid.UUID, p pagination.Params) (pagination.Page[*Export], error) {
	args := []any{projectID, p.Limit + 1}
	query := `SELECT ` + exportColumns + ` FROM analytics_exports WHERE project_id = $1`
	if p.Cursor != nil {
		args = append(args, p.Cursor.CreatedAt, p.Cursor.ID)
		query += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $2`

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return pagination.Page[*Export]{}, fmt.Errorf("query exports: %w", err)
	}
	defer rows.Close()

	var out []*Export
	for rows.Next() {
		e, err := scanExport(rows)
		if err != nil {
			return pagination.Page[*Export]{}, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return pagination.Page[*Export]{}, fmt.Errorf("iterate exports: %w", err)
	}

	return pagination.Build(out, p.Limit, func(e *Export) pagination.Cursor {
		return pagination.Cursor{CreatedAt: e.CreatedAt, ID: e.ID.String()}
	}), nil
}

func (s *Store) Claim(ctx context.Context, id uuid.UUID) (*Export, error) {
	row := s.db.QueryRow(ctx,
		`UPDATE analytics_exports SET status = $2, updated_at = NOW()
		 WHERE id = $1 AND status IN ($3, $2)
		 RETURNING `+exportColumns,
		id, string(StatusRunning), string(StatusPending))
	e, err := scanExport(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return e, nil
}

func (s *Store) Complete(ctx context.Context, id uuid.UUID, rowCount, byteSize int64, objectKey string, expiresAt time.Time) error {
	_, err := s.db.Exec(ctx,
		`UPDATE analytics_exports SET status = $2, row_count = $3, byte_size = $4, object_key = $5,
			expires_at = $6, completed_at = NOW(), updated_at = NOW()
		 WHERE id = $1`,
		id, string(StatusCompleted), rowCount, byteSize, objectKey, expiresAt)
	if err != nil {
		return fmt.Errorf("complete export: %w", err)
	}
	return nil
}

func (s *Store) Fail(ctx context.Context, id uuid.UUID, code, message string) error {
	const maxStoredErrorLength = 1000
	if len(message) > maxStoredErrorLength {
		message = message[:maxStoredErrorLength]
	}
	_, err := s.db.Exec(ctx,
		`UPDATE analytics_exports SET status = $2, error_code = $3, error_message = $4,
			completed_at = NOW(), updated_at = NOW()
		 WHERE id = $1`,
		id, string(StatusFailed), code, message)
	if err != nil {
		return fmt.Errorf("fail export: %w", err)
	}
	return nil
}

type FileStore struct {
	db database.DB
}

func NewFileStore(db database.DB) *FileStore { return &FileStore{db: db} }

func (s *FileStore) Put(ctx context.Context, exportID uuid.UUID, filename, contentType string, content []byte) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO export_files (export_id, content_type, filename, content)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (export_id) DO UPDATE SET
			content_type = EXCLUDED.content_type,
			filename = EXCLUDED.filename,
			content = EXCLUDED.content`,
		exportID, contentType, filename, content)
	if err != nil {
		return fmt.Errorf("store export file: %w", err)
	}
	return nil
}

func (s *FileStore) Get(ctx context.Context, exportID uuid.UUID) ([]byte, string, error) {
	var (
		content     []byte
		contentType string
	)
	err := s.db.QueryRow(ctx,
		`SELECT content, content_type FROM export_files WHERE export_id = $1`, exportID).
		Scan(&content, &contentType)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, "", apperr.New(apperr.CodeExportNotReady, 404, "The export file is no longer available.")
		}
		return nil, "", fmt.Errorf("read export file: %w", err)
	}
	return content, contentType, nil
}

func (s *Store) DeleteExpired(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := s.db.Query(ctx,
		`DELETE FROM analytics_exports
		 WHERE id IN (
			SELECT id FROM analytics_exports
			WHERE expires_at IS NOT NULL AND expires_at < $1
			LIMIT $2
		 )
		 RETURNING object_key`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("delete expired exports: %w", err)
	}
	defer rows.Close()

	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan expired export: %w", err)
		}
		if key != "" {
			keys = append(keys, key)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate expired exports: %w", err)
	}
	return keys, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanExport(row scanner) (*Export, error) {
	var (
		e       Export
		metrics []string
	)
	err := row.Scan(&e.ID, &e.ProjectID, &e.Format, &e.Dataset, &e.DateFrom, &e.DateTo, &metrics,
		&e.Status, &e.RowCount, &e.ByteSize, &e.ObjectKey, &e.ErrorCode, &e.ErrorMessage,
		&e.ExpiresAt, &e.CompletedAt, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, err
		}
		return nil, fmt.Errorf("scan export: %w", err)
	}
	for _, m := range metrics {
		e.Metrics = append(e.Metrics, analytics.Metric(m))
	}
	return &e, nil
}

func metricStrings(metrics []analytics.Metric) []string {
	out := make([]string, 0, len(metrics))
	for _, m := range metrics {
		out = append(out, string(m))
	}
	return out
}
