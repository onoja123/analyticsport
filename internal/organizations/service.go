package organizations

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/internal/users"
)

type Service struct {
	pool  *database.Pool
	store *Store
	users *users.Store
	audit *audit.Logger
}

func NewService(pool *database.Pool, store *Store, userStore *users.Store, auditLog *audit.Logger) *Service {
	return &Service{pool: pool, store: store, users: userStore, audit: auditLog}
}

type CreateInput struct {
	Name string
	Slug string
}

func (s *Service) Create(ctx context.Context, userID uuid.UUID, in CreateInput) (*Organization, error) {
	name := strings.TrimSpace(in.Name)
	if err := ValidateName(name); err != nil {
		return nil, err
	}

	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug == "" {
		slug = Slugify(name)
	}
	if err := ValidateSlug(slug); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	org := &Organization{ID: uuid.New(), Name: name, Slug: slug, CreatedAt: now, UpdatedAt: now}

	err := s.pool.InTx(ctx, func(tx pgx.Tx) error {
		txStore := s.store.WithTx(tx)
		if err := txStore.Create(ctx, org); err != nil {
			return err
		}
		return txStore.UpsertMember(ctx, org.ID, userID, RoleOwner)
	})
	if err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &org.ID,
		UserID:         &userID,
		Action:         audit.ActionOrganizationCreated,
		ResourceType:   "organization",
		ResourceID:     &org.ID,
		Metadata:       map[string]any{"slug": org.Slug},
	})
	return org, nil
}

func (s *Service) ListForUser(ctx context.Context, userID uuid.UUID) ([]Membership, error) {
	return s.store.ListForUser(ctx, userID)
}

func (s *Service) Get(ctx context.Context, userID, orgID uuid.UUID) (*Organization, Role, error) {
	role, err := s.store.RoleOf(ctx, orgID, userID)
	if err != nil {
		return nil, "", err
	}
	org, err := s.store.ByID(ctx, orgID)
	if err != nil {
		return nil, "", err
	}
	return org, role, nil
}

func (s *Service) ListMembers(ctx context.Context, userID, orgID uuid.UUID) ([]Member, error) {
	role, err := s.store.RoleOf(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if err := Authorize(role, PermViewAnalytics); err != nil {
		return nil, err
	}
	return s.store.ListMembers(ctx, orgID)
}

type AddMemberInput struct {
	Email string
	Role  Role
}

func (s *Service) AddMember(ctx context.Context, actorID, orgID uuid.UUID, in AddMemberInput) (*Member, error) {
	actorRole, err := s.store.RoleOf(ctx, orgID, actorID)
	if err != nil {
		return nil, err
	}
	if err := Authorize(actorRole, PermManageMembers); err != nil {
		return nil, err
	}
	if in.Role == RoleOwner && actorRole != RoleOwner {
		return nil, apperr.Forbidden("Only an owner can grant the owner role.")
	}

	target, err := s.users.ByEmail(ctx, users.NormalizeEmail(in.Email))
	if err != nil {
		if apperr.Is(err, apperr.CodeNotFound) {
			return nil, apperr.NotFound("User with that email")
		}
		return nil, err
	}

	if err := s.store.UpsertMember(ctx, orgID, target.ID, in.Role); err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &orgID,
		UserID:         &actorID,
		Action:         audit.ActionMemberAdded,
		ResourceType:   "organization_member",
		ResourceID:     &target.ID,
		Metadata:       map[string]any{"role": string(in.Role)},
	})

	return &Member{
		OrganizationID: orgID,
		UserID:         target.ID,
		Email:          target.Email,
		Name:           target.Name,
		Role:           in.Role,
		CreatedAt:      time.Now().UTC(),
	}, nil
}

func (s *Service) RemoveMember(ctx context.Context, actorID, orgID, targetID uuid.UUID) error {
	actorRole, err := s.store.RoleOf(ctx, orgID, actorID)
	if err != nil {
		return err
	}
	if err := Authorize(actorRole, PermManageMembers); err != nil {
		return err
	}

	targetRole, err := s.store.RoleOf(ctx, orgID, targetID)
	if err != nil {
		if apperr.Is(err, apperr.CodeNotFound) {
			return apperr.NotFound("Member")
		}
		return err
	}
	if targetRole == RoleOwner {
		if actorRole != RoleOwner {
			return apperr.Forbidden("Only an owner can remove another owner.")
		}
		owners, err := s.store.CountOwners(ctx, orgID)
		if err != nil {
			return err
		}
		if owners <= 1 {
			return apperr.Conflict(apperr.CodeConflict, "An organization must keep at least one owner.")
		}
	}

	if err := s.store.RemoveMember(ctx, orgID, targetID); err != nil {
		return err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &orgID,
		UserID:         &actorID,
		Action:         audit.ActionMemberRemoved,
		ResourceType:   "organization_member",
		ResourceID:     &targetID,
	})
	return nil
}

func (s *Service) RequirePermission(ctx context.Context, userID, orgID uuid.UUID, p Permission) (Role, error) {
	role, err := s.store.RoleOf(ctx, orgID, userID)
	if err != nil {
		return "", err
	}
	if err := Authorize(role, p); err != nil {
		return "", err
	}
	return role, nil
}
