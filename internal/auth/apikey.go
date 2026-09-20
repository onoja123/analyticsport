package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

const (
	apiKeyPrefixLabel   = "ap"
	apiKeyPrefixEntropy = 8
	apiKeySecretEntropy = 32
	apiKeySeparator     = "."
	MaxAPIKeyNameLength = 120
)

type APIKey struct {
	ID             uuid.UUID
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	Name           string
	Prefix         string
	LastUsedAt     *time.Time
	ExpiresAt      *time.Time
	RevokedAt      *time.Time
	CreatedAt      time.Time
}

type APIKeyStore struct {
	db database.DB
}

func NewAPIKeyStore(db database.DB) *APIKeyStore { return &APIKeyStore{db: db} }

const apiKeyColumns = `id, organization_id, user_id, name, prefix, last_used_at, expires_at, revoked_at, created_at`

func (s *APIKeyStore) Create(ctx context.Context, orgID, userID uuid.UUID, name string, expiresAt *time.Time) (*APIKey, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", apperr.Validation("API key name is required.")
	}
	if len(name) > MaxAPIKeyNameLength {
		return nil, "", apperr.Validation(fmt.Sprintf("API key name must be at most %d characters.", MaxAPIKeyNameLength))
	}

	prefixToken, err := crypto.RandomToken(apiKeyPrefixEntropy)
	if err != nil {
		return nil, "", err
	}
	secret, err := crypto.RandomToken(apiKeySecretEntropy)
	if err != nil {
		return nil, "", err
	}

	prefix := apiKeyPrefixLabel + "_" + prefixToken
	key := &APIKey{
		ID:             uuid.New(),
		OrganizationID: orgID,
		UserID:         userID,
		Name:           name,
		Prefix:         prefix,
		ExpiresAt:      expiresAt,
		CreatedAt:      time.Now().UTC(),
	}

	if _, err := s.db.Exec(ctx,
		`INSERT INTO api_keys (id, organization_id, user_id, name, prefix, secret_hash, expires_at, created_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		key.ID, key.OrganizationID, key.UserID, key.Name, key.Prefix, hashSecret(secret), key.ExpiresAt, key.CreatedAt); err != nil {
		return nil, "", fmt.Errorf("insert api key: %w", err)
	}
	return key, prefix + apiKeySeparator + secret, nil
}

func (s *APIKeyStore) List(ctx context.Context, orgID uuid.UUID) ([]APIKey, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+apiKeyColumns+` FROM api_keys WHERE organization_id = $1 ORDER BY created_at DESC, id DESC`, orgID)
	if err != nil {
		return nil, fmt.Errorf("query api keys: %w", err)
	}
	defer rows.Close()

	var out []APIKey
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.OrganizationID, &k.UserID, &k.Name, &k.Prefix,
			&k.LastUsedAt, &k.ExpiresAt, &k.RevokedAt, &k.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate api keys: %w", err)
	}
	return out, nil
}

func (s *APIKeyStore) Revoke(ctx context.Context, orgID, keyID uuid.UUID) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE api_keys SET revoked_at = NOW() WHERE organization_id = $1 AND id = $2 AND revoked_at IS NULL`,
		orgID, keyID)
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("API key")
	}
	return nil
}

var errInvalidAPIKey = apperr.Unauthorized("API key is invalid, revoked or expired.")

func (s *APIKeyStore) Authenticate(ctx context.Context, presented string) (*APIKey, error) {
	prefix, secret, ok := strings.Cut(presented, apiKeySeparator)
	if !ok || prefix == "" || secret == "" {
		return nil, errInvalidAPIKey
	}

	var (
		key        APIKey
		storedHash string
	)
	err := s.db.QueryRow(ctx,
		`SELECT `+apiKeyColumns+`, secret_hash FROM api_keys WHERE prefix = $1`, prefix).
		Scan(&key.ID, &key.OrganizationID, &key.UserID, &key.Name, &key.Prefix,
			&key.LastUsedAt, &key.ExpiresAt, &key.RevokedAt, &key.CreatedAt, &storedHash)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, errInvalidAPIKey
		}
		return nil, fmt.Errorf("query api key: %w", err)
	}

	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hashSecret(secret))) != 1 {
		return nil, errInvalidAPIKey
	}
	if key.RevokedAt != nil {
		return nil, errInvalidAPIKey
	}
	if key.ExpiresAt != nil && key.ExpiresAt.Before(time.Now()) {
		return nil, errInvalidAPIKey
	}

	if _, err := s.db.Exec(ctx, `UPDATE api_keys SET last_used_at = NOW() WHERE id = $1`, key.ID); err != nil {
		return &key, nil
	}
	return &key, nil
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
