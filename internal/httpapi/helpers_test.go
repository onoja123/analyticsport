package httpapi

import (
	"context"
	"io"
	"time"

	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/pkg/logger"
)

func testDependencies() Dependencies {
	cfg := &config.Config{
		Env:     config.EnvDevelopment,
		Version: "test",
		HTTP: config.HTTP{
			Port:         8080,
			MaxBodyBytes: 1 << 20,
			CORSOrigins:  []string{"http://localhost:3000"},
		},
		Auth: config.Auth{
			CookieName:    "ap_session",
			AccessTTL:     time.Hour,
			SessionIssuer: "analyticsport-test",
		},
		Tracking: config.Tracking{
			CollectRateLimit:  config.RateLimit{Requests: 100, Window: time.Minute},
			AuthRateLimit:     config.RateLimit{Requests: 10, Window: time.Minute},
			WriteRateLimit:    config.RateLimit{Requests: 100, Window: time.Minute},
			MaxEventsPerBatch: 20,
		},
	}

	tokens := auth.NewTokenIssuer([]byte("test-secret-that-is-long-enough!!"), cfg.Auth.SessionIssuer, cfg.Auth.AccessTTL)

	return Dependencies{
		Config: cfg,
		Logger: logger.New(io.Discard, logger.Options{Level: "error", Format: logger.FormatJSON}),
		Auth:   auth.NewService(nil, nil, tokens, nil),
		Health: &HealthChecker{Version: cfg.Version, Checks: map[string]func(context.Context) error{}},
	}
}
