package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/pkg/logger"
	"github.com/onoja123/analyticsport/pkg/pagination"
)

type Action string

const (
	ActionUserRegistered      Action = "user.registered"
	ActionUserLoggedIn        Action = "user.logged_in"
	ActionOrganizationCreated Action = "organization.created"
	ActionMemberAdded         Action = "organization.member_added"
	ActionMemberRemoved       Action = "organization.member_removed"
	ActionProjectCreated      Action = "project.created"
	ActionProjectUpdated      Action = "project.updated"
	ActionProjectDeleted      Action = "project.deleted"
	ActionDomainAdded         Action = "project.domain_added"
	ActionDomainRemoved       Action = "project.domain_removed"
	ActionDomainVerified      Action = "project.domain_verified"
	ActionProviderConnected   Action = "provider.connected"
	ActionProviderDisconnect  Action = "provider.disconnected"
	ActionImportStarted       Action = "import.started"
	ActionImportCompleted     Action = "import.completed"
	ActionImportFailed        Action = "import.failed"
	ActionImportCancelled     Action = "import.cancelled"
	ActionExportCreated       Action = "export.created"
	ActionExportCompleted     Action = "export.completed"
	ActionTrackingUpdated     Action = "tracking.updated"
	ActionMigrationCreated    Action = "migration.created"
	ActionMigrationUpdated    Action = "migration.updated"
	ActionMigrationCompleted  Action = "migration.completed"
	ActionAPIKeyCreated       Action = "api_key.created"
	ActionAPIKeyRevoked       Action = "api_key.revoked"
)

type Entry struct {
	ID             uuid.UUID
	OrganizationID *uuid.UUID
	UserID         *uuid.UUID
	Action         Action
	ResourceType   string
	ResourceID     *uuid.UUID
	RequestID      string
	Metadata       map[string]any
	CreatedAt      time.Time
}

type Record struct {
	OrganizationID *uuid.UUID
	UserID         *uuid.UUID
	Action         Action
	ResourceType   string
	ResourceID     *uuid.UUID
	Metadata       map[string]any
}

type Logger struct {
	db database.DB
}

func New(db database.DB) *Logger { return &Logger{db: db} }

func (l *Logger) Record(ctx context.Context, r Record) {
	metadata := r.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		logger.From(ctx).ErrorContext(ctx, "encode audit metadata",
			slog.String("action", string(r.Action)), slog.String("error", err.Error()))
		encoded = []byte(`{}`)
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	_, err = l.db.Exec(writeCtx,
		`INSERT INTO audit_logs (id, organization_id, user_id, action, resource_type, resource_id, request_id, metadata)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		uuid.New(), r.OrganizationID, r.UserID, string(r.Action), r.ResourceType, r.ResourceID,
		logger.Field(ctx, logger.FieldRequestID), encoded)
	if err != nil {
		logger.From(ctx).ErrorContext(ctx, "write audit log",
			slog.String("action", string(r.Action)), slog.String("error", err.Error()))
	}
}

type ListFilter struct {
	OrganizationID uuid.UUID
	Action         string
	ResourceID     *uuid.UUID
}

func (l *Logger) List(ctx context.Context, f ListFilter, p pagination.Params) (pagination.Page[Entry], error) {
	args := []any{f.OrganizationID, p.Limit + 1}
	query := `SELECT id, organization_id, user_id, action, resource_type, resource_id, request_id, metadata, created_at
	          FROM audit_logs WHERE organization_id = $1`

	if f.Action != "" {
		args = append(args, f.Action)
		query += fmt.Sprintf(" AND action = $%d", len(args))
	}
	if f.ResourceID != nil {
		args = append(args, *f.ResourceID)
		query += fmt.Sprintf(" AND resource_id = $%d", len(args))
	}
	if p.Cursor != nil {
		args = append(args, p.Cursor.CreatedAt, p.Cursor.ID)
		query += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $2`

	rows, err := l.db.Query(ctx, query, args...)
	if err != nil {
		return pagination.Page[Entry]{}, fmt.Errorf("query audit logs: %w", err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var e Entry
		var raw []byte
		if err := rows.Scan(&e.ID, &e.OrganizationID, &e.UserID, &e.Action, &e.ResourceType,
			&e.ResourceID, &e.RequestID, &raw, &e.CreatedAt); err != nil {
			return pagination.Page[Entry]{}, fmt.Errorf("scan audit log: %w", err)
		}
		if err := json.Unmarshal(raw, &e.Metadata); err != nil {
			return pagination.Page[Entry]{}, fmt.Errorf("decode audit metadata: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return pagination.Page[Entry]{}, fmt.Errorf("iterate audit logs: %w", err)
	}

	return pagination.Build(entries, p.Limit, func(e Entry) pagination.Cursor {
		return pagination.Cursor{CreatedAt: e.CreatedAt, ID: e.ID.String()}
	}), nil
}
