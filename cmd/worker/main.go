package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/onoja123/analyticsport/internal/app"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/pkg/logger"
)

const serviceName = "analyticsport-worker"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", serviceName, err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := logger.New(os.Stdout, logger.Options{
		Level:   cfg.Log.Level,
		Format:  logger.Format(cfg.Log.Format),
		Service: serviceName,
		Version: cfg.Version,
	})
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application, err := app.New(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer application.Close()

	redisOpt, err := application.RedisConnOpt()
	if err != nil {
		return err
	}

	worker := newWorker(redisOpt, cfg, application, log)
	if err := worker.Start(); err != nil {
		return fmt.Errorf("start worker: %w", err)
	}

	health := healthServer(cfg, application, log)
	healthErr := make(chan error, 1)
	go func() {
		if err := health.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			healthErr <- err
			return
		}
		healthErr <- nil
	}()

	log.Info("worker started",
		slog.Int("concurrency", cfg.Worker.Concurrency),
		slog.Any("queues", cfg.Worker.Queues),
		slog.Int("health_port", cfg.Worker.HealthPort))

	select {
	case err := <-healthErr:
		if err != nil {
			return fmt.Errorf("worker health server: %w", err)
		}
	case <-ctx.Done():
		log.Info("shutdown signal received, draining tasks",
			slog.Duration("timeout", cfg.Worker.ShutdownWait))
	}

	worker.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), healthShutdownTimeout)
	defer cancel()
	if err := health.Shutdown(shutdownCtx); err != nil {
		log.Error("worker health server shutdown", slog.String("error", err.Error()))
	}

	log.Info("worker stopped")
	return nil
}

const healthShutdownTimeout = 5 * time.Second

func healthServer(cfg *config.Config, application *app.App, log *slog.Logger) *http.Server {
	mux := http.NewServeMux()
	checker := application.HealthChecker()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"status":"ok","version":%q}`+"\n", checker.Version)
	})

	mux.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		for name, check := range checker.Checks {
			if err := check(ctx); err != nil && name != "object_storage" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprintf(w, `{"ready":false,"check":%q}`+"\n", name)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ready":true}`+"\n")
	})

	mux.Handle("GET /metrics", metricsHandler())

	return &http.Server{
		Addr:              net.JoinHostPort("", fmt.Sprint(cfg.Worker.HealthPort)),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelError),
	}
}
