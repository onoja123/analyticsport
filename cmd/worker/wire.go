package main

import (
	"log/slog"
	"net/http"

	"github.com/hibiken/asynq"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/onoja123/analyticsport/internal/app"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/jobs"
)

func newWorker(redisOpt asynq.RedisConnOpt, cfg *config.Config, application *app.App, log *slog.Logger) *jobs.Worker {
	return jobs.NewWorker(redisOpt, cfg.Worker, application.JobHandlers(), log)
}

func metricsHandler() http.Handler { return promhttp.Handler() }
