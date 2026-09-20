package logger

import (
	"context"
	"log/slog"
)

type contextKey int

const (
	loggerKey contextKey = iota
	fieldsKey
)

const (
	FieldRequestID      = "request_id"
	FieldUserID         = "user_id"
	FieldOrganizationID = "organization_id"
	FieldProjectID      = "project_id"
	FieldImportID       = "import_id"
	FieldTaskID         = "task_id"
	FieldProvider       = "provider"
)

type fields map[string]string

func WithField(ctx context.Context, key, value string) context.Context {
	if value == "" {
		return ctx
	}
	existing, _ := ctx.Value(fieldsKey).(fields)
	next := make(fields, len(existing)+1)
	for k, v := range existing {
		next[k] = v
	}
	next[key] = value
	return context.WithValue(ctx, fieldsKey, next)
}

func Field(ctx context.Context, key string) string {
	existing, _ := ctx.Value(fieldsKey).(fields)
	return existing[key]
}

func Into(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey, l)
}

func From(ctx context.Context) *slog.Logger {
	l, ok := ctx.Value(loggerKey).(*slog.Logger)
	if !ok {
		return slog.Default()
	}
	return l
}

type contextHandler struct {
	slog.Handler
}

func (h *contextHandler) Handle(ctx context.Context, record slog.Record) error {
	if f, ok := ctx.Value(fieldsKey).(fields); ok {
		for k, v := range f {
			record.AddAttrs(slog.String(k, v))
		}
	}
	return h.Handler.Handle(ctx, record)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{Handler: h.Handler.WithGroup(name)}
}
