package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"
	"strings"
	"time"

	"github.com/hibiken/asynq"

	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/pkg/logger"
)

type Worker struct {
	server    *asynq.Server
	scheduler *asynq.Scheduler
	mux       *asynq.ServeMux
	log       *slog.Logger
}

const (
	retentionSchedule = "@every 1h"

	providerSyncSchedule = "@every 6h"
)

func NewWorker(redisOpt asynq.RedisConnOpt, cfg config.Worker, handlers *Handlers, log *slog.Logger) *Worker {
	server := asynq.NewServer(redisOpt, asynq.Config{
		Concurrency:     cfg.Concurrency,
		Queues:          cfg.Queues,
		ShutdownTimeout: cfg.ShutdownWait,
		RetryDelayFunc:  asynq.RetryDelayFunc(retryDelay),
		Logger:          &asynqLogger{log: log},
		ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, task *asynq.Task, err error) {
			retried, _ := asynq.GetRetryCount(ctx)
			maxRetry, _ := asynq.GetMaxRetry(ctx)
			log.ErrorContext(ctx, "task failed",
				slog.String("task_type", task.Type()),
				slog.Int("retry", retried),
				slog.Int("max_retry", maxRetry),
				slog.String("error", err.Error()))
		}),
	})

	mux := asynq.NewServeMux()
	mux.Use(loggingMiddleware(log))
	handlers.Register(mux)

	scheduler := asynq.NewScheduler(redisOpt, &asynq.SchedulerOpts{
		Logger:   &asynqLogger{log: log},
		Location: time.UTC,
	})

	return &Worker{server: server, scheduler: scheduler, mux: mux, log: log}
}

func (w *Worker) Start() error {
	retention, err := newTask(TaskRetentionSweep, RetentionPayload{})
	if err != nil {
		return err
	}
	if _, err := w.scheduler.Register(retentionSchedule, retention,
		asynq.Queue(QueueLow), asynq.Unique(time.Hour)); err != nil {
		return err
	}

	providerSync, err := newTask(TaskProviderSync, ProviderSyncPayload{})
	if err != nil {
		return err
	}
	if _, err := w.scheduler.Register(providerSyncSchedule, providerSync,
		asynq.Queue(QueueLow), asynq.Unique(time.Hour)); err != nil {
		return err
	}

	if err := w.server.Start(w.mux); err != nil {
		return err
	}
	return w.scheduler.Start()
}

func (w *Worker) Stop() {
	w.scheduler.Shutdown()
	w.server.Shutdown()
}

func retryDelay(attempt int, err error, task *asynq.Task) time.Duration {
	index := attempt
	if index >= len(retryDelays) {
		index = len(retryDelays) - 1
	}
	base := retryDelays[index]
	if base == 0 {
		return 0
	}
	const jitterFraction = 0.2
	jitter := time.Duration(rand.Float64() * jitterFraction * float64(base))
	return base - time.Duration(jitterFraction*float64(base)/2) + jitter
}

func loggingMiddleware(log *slog.Logger) asynq.MiddlewareFunc {
	return func(next asynq.Handler) asynq.Handler {
		return asynq.HandlerFunc(func(ctx context.Context, task *asynq.Task) error {
			start := time.Now()
			ctx = logger.Into(ctx, log)

			err := next.ProcessTask(ctx, task)

			attrs := []any{
				slog.String("task_type", task.Type()),
				slog.Duration("duration", time.Since(start)),
			}
			if err != nil {
				log.WarnContext(ctx, "task finished with error", append(attrs, slog.String("error", err.Error()))...)
				return err
			}
			log.InfoContext(ctx, "task finished", attrs...)
			return nil
		})
	}
}

type asynqLogger struct {
	log *slog.Logger
}

func (l *asynqLogger) Debug(args ...any) { l.log.Debug(joinArgs(args)) }
func (l *asynqLogger) Info(args ...any)  { l.log.Info(joinArgs(args)) }
func (l *asynqLogger) Warn(args ...any)  { l.log.Warn(joinArgs(args)) }
func (l *asynqLogger) Error(args ...any) { l.log.Error(joinArgs(args)) }
func (l *asynqLogger) Fatal(args ...any) { l.log.Error(joinArgs(args)) }

func joinArgs(args []any) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		parts = append(parts, toString(arg))
	}
	return strings.Join(parts, " ")
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
