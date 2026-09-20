package jobs

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/onoja123/analyticsport/internal/analytics"
)

const (
	TaskImportAnalytics    = "analytics:import"
	TaskAggregateAnalytics = "analytics:aggregate"
	TaskReconcileImport    = "analytics:reconcile"
	TaskExportAnalytics    = "analytics:export"
	TaskProviderSync       = "provider:sync"
	TaskRetentionSweep     = "analytics:retention"
)

const (
	QueueCritical = "critical"
	QueueDefault  = "default"
	QueueLow      = "low"
)

type ImportPayload struct {
	ImportID uuid.UUID `json:"import_id"`
}

type AggregatePayload struct {
	ProjectID uuid.UUID            `json:"project_id"`
	Origin    analytics.DataOrigin `json:"origin"`

	Date string `json:"date"`
}

type ReconcilePayload struct {
	ImportID uuid.UUID `json:"import_id"`
}

type ExportPayload struct {
	ExportID uuid.UUID `json:"export_id"`
}

type ProviderSyncPayload struct {
	ConnectionID uuid.UUID `json:"connection_id,omitempty"`
}

type RetentionPayload struct{}

func newTask(typename string, payload any, opts ...asynq.Option) (*asynq.Task, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", typename, err)
	}
	return asynq.NewTask(typename, encoded, opts...), nil
}

func decodePayload[T any](task *asynq.Task) (T, error) {
	var payload T
	if err := json.Unmarshal(task.Payload(), &payload); err != nil {

		return payload, fmt.Errorf("decode %s payload: %w: %w", task.Type(), err, asynq.SkipRetry)
	}
	return payload, nil
}

var retryDelays = []time.Duration{
	0,
	5 * time.Second,
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
}

var MaxImportRetries = len(retryDelays)
