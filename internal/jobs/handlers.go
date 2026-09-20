package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/exports"
	"github.com/onoja123/analyticsport/internal/imports"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/pkg/logger"
)

type Handlers struct {
	Imports     *imports.Pipeline
	ImportStore *imports.Store
	Exports     *exports.Generator
	ExportStore *exports.Store
	Aggregator  *analytics.Aggregator
	Retention   *analytics.Retention
	Projects    *projects.Store
	Connections *providers.ConnectionStore
	Registry    *providers.Registry
	Storage     *storage.Client
	Logger      *slog.Logger
}

func (h *Handlers) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(TaskImportAnalytics, h.handleImport)
	mux.HandleFunc(TaskAggregateAnalytics, h.handleAggregate)
	mux.HandleFunc(TaskReconcileImport, h.handleReconcile)
	mux.HandleFunc(TaskExportAnalytics, h.handleExport)
	mux.HandleFunc(TaskProviderSync, h.handleProviderSync)
	mux.HandleFunc(TaskRetentionSweep, h.handleRetention)
}

func (h *Handlers) handleImport(ctx context.Context, task *asynq.Task) error {
	payload, err := decodePayload[ImportPayload](task)
	if err != nil {
		return err
	}

	ctx = h.contextFor(ctx, task)
	if err := h.Imports.Run(ctx, payload.ImportID); err != nil {
		if errors.Is(err, imports.ErrRetryable) {
			return fmt.Errorf("import %s hit a transient failure: %w", payload.ImportID, err)
		}
		return err
	}
	return nil
}

func (h *Handlers) handleAggregate(ctx context.Context, task *asynq.Task) error {
	payload, err := decodePayload[AggregatePayload](task)
	if err != nil {
		return err
	}
	day, err := analytics.ParseDate(payload.Date)
	if err != nil {
		return fmt.Errorf("%w: %w", err, asynq.SkipRetry)
	}
	origin, err := analytics.ParseDataOrigin(string(payload.Origin))
	if err != nil {
		return fmt.Errorf("%w: %w", err, asynq.SkipRetry)
	}

	ctx = h.contextFor(ctx, task)
	ctx = logger.WithField(ctx, logger.FieldProjectID, payload.ProjectID.String())

	return h.Aggregator.Recompute(ctx, payload.ProjectID, origin, analytics.DateRange{From: day, To: day})
}

func (h *Handlers) handleReconcile(ctx context.Context, task *asynq.Task) error {
	payload, err := decodePayload[ReconcilePayload](task)
	if err != nil {
		return err
	}

	ctx = h.contextFor(ctx, task)
	ctx = logger.WithField(ctx, logger.FieldImportID, payload.ImportID.String())
	return h.Imports.Reconcile(ctx, payload.ImportID)
}

func (h *Handlers) handleExport(ctx context.Context, task *asynq.Task) error {
	payload, err := decodePayload[ExportPayload](task)
	if err != nil {
		return err
	}
	ctx = h.contextFor(ctx, task)
	return h.Exports.Run(ctx, payload.ExportID)
}

const staleConnectionAge = 24 * time.Hour

const maxSyncPerSweep = 200

func (h *Handlers) handleProviderSync(ctx context.Context, task *asynq.Task) error {
	payload, err := decodePayload[ProviderSyncPayload](task)
	if err != nil {
		return err
	}
	ctx = h.contextFor(ctx, task)

	if payload.ConnectionID != uuid.Nil {
		return h.syncConnection(ctx, payload.ConnectionID)
	}

	stale, err := h.Connections.ListStale(ctx, time.Now().UTC().Add(-staleConnectionAge), maxSyncPerSweep)
	if err != nil {
		return err
	}

	log := logger.From(ctx)
	for _, id := range stale {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := h.syncConnection(ctx, id); err != nil {
			log.WarnContext(ctx, "provider sync failed",
				slog.String("connection_id", id.String()), slog.String("error", err.Error()))
		}
	}
	return nil
}

func (h *Handlers) syncConnection(ctx context.Context, connectionID uuid.UUID) error {
	stored, err := h.Connections.ByID(ctx, connectionID)
	if err != nil {
		return err
	}
	provider, err := h.Registry.Get(stored.Provider)
	if err != nil {
		return err
	}
	if !provider.Capabilities().RequiresConnection {
		return nil
	}

	conn, err := h.Connections.Decrypt(stored)
	if err != nil {
		return h.Connections.MarkStatus(ctx, stored.ID, providers.StatusError, err.Error())
	}

	if _, err := provider.ListProjects(ctx, conn); err != nil {
		switch providers.Kind(err) {
		case providers.KindAuthentication:
			return h.Connections.MarkStatus(ctx, stored.ID, providers.StatusExpired, err.Error())
		case providers.KindPermission:
			return h.Connections.MarkStatus(ctx, stored.ID, providers.StatusError, err.Error())
		case providers.KindRateLimit, providers.KindUnavailable:

			return err
		default:
			return h.Connections.MarkStatus(ctx, stored.ID, providers.StatusError, err.Error())
		}
	}
	return h.Connections.MarkStatus(ctx, stored.ID, providers.StatusConnected, "")
}

const expiredExportBatch = 500

func (h *Handlers) handleRetention(ctx context.Context, task *asynq.Task) error {
	ctx = h.contextFor(ctx, task)
	log := logger.From(ctx)

	policies, err := h.Retention.Policies(ctx)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	for _, policy := range policies {
		if err := ctx.Err(); err != nil {
			return err
		}
		cutoff := now.AddDate(0, 0, -policy.Days).Truncate(24 * time.Hour)

		result, err := h.Retention.Sweep(ctx, policy.ProjectID, cutoff)
		if err != nil {

			log.ErrorContext(ctx, "retention sweep failed",
				slog.String("project_id", policy.ProjectID.String()), slog.String("error", err.Error()))
			continue
		}
		if result.Events+result.Facts+result.Aggregates > 0 {
			log.InfoContext(ctx, "retention sweep removed expired analytics",
				slog.String("project_id", policy.ProjectID.String()),
				slog.String("cutoff", analytics.FormatDate(cutoff)),
				slog.Int64("events", result.Events),
				slog.Int64("facts", result.Facts),
				slog.Int64("aggregate_rows", result.Aggregates))
		}
	}

	keys, err := h.ExportStore.DeleteExpired(ctx, now, expiredExportBatch)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := h.Storage.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrDisabled) {
			log.WarnContext(ctx, "delete expired export object",
				slog.String("key", key), slog.String("error", err.Error()))
		}
	}
	return nil
}

func (h *Handlers) contextFor(ctx context.Context, task *asynq.Task) context.Context {
	ctx = logger.Into(ctx, h.Logger)
	if id, ok := asynq.GetTaskID(ctx); ok {
		ctx = logger.WithField(ctx, logger.FieldTaskID, id)
	}
	return logger.WithField(ctx, "task_type", task.Type())
}
