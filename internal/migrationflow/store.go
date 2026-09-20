package migrationflow

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Store struct {
	db database.DB
}

func NewStore(db database.DB) *Store { return &Store{db: db} }

const migrationColumns = `id, project_id, source_provider, destination_provider, source_connection_id,
	destination_connection_id, migration_at, status, import_id, tracking_verified_at, notes,
	created_by, created_at, updated_at`

const activeMigrationConstraint = "migrations_one_active_per_project_idx"

func (s *Store) Create(ctx context.Context, m *Migration) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO migrations
			(id, project_id, source_provider, destination_provider, source_connection_id,
			 destination_connection_id, migration_at, status, notes, created_by, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)`,
		m.ID, m.ProjectID, string(m.SourceProvider), string(m.DestinationProvider),
		m.SourceConnectionID, m.DestinationConnectionID, m.MigrationAt, string(m.Status),
		m.Notes, m.CreatedBy, m.CreatedAt)
	if err != nil {
		if database.IsUniqueViolation(err) && database.ConstraintName(err) == activeMigrationConstraint {
			return apperr.New(apperr.CodeMigrationActive, 409,
				"This project already has a migration in progress. Complete or fail it before starting another.")
		}
		return fmt.Errorf("insert migration: %w", err)
	}
	return nil
}

func (s *Store) ByProjectAndID(ctx context.Context, projectID, id uuid.UUID) (*Migration, error) {
	row := s.db.QueryRow(ctx,
		`SELECT `+migrationColumns+` FROM migrations WHERE project_id = $1 AND id = $2`, projectID, id)
	m, err := scanMigration(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Migration")
		}
		return nil, err
	}
	return m, nil
}

func (s *Store) Active(ctx context.Context, projectID uuid.UUID) (*Migration, error) {
	row := s.db.QueryRow(ctx,
		`SELECT `+migrationColumns+` FROM migrations
		 WHERE project_id = $1 AND status IN ($2, $3, $4)
		 ORDER BY created_at DESC LIMIT 1`,
		projectID, string(StatusPlanning), string(StatusImporting), string(StatusTracking))
	m, err := scanMigration(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return m, nil
}

func (s *Store) Latest(ctx context.Context, projectID uuid.UUID) (*Migration, error) {
	row := s.db.QueryRow(ctx,
		`SELECT `+migrationColumns+` FROM migrations WHERE project_id = $1
		 ORDER BY created_at DESC LIMIT 1`, projectID)
	m, err := scanMigration(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return m, nil
}

func (s *Store) List(ctx context.Context, projectID uuid.UUID, p pagination.Params) (pagination.Page[*Migration], error) {
	args := []any{projectID, p.Limit + 1}
	query := `SELECT ` + migrationColumns + ` FROM migrations WHERE project_id = $1`
	if p.Cursor != nil {
		args = append(args, p.Cursor.CreatedAt, p.Cursor.ID)
		query += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $2`

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return pagination.Page[*Migration]{}, fmt.Errorf("query migrations: %w", err)
	}
	defer rows.Close()

	var out []*Migration
	for rows.Next() {
		m, err := scanMigration(rows)
		if err != nil {
			return pagination.Page[*Migration]{}, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return pagination.Page[*Migration]{}, fmt.Errorf("iterate migrations: %w", err)
	}

	return pagination.Build(out, p.Limit, func(m *Migration) pagination.Cursor {
		return pagination.Cursor{CreatedAt: m.CreatedAt, ID: m.ID.String()}
	}), nil
}

type Update struct {
	Status                  *Status
	MigrationAt             **time.Time
	DestinationProvider     *string
	DestinationConnectionID **uuid.UUID
	ImportID                **uuid.UUID
	TrackingVerifiedAt      **time.Time
	Notes                   *string
}

func (s *Store) Update(ctx context.Context, projectID, id uuid.UUID, u Update) (*Migration, error) {
	var (
		migrationAt      *time.Time
		migrationAtSet   = u.MigrationAt != nil
		destinationConn  *uuid.UUID
		destinationSet   = u.DestinationConnectionID != nil
		importID         *uuid.UUID
		importSet        = u.ImportID != nil
		trackingVerified *time.Time
		trackingSet      = u.TrackingVerifiedAt != nil
	)
	if migrationAtSet {
		migrationAt = *u.MigrationAt
	}
	if destinationSet {
		destinationConn = *u.DestinationConnectionID
	}
	if importSet {
		importID = *u.ImportID
	}
	if trackingSet {
		trackingVerified = *u.TrackingVerifiedAt
	}

	row := s.db.QueryRow(ctx,
		`UPDATE migrations SET
			status = COALESCE($3, status),
			migration_at = CASE WHEN $4 THEN $5 ELSE migration_at END,
			destination_provider = COALESCE($6, destination_provider),
			destination_connection_id = CASE WHEN $7 THEN $8 ELSE destination_connection_id END,
			import_id = CASE WHEN $9 THEN $10 ELSE import_id END,
			tracking_verified_at = CASE WHEN $11 THEN $12 ELSE tracking_verified_at END,
			notes = COALESCE($13, notes),
			updated_at = NOW()
		 WHERE project_id = $1 AND id = $2
		 RETURNING `+migrationColumns,
		projectID, id, statusPtr(u.Status), migrationAtSet, migrationAt,
		u.DestinationProvider, destinationSet, destinationConn,
		importSet, importID, trackingSet, trackingVerified, u.Notes)

	m, err := scanMigration(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Migration")
		}
		if database.IsUniqueViolation(err) && database.ConstraintName(err) == activeMigrationConstraint {
			return nil, apperr.New(apperr.CodeMigrationActive, 409,
				"Another migration for this project is already in progress.")
		}
		return nil, err
	}
	return m, nil
}

func statusPtr(s *Status) *string {
	if s == nil {
		return nil
	}
	value := string(*s)
	return &value
}

type scanner interface{ Scan(dest ...any) error }

func scanMigration(row scanner) (*Migration, error) {
	var m Migration
	err := row.Scan(&m.ID, &m.ProjectID, &m.SourceProvider, &m.DestinationProvider,
		&m.SourceConnectionID, &m.DestinationConnectionID, &m.MigrationAt, &m.Status,
		&m.ImportID, &m.TrackingVerifiedAt, &m.Notes, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, err
		}
		return nil, fmt.Errorf("scan migration: %w", err)
	}
	return &m, nil
}
