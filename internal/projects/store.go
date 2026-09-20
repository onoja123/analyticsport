package projects

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
)

type Store struct {
	db database.DB
}

func NewStore(db database.DB) *Store { return &Store{db: db} }

const projectColumns = `id, organization_id, name, slug, tracking_id, timezone, tracking_mode,
	tracking_salt, bot_filtering, enforce_domains, retention_days, first_event_at, last_event_at,
	created_at, updated_at`

func (s *Store) Create(ctx context.Context, p *Project) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO projects (id, organization_id, name, slug, tracking_id, timezone, tracking_mode,
			tracking_salt, bot_filtering, enforce_domains, retention_days, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		p.ID, p.OrganizationID, p.Name, p.Slug, p.TrackingID, p.Timezone, p.TrackingMode,
		p.trackingSalt, p.BotFiltering, p.EnforceDomains, p.RetentionDays, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return apperr.Conflict(apperr.CodeSlugTaken, "A project with this slug already exists in the organization.")
		}
		return fmt.Errorf("insert project: %w", err)
	}
	return nil
}

func (s *Store) ByID(ctx context.Context, id uuid.UUID) (*Project, error) {
	return s.scanOne(ctx, `SELECT `+projectColumns+` FROM projects WHERE id = $1`, id)
}

func (s *Store) ByTrackingID(ctx context.Context, trackingID string) (*Project, error) {
	return s.scanOne(ctx, `SELECT `+projectColumns+` FROM projects WHERE tracking_id = $1`, trackingID)
}

func (s *Store) ListForUser(ctx context.Context, userID uuid.UUID, orgID *uuid.UUID) ([]*Project, error) {
	args := []any{userID}
	query := `SELECT ` + prefixed("p", projectColumns) + `
		FROM projects p
		JOIN organization_members m ON m.organization_id = p.organization_id
		WHERE m.user_id = $1`
	if orgID != nil {
		args = append(args, *orgID)
		query += fmt.Sprintf(" AND p.organization_id = $%d", len(args))
	}
	query += ` ORDER BY p.created_at ASC, p.id ASC`

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query projects: %w", err)
	}
	defer rows.Close()

	var out []*Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate projects: %w", err)
	}
	return out, nil
}

type Update struct {
	Name           *string
	Timezone       *string
	TrackingMode   *TrackingMode
	BotFiltering   *bool
	EnforceDomains *bool
	RetentionDays  **int
}

func (s *Store) Update(ctx context.Context, id uuid.UUID, u Update) (*Project, error) {
	var retention *int
	retentionSet := u.RetentionDays != nil
	if retentionSet {
		retention = *u.RetentionDays
	}

	p, err := s.scanOne(ctx,
		`UPDATE projects SET
			name = COALESCE($2, name),
			timezone = COALESCE($3, timezone),
			tracking_mode = COALESCE($4, tracking_mode),
			bot_filtering = COALESCE($5, bot_filtering),
			enforce_domains = COALESCE($6, enforce_domains),
			retention_days = CASE WHEN $7 THEN $8 ELSE retention_days END,
			updated_at = NOW()
		 WHERE id = $1
		 RETURNING `+projectColumns,
		id, u.Name, u.Timezone, u.TrackingMode, u.BotFiltering, u.EnforceDomains, retentionSet, retention)
	if err != nil {
		if database.IsCheckViolation(err) {
			return nil, apperr.Validation("Project settings contain an unsupported value.")
		}
		return nil, err
	}
	return p, nil
}

func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM projects WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("Project")
	}
	return nil
}

func (s *Store) TouchEventTimestamps(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := s.db.Exec(ctx,
		`UPDATE projects
		 SET first_event_at = LEAST(COALESCE(first_event_at, $2), $2),
		     last_event_at = GREATEST(COALESCE(last_event_at, $2), $2)
		 WHERE id = $1`, id, at)
	if err != nil {
		return fmt.Errorf("update project event timestamps: %w", err)
	}
	return nil
}

func (s *Store) scanOne(ctx context.Context, query string, args ...any) (*Project, error) {
	row := s.db.QueryRow(ctx, query, args...)
	p, err := scanProject(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Project")
		}
		return nil, err
	}
	return p, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanProject(row scanner) (*Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.OrganizationID, &p.Name, &p.Slug, &p.TrackingID, &p.Timezone,
		&p.TrackingMode, &p.trackingSalt, &p.BotFiltering, &p.EnforceDomains, &p.RetentionDays,
		&p.FirstEventAt, &p.LastEventAt, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, err
		}
		return nil, fmt.Errorf("scan project: %w", err)
	}
	return &p, nil
}

func prefixed(alias, columns string) string {
	parts := strings.Split(columns, ",")
	for i, part := range parts {
		parts[i] = alias + "." + strings.TrimSpace(part)
	}
	return strings.Join(parts, ", ")
}
