package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/onoja123/analyticsport/internal/analytics"
)

type Client struct {
	asynq *asynq.Client
}

func NewClient(redisOpt asynq.RedisConnOpt) *Client {
	return &Client{asynq: asynq.NewClient(redisOpt)}
}

func (c *Client) Close() error { return c.asynq.Close() }

func (c *Client) EnqueueImport(ctx context.Context, importID uuid.UUID) error {
	task, err := newTask(TaskImportAnalytics, ImportPayload{ImportID: importID})
	if err != nil {
		return err
	}

	_, err = c.asynq.EnqueueContext(ctx, task,
		asynq.TaskID(taskIDFor(TaskImportAnalytics, importID)),
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(MaxImportRetries),
		asynq.Timeout(importTimeout),
		asynq.Retention(taskRetention),
	)
	if isDuplicate(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("enqueue import task: %w", err)
	}
	return nil
}

const (
	aggregationDelay  = 20 * time.Second
	aggregationWindow = 90 * time.Second

	importTimeout = 2 * time.Hour
	exportTimeout = 30 * time.Minute
	taskRetention = 24 * time.Hour
)

func (c *Client) ScheduleTrackedAggregation(ctx context.Context, projectID uuid.UUID, day time.Time) error {
	return c.enqueueAggregation(ctx, projectID, analytics.OriginTracked, day, aggregationDelay)
}

func (c *Client) enqueueAggregation(ctx context.Context, projectID uuid.UUID, origin analytics.DataOrigin, day time.Time, delay time.Duration) error {
	task, err := newTask(TaskAggregateAnalytics, AggregatePayload{
		ProjectID: projectID,
		Origin:    origin,
		Date:      analytics.FormatDate(day),
	})
	if err != nil {
		return err
	}

	opts := []asynq.Option{
		asynq.Queue(QueueCritical),
		asynq.MaxRetry(3),
		asynq.Unique(aggregationWindow),
		asynq.Retention(time.Hour),
	}
	if delay > 0 {
		opts = append(opts, asynq.ProcessIn(delay))
	}

	if _, err := c.asynq.EnqueueContext(ctx, task, opts...); err != nil {
		if isDuplicate(err) {
			return nil
		}
		return fmt.Errorf("enqueue aggregation task: %w", err)
	}
	return nil
}

func (c *Client) EnqueueExport(ctx context.Context, exportID uuid.UUID) error {
	task, err := newTask(TaskExportAnalytics, ExportPayload{ExportID: exportID})
	if err != nil {
		return err
	}
	_, err = c.asynq.EnqueueContext(ctx, task,
		asynq.TaskID(taskIDFor(TaskExportAnalytics, exportID)),
		asynq.Queue(QueueLow),
		asynq.MaxRetry(3),
		asynq.Timeout(exportTimeout),
		asynq.Retention(taskRetention),
	)
	if isDuplicate(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("enqueue export task: %w", err)
	}
	return nil
}

func (c *Client) EnqueueProviderSync(ctx context.Context, connectionID uuid.UUID) error {
	task, err := newTask(TaskProviderSync, ProviderSyncPayload{ConnectionID: connectionID})
	if err != nil {
		return err
	}
	_, err = c.asynq.EnqueueContext(ctx, task,
		asynq.Queue(QueueLow),
		asynq.MaxRetry(2),
		asynq.Unique(time.Hour),
	)
	if isDuplicate(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("enqueue provider sync task: %w", err)
	}
	return nil
}

func (c *Client) EnqueueReconcile(ctx context.Context, importID uuid.UUID) error {
	task, err := newTask(TaskReconcileImport, ReconcilePayload{ImportID: importID})
	if err != nil {
		return err
	}
	_, err = c.asynq.EnqueueContext(ctx, task,
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(3),
		asynq.Unique(time.Minute),
	)
	if isDuplicate(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("enqueue reconcile task: %w", err)
	}
	return nil
}

func taskIDFor(typename string, id uuid.UUID) string {
	return typename + ":" + id.String()
}

func isDuplicate(err error) bool {
	return errors.Is(err, asynq.ErrDuplicateTask) || errors.Is(err, asynq.ErrTaskIDConflict)
}
