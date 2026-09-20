package imports

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/apperr"
	"github.com/onoja123/analyticsport/internal/database"
)

type Payload struct {
	ImportID    uuid.UUID
	ContentType string
	Filename    string
	Content     []byte
}

type PayloadStore struct {
	db database.DB
}

func NewPayloadStore(db database.DB) *PayloadStore { return &PayloadStore{db: db} }

func (s *PayloadStore) Put(ctx context.Context, p Payload) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO import_payloads (import_id, content_type, filename, content)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (import_id) DO UPDATE SET
			content_type = EXCLUDED.content_type,
			filename = EXCLUDED.filename,
			content = EXCLUDED.content`,
		p.ImportID, p.ContentType, p.Filename, p.Content)
	if err != nil {
		return fmt.Errorf("store import payload: %w", err)
	}
	return nil
}

func (s *PayloadStore) Get(ctx context.Context, importID uuid.UUID) (*Payload, error) {
	var p Payload
	p.ImportID = importID
	err := s.db.QueryRow(ctx,
		`SELECT content_type, filename, content FROM import_payloads WHERE import_id = $1`, importID).
		Scan(&p.ContentType, &p.Filename, &p.Content)
	if err != nil {
		if database.IsNoRows(err) {
			return nil, apperr.NotFound("Import payload")
		}
		return nil, fmt.Errorf("read import payload: %w", err)
	}
	return &p, nil
}

func (s *PayloadStore) Delete(ctx context.Context, importID uuid.UUID) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM import_payloads WHERE import_id = $1`, importID); err != nil {
		return fmt.Errorf("delete import payload: %w", err)
	}
	return nil
}
