package users

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

type User struct {
	ID        uuid.UUID
	Email     string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time

	passwordHash string
}

const (
	MinPasswordLength = 12
	MaxPasswordLength = 256
	MaxNameLength     = 200
	MaxEmailLength    = 320
)

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func ValidateEmail(email string) error {
	if email == "" {
		return apperr.Validation("Email is required.")
	}
	if len(email) > MaxEmailLength {
		return apperr.Validation(fmt.Sprintf("Email must be at most %d characters.", MaxEmailLength))
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return apperr.Validation("Email is not a valid address.")
	}
	return nil
}

func ValidatePassword(password string) error {
	switch {
	case len(password) < MinPasswordLength:
		return apperr.Validation(fmt.Sprintf("Password must be at least %d characters.", MinPasswordLength))
	case len(password) > MaxPasswordLength:
		return apperr.Validation(fmt.Sprintf("Password must be at most %d characters.", MaxPasswordLength))
	}
	return nil
}

type Store struct {
	db database.DB
}

func NewStore(db database.DB) *Store { return &Store{db: db} }

const userColumns = `id, email, name, password_hash, created_at, updated_at`

func (s *Store) Create(ctx context.Context, u *User) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO users (id, email, name, password_hash, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		u.ID, u.Email, u.Name, u.passwordHash, u.CreatedAt, u.UpdatedAt)
	if err != nil {
		if database.IsUniqueViolation(err) {
			return apperr.Conflict(apperr.CodeEmailTaken, "An account with this email already exists.")
		}
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

func (s *Store) ByID(ctx context.Context, id uuid.UUID) (*User, error) {
	return s.scanOne(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id)
}

func (s *Store) ByEmail(ctx context.Context, email string) (*User, error) {
	return s.scanOne(ctx, `SELECT `+userColumns+` FROM users WHERE email = $1`, email)
}

func (s *Store) UpdateProfile(ctx context.Context, id uuid.UUID, name string) (*User, error) {
	return s.scanOne(ctx,
		`UPDATE users SET name = $2, updated_at = NOW() WHERE id = $1 RETURNING `+userColumns,
		id, name)
}

func (s *Store) scanOne(ctx context.Context, query string, args ...any) (*User, error) {
	var u User
	err := s.db.QueryRow(ctx, query, args...).Scan(&u.ID, &u.Email, &u.Name, &u.passwordHash, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("User")
		}
		return nil, fmt.Errorf("query user: %w", err)
	}
	return &u, nil
}

type Service struct {
	store  *Store
	hasher *crypto.PasswordHasher
}

func NewService(store *Store, hasher *crypto.PasswordHasher) *Service {
	return &Service{store: store, hasher: hasher}
}

type RegisterInput struct {
	Email    string
	Name     string
	Password string
}

func (s *Service) Register(ctx context.Context, in RegisterInput) (*User, error) {
	email := NormalizeEmail(in.Email)
	if err := ValidateEmail(email); err != nil {
		return nil, err
	}
	if err := ValidatePassword(in.Password); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > MaxNameLength {
		return nil, apperr.Validation(fmt.Sprintf("Name must be at most %d characters.", MaxNameLength))
	}

	hash, err := s.hasher.Hash(in.Password)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}

	now := time.Now().UTC()
	u := &User{
		ID:           uuid.New(),
		Email:        email,
		Name:         name,
		passwordHash: hash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.Create(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

var errInvalidCredentials = apperr.New(apperr.CodeInvalidCredentials, http.StatusUnauthorized, "Email or password is incorrect.")

func (s *Service) Authenticate(ctx context.Context, email, password string) (*User, error) {
	u, err := s.store.ByEmail(ctx, NormalizeEmail(email))
	if err != nil {
		if apperr.Is(err, apperr.CodeNotFound) {

			_, _ = s.hasher.Hash(password)
			return nil, errInvalidCredentials
		}
		return nil, err
	}

	ok, err := s.hasher.Verify(password, u.passwordHash)
	if err != nil {
		if errors.Is(err, crypto.ErrInvalidHash) || errors.Is(err, crypto.ErrIncompatibleVersion) {
			return nil, apperr.Internal(fmt.Errorf("stored password hash for user %s is unusable: %w", u.ID, err))
		}
		return nil, fmt.Errorf("verify password: %w", err)
	}
	if !ok {
		return nil, errInvalidCredentials
	}
	return u, nil
}

func (s *Service) ByID(ctx context.Context, id uuid.UUID) (*User, error) {
	return s.store.ByID(ctx, id)
}

func (s *Service) UpdateName(ctx context.Context, id uuid.UUID, name string) (*User, error) {
	name = strings.TrimSpace(name)
	if len(name) > MaxNameLength {
		return nil, apperr.Validation(fmt.Sprintf("Name must be at most %d characters.", MaxNameLength))
	}
	return s.store.UpdateProfile(ctx, id, name)
}
