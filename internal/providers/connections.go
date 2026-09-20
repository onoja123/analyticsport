package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/crypto"
)

type ConnectionStatus string

const (
	StatusConnected ConnectionStatus = "connected"
	StatusExpired   ConnectionStatus = "expired"
	StatusRevoked   ConnectionStatus = "revoked"
	StatusError     ConnectionStatus = "error"
)

type StoredConnection struct {
	ID                uuid.UUID
	ProjectID         uuid.UUID
	Provider          Name
	AccountIdentifier string
	Status            ConnectionStatus
	TokenExpiresAt    *time.Time
	LastError         string
	LastVerifiedAt    *time.Time
	Metadata          map[string]string
	CreatedAt         time.Time
	UpdatedAt         time.Time

	accessTokenEncrypted  string
	refreshTokenEncrypted string
}

type ConnectionStore struct {
	db      database.DB
	secrets crypto.SecretManager
}

func NewConnectionStore(db database.DB, secrets crypto.SecretManager) *ConnectionStore {
	return &ConnectionStore{db: db, secrets: secrets}
}

const connectionColumns = `id, project_id, provider, account_identifier, access_token_encrypted,
	refresh_token_encrypted, token_expires_at, metadata, status, last_error, last_verified_at,
	created_at, updated_at`

func (s *ConnectionStore) Save(ctx context.Context, projectID uuid.UUID, conn *Connection) (*StoredConnection, error) {
	accessCipher, err := s.encrypt(conn.AccessToken)
	if err != nil {
		return nil, err
	}
	refreshCipher, err := s.encrypt(conn.RefreshToken)
	if err != nil {
		return nil, err
	}
	metadata, err := json.Marshal(orEmptyStringMap(conn.Metadata))
	if err != nil {
		return nil, fmt.Errorf("encode connection metadata: %w", err)
	}

	row := s.db.QueryRow(ctx,
		`INSERT INTO provider_connections
			(id, project_id, provider, account_identifier, access_token_encrypted,
			 refresh_token_encrypted, token_expires_at, metadata, status, last_verified_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW())
		 ON CONFLICT (project_id, provider) DO UPDATE SET
			account_identifier = EXCLUDED.account_identifier,
			access_token_encrypted = EXCLUDED.access_token_encrypted,
			refresh_token_encrypted = EXCLUDED.refresh_token_encrypted,
			token_expires_at = EXCLUDED.token_expires_at,
			metadata = EXCLUDED.metadata,
			status = EXCLUDED.status,
			last_error = '',
			last_verified_at = NOW(),
			updated_at = NOW()
		 RETURNING `+connectionColumns,
		uuid.New(), projectID, string(conn.Provider), conn.AccountIdentifier,
		accessCipher, refreshCipher, conn.ExpiresAt, metadata, string(StatusConnected))

	return scanConnection(row)
}

func (s *ConnectionStore) encrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	ciphertext, err := s.secrets.Encrypt(value)
	if err != nil {
		return "", fmt.Errorf("encrypt provider credential: %w", err)
	}
	return ciphertext, nil
}

func (s *ConnectionStore) ByProjectAndProvider(ctx context.Context, projectID uuid.UUID, provider Name) (*StoredConnection, error) {
	row := s.db.QueryRow(ctx,
		`SELECT `+connectionColumns+` FROM provider_connections WHERE project_id = $1 AND provider = $2`,
		projectID, string(provider))
	conn, err := scanConnection(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.New(apperr.CodeProviderNotConnected, 404,
				fmt.Sprintf("Project is not connected to %s.", provider))
		}
		return nil, err
	}
	return conn, nil
}

func (s *ConnectionStore) ByID(ctx context.Context, id uuid.UUID) (*StoredConnection, error) {
	row := s.db.QueryRow(ctx, `SELECT `+connectionColumns+` FROM provider_connections WHERE id = $1`, id)
	conn, err := scanConnection(row)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.New(apperr.CodeProviderNotConnected, 404, "Provider connection was not found.")
		}
		return nil, err
	}
	return conn, nil
}

func (s *ConnectionStore) List(ctx context.Context, projectID uuid.UUID) ([]*StoredConnection, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+connectionColumns+` FROM provider_connections WHERE project_id = $1 ORDER BY created_at ASC`,
		projectID)
	if err != nil {
		return nil, fmt.Errorf("query provider connections: %w", err)
	}
	defer rows.Close()

	var out []*StoredConnection
	for rows.Next() {
		conn, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, conn)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate provider connections: %w", err)
	}
	return out, nil
}

func (s *ConnectionStore) Delete(ctx context.Context, projectID uuid.UUID, provider Name) error {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM provider_connections WHERE project_id = $1 AND provider = $2`, projectID, string(provider))
	if err != nil {
		return fmt.Errorf("delete provider connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.New(apperr.CodeProviderNotConnected, 404,
			fmt.Sprintf("Project is not connected to %s.", provider))
	}
	return nil
}

func (s *ConnectionStore) ListStale(ctx context.Context, before time.Time, limit int) ([]uuid.UUID, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id FROM provider_connections
		 WHERE status = $1 AND (last_verified_at IS NULL OR last_verified_at < $2)
		 ORDER BY last_verified_at ASC NULLS FIRST
		 LIMIT $3`,
		string(StatusConnected), before, limit)
	if err != nil {
		return nil, fmt.Errorf("query stale provider connections: %w", err)
	}
	defer rows.Close()

	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan stale provider connection: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stale provider connections: %w", err)
	}
	return out, nil
}

func (s *ConnectionStore) MarkStatus(ctx context.Context, id uuid.UUID, status ConnectionStatus, lastError string) error {
	const maxStoredErrorLength = 500
	if len(lastError) > maxStoredErrorLength {
		lastError = lastError[:maxStoredErrorLength]
	}
	_, err := s.db.Exec(ctx,
		`UPDATE provider_connections SET status = $2, last_error = $3, updated_at = NOW() WHERE id = $1`,
		id, string(status), lastError)
	if err != nil {
		return fmt.Errorf("update provider connection status: %w", err)
	}
	return nil
}

func (s *ConnectionStore) Decrypt(stored *StoredConnection) (*Connection, error) {
	access, err := s.decrypt(stored.accessTokenEncrypted)
	if err != nil {
		return nil, err
	}
	refresh, err := s.decrypt(stored.refreshTokenEncrypted)
	if err != nil {
		return nil, err
	}
	return &Connection{
		Provider:          stored.Provider,
		AccountIdentifier: stored.AccountIdentifier,
		AccessToken:       access,
		RefreshToken:      refresh,
		ExpiresAt:         stored.TokenExpiresAt,
		Metadata:          stored.Metadata,
	}, nil
}

func (s *ConnectionStore) decrypt(ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}
	plaintext, err := s.secrets.Decrypt(ciphertext)
	if err != nil {
		return "", apperr.New(apperr.CodeCredentialsExpired, 409,
			"Stored provider credentials could not be decrypted. Reconnect the provider.").WithCause(err)
	}
	return plaintext, nil
}

type scanner interface{ Scan(dest ...any) error }

func scanConnection(row scanner) (*StoredConnection, error) {
	var (
		c       StoredConnection
		rawMeta []byte
	)
	err := row.Scan(&c.ID, &c.ProjectID, &c.Provider, &c.AccountIdentifier, &c.accessTokenEncrypted,
		&c.refreshTokenEncrypted, &c.TokenExpiresAt, &rawMeta, &c.Status, &c.LastError,
		&c.LastVerifiedAt, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, err
		}
		return nil, fmt.Errorf("scan provider connection: %w", err)
	}
	if err := json.Unmarshal(rawMeta, &c.Metadata); err != nil {
		return nil, fmt.Errorf("decode connection metadata: %w", err)
	}
	return &c, nil
}

func orEmptyStringMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
