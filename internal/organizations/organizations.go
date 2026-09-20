package organizations

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
)

type Organization struct {
	ID        uuid.UUID
	Name      string
	Slug      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Member struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	Email          string
	Name           string
	Role           Role
	CreatedAt      time.Time
}

type Membership struct {
	Organization Organization
	Role         Role
}

const (
	MaxNameLength = 120
	MinSlugLength = 2
	MaxSlugLength = 60
)

var (
	slugPattern     = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	slugSeparators  = regexp.MustCompile(`[^a-z0-9]+`)
	slugTrimHyphens = regexp.MustCompile(`(^-+|-+$)`)
	reservedSlugs   = map[string]struct{}{"admin": {}, "api": {}, "app": {}, "docs": {}, "health": {}, "new": {}, "v1": {}, "www": {}}
)

func Slugify(name string) string {
	lowered := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range lowered {
		if r < unicode.MaxASCII {
			b.WriteRune(r)
			continue
		}
		b.WriteRune('-')
	}
	slug := slugSeparators.ReplaceAllString(b.String(), "-")
	slug = slugTrimHyphens.ReplaceAllString(slug, "")
	if len(slug) > MaxSlugLength {
		slug = strings.Trim(slug[:MaxSlugLength], "-")
	}
	return slug
}

func ValidateSlug(slug string) error {
	switch {
	case len(slug) < MinSlugLength || len(slug) > MaxSlugLength:
		return apperr.Validation(fmt.Sprintf("Slug must be between %d and %d characters.", MinSlugLength, MaxSlugLength))
	case !slugPattern.MatchString(slug):
		return apperr.Validation("Slug may only contain lowercase letters, digits and single hyphens.")
	}
	if _, reserved := reservedSlugs[slug]; reserved {
		return apperr.Validation(fmt.Sprintf("Slug %q is reserved.", slug))
	}
	return nil
}

func ValidateName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return apperr.Validation("Name is required.")
	case len(name) > MaxNameLength:
		return apperr.Validation(fmt.Sprintf("Name must be at most %d characters.", MaxNameLength))
	}
	return nil
}

type Store struct {
	db database.DB
}

func NewStore(db database.DB) *Store { return &Store{db: db} }

func (s *Store) WithTx(tx pgx.Tx) *Store { return &Store{db: tx} }

func (s *Store) Create(ctx context.Context, org *Organization) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO organizations (id, name, slug, created_at, updated_at) VALUES ($1, $2, $3, $4, $5)`,
		org.ID, org.Name, org.Slug, org.CreatedAt, org.UpdatedAt)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return apperr.Conflict(apperr.CodeSlugTaken, "An organization with this slug already exists.")
		}
		return fmt.Errorf("insert organization: %w", err)
	}
	return nil
}

func (s *Store) ByID(ctx context.Context, id uuid.UUID) (*Organization, error) {
	var org Organization
	err := s.db.QueryRow(ctx,
		`SELECT id, name, slug, created_at, updated_at FROM organizations WHERE id = $1`, id).
		Scan(&org.ID, &org.Name, &org.Slug, &org.CreatedAt, &org.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Organization")
		}
		return nil, fmt.Errorf("query organization: %w", err)
	}
	return &org, nil
}

func (s *Store) UpsertMember(ctx context.Context, orgID, userID uuid.UUID, role Role) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO organization_members (organization_id, user_id, role)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (organization_id, user_id)
		 DO UPDATE SET role = EXCLUDED.role, updated_at = NOW()`,
		orgID, userID, role)
	if err != nil {
		if database.IsForeignKeyViolation(err) {
			return apperr.NotFound("User or organization")
		}
		return fmt.Errorf("upsert organization member: %w", err)
	}
	return nil
}

func (s *Store) RemoveMember(ctx context.Context, orgID, userID uuid.UUID) error {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM organization_members WHERE organization_id = $1 AND user_id = $2`, orgID, userID)
	if err != nil {
		return fmt.Errorf("delete organization member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("Member")
	}
	return nil
}

func (s *Store) RoleOf(ctx context.Context, orgID, userID uuid.UUID) (Role, error) {
	var role Role
	err := s.db.QueryRow(ctx,
		`SELECT role FROM organization_members WHERE organization_id = $1 AND user_id = $2`, orgID, userID).
		Scan(&role)
	if err != nil {
		if database.IsNoRows(err) {
			return "", apperr.NotFound("Organization")
		}
		return "", fmt.Errorf("query membership: %w", err)
	}
	return role, nil
}

func (s *Store) ListForUser(ctx context.Context, userID uuid.UUID) ([]Membership, error) {
	rows, err := s.db.Query(ctx,
		`SELECT o.id, o.name, o.slug, o.created_at, o.updated_at, m.role
		 FROM organizations o
		 JOIN organization_members m ON m.organization_id = o.id
		 WHERE m.user_id = $1
		 ORDER BY o.created_at ASC, o.id ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("query organizations: %w", err)
	}
	defer rows.Close()

	var out []Membership
	for rows.Next() {
		var m Membership
		if err := rows.Scan(&m.Organization.ID, &m.Organization.Name, &m.Organization.Slug,
			&m.Organization.CreatedAt, &m.Organization.UpdatedAt, &m.Role); err != nil {
			return nil, fmt.Errorf("scan organization: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate organizations: %w", err)
	}
	return out, nil
}

func (s *Store) ListMembers(ctx context.Context, orgID uuid.UUID) ([]Member, error) {
	rows, err := s.db.Query(ctx,
		`SELECT m.organization_id, m.user_id, u.email, u.name, m.role, m.created_at
		 FROM organization_members m
		 JOIN users u ON u.id = m.user_id
		 WHERE m.organization_id = $1
		 ORDER BY m.created_at ASC, m.user_id ASC`, orgID)
	if err != nil {
		return nil, fmt.Errorf("query members: %w", err)
	}
	defer rows.Close()

	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.OrganizationID, &m.UserID, &m.Email, &m.Name, &m.Role, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate members: %w", err)
	}
	return out, nil
}

func (s *Store) CountOwners(ctx context.Context, orgID uuid.UUID) (int, error) {
	var count int
	err := s.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM organization_members WHERE organization_id = $1 AND role = $2`,
		orgID, RoleOwner).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count owners: %w", err)
	}
	return count, nil
}
