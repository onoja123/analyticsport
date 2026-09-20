package projects

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
)

type DomainStore struct {
	db database.DB
}

func NewDomainStore(db database.DB) *DomainStore { return &DomainStore{db: db} }

const domainColumns = `id, project_id, domain, verified, verification_token, verified_at, created_at`

func (s *DomainStore) Create(ctx context.Context, d *Domain) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO project_domains (id, project_id, domain, verified, verification_token, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		d.ID, d.ProjectID, d.Domain, d.Verified, d.VerificationToken, d.CreatedAt)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return apperr.Conflict(apperr.CodeDomainTaken, "This domain is already registered for the project.")
		}
		return fmt.Errorf("insert project domain: %w", err)
	}
	return nil
}

func (s *DomainStore) List(ctx context.Context, projectID uuid.UUID) ([]Domain, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+domainColumns+` FROM project_domains WHERE project_id = $1 ORDER BY created_at ASC, id ASC`,
		projectID)
	if err != nil {
		return nil, fmt.Errorf("query project domains: %w", err)
	}
	defer rows.Close()

	var out []Domain
	for rows.Next() {
		var d Domain
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.Domain, &d.Verified, &d.VerificationToken, &d.VerifiedAt, &d.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan project domain: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project domains: %w", err)
	}
	return out, nil
}

func (s *DomainStore) ListNames(ctx context.Context, projectID uuid.UUID) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT domain FROM project_domains WHERE project_id = $1`, projectID)
	if err != nil {
		return nil, fmt.Errorf("query project domain names: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan project domain name: %w", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project domain names: %w", err)
	}
	return out, nil
}

func (s *DomainStore) ByID(ctx context.Context, projectID, domainID uuid.UUID) (*Domain, error) {
	var d Domain
	err := s.db.QueryRow(ctx,
		`SELECT `+domainColumns+` FROM project_domains WHERE project_id = $1 AND id = $2`,
		projectID, domainID).
		Scan(&d.ID, &d.ProjectID, &d.Domain, &d.Verified, &d.VerificationToken, &d.VerifiedAt, &d.CreatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Domain")
		}
		return nil, fmt.Errorf("query project domain: %w", err)
	}
	return &d, nil
}

func (s *DomainStore) MarkVerified(ctx context.Context, projectID uuid.UUID, domain string) error {
	_, err := s.db.Exec(ctx,
		`UPDATE project_domains SET verified = TRUE, verified_at = COALESCE(verified_at, NOW())
		 WHERE project_id = $1 AND domain = $2 AND verified = FALSE`,
		projectID, domain)
	if err != nil {
		return fmt.Errorf("mark domain verified: %w", err)
	}
	return nil
}

func (s *DomainStore) Delete(ctx context.Context, projectID, domainID uuid.UUID) error {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM project_domains WHERE project_id = $1 AND id = $2`, projectID, domainID)
	if err != nil {
		return fmt.Errorf("delete project domain: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("Domain")
	}
	return nil
}
