package auth

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/users"
)

type Identity struct {
	UserID uuid.UUID

	APIKeyID *uuid.UUID

	OrganizationID *uuid.UUID
}

type Service struct {
	users  *users.Service
	orgs   *organizations.Service
	tokens *TokenIssuer
	audit  *audit.Logger
}

func NewService(userSvc *users.Service, orgSvc *organizations.Service, tokens *TokenIssuer, auditLog *audit.Logger) *Service {
	return &Service{users: userSvc, orgs: orgSvc, tokens: tokens, audit: auditLog}
}

type RegisterInput struct {
	Email            string
	Name             string
	Password         string
	OrganizationName string
}

type Session struct {
	User         *users.User
	Organization *organizations.Organization
	Token        IssuedToken
}

func (s *Service) Register(ctx context.Context, in RegisterInput) (*Session, error) {
	user, err := s.users.Register(ctx, users.RegisterInput{
		Email:    in.Email,
		Name:     in.Name,
		Password: in.Password,
	})
	if err != nil {
		return nil, err
	}

	orgName := strings.TrimSpace(in.OrganizationName)
	if orgName == "" {
		orgName = defaultOrganizationName(user)
	}
	org, err := s.orgs.Create(ctx, user.ID, organizations.CreateInput{
		Name: orgName,
		Slug: uniqueSlug(orgName, user.ID),
	})
	if err != nil {
		return nil, err
	}

	s.audit.Record(ctx, audit.Record{
		OrganizationID: &org.ID,
		UserID:         &user.ID,
		Action:         audit.ActionUserRegistered,
		ResourceType:   "user",
		ResourceID:     &user.ID,
	})

	token, err := s.tokens.Issue(user.ID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return &Session{User: user, Organization: org, Token: token}, nil
}

func defaultOrganizationName(u *users.User) string {
	if u.Name != "" {
		return u.Name
	}
	local, _, _ := strings.Cut(u.Email, "@")
	return local
}

func uniqueSlug(name string, userID uuid.UUID) string {
	base := organizations.Slugify(name)
	if base == "" {
		base = "org"
	}
	suffix := strings.ReplaceAll(userID.String(), "-", "")[:6]
	const maxBase = organizations.MaxSlugLength - 7
	if len(base) > maxBase {
		base = strings.Trim(base[:maxBase], "-")
	}
	return base + "-" + suffix
}

func (s *Service) Login(ctx context.Context, email, password string) (*Session, error) {
	user, err := s.users.Authenticate(ctx, email, password)
	if err != nil {
		return nil, err
	}
	token, err := s.tokens.Issue(user.ID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, audit.Record{
		UserID:       &user.ID,
		Action:       audit.ActionUserLoggedIn,
		ResourceType: "user",
		ResourceID:   &user.ID,
	})
	return &Session{User: user, Token: token}, nil
}

func (s *Service) Me(ctx context.Context, userID uuid.UUID) (*users.User, []organizations.Membership, error) {
	user, err := s.users.ByID(ctx, userID)
	if err != nil {
		if apperr.Is(err, apperr.CodeNotFound) {
			return nil, nil, apperr.Unauthorized("Account no longer exists.")
		}
		return nil, nil, err
	}
	memberships, err := s.orgs.ListForUser(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	return user, memberships, nil
}

func (s *Service) Tokens() *TokenIssuer { return s.tokens }
