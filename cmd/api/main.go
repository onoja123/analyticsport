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
	"github.com/onoja123/analyticsport/internal/httpapi"
	"github.com/onoja123/analyticsport/pkg/logger"
)

const serviceName = "analyticsport-api"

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

	server := httpapi.NewServer(application.HTTPDependencies()).
		HTTPServer(net.JoinHostPort("", fmt.Sprint(cfg.HTTP.Port)))

	serverErr := make(chan error, 1)

	go func() {
		log.Info("api listening",
			slog.Int("port", cfg.HTTP.Port),
			slog.String("environment", string(cfg.Env)))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		log.Info("shutdown signal received, draining connections",
			slog.Duration("timeout", cfg.HTTP.ShutdownTimeout))
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown timed out, closing connections", slog.String("error", err.Error()))
		if closeErr := server.Close(); closeErr != nil {
			return fmt.Errorf("close server: %w", closeErr)
		}
	}

	time.Sleep(shutdownGrace)
	log.Info("api stopped")
	return nil
}

const shutdownGrace = 250 * time.Millisecond
