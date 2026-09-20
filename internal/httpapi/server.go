package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/exports"
	"github.com/onoja123/analyticsport/internal/imports"
	"github.com/onoja123/analyticsport/internal/migrationflow"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/ratelimit"
	"github.com/onoja123/analyticsport/internal/tracking"
	"github.com/onoja123/analyticsport/internal/usage"
)

type Dependencies struct {
	Config *config.Config
	Logger *slog.Logger

	Auth          *auth.Service
	APIKeys       *auth.APIKeyStore
	Organizations *organizations.Service
	Projects      *projects.Service
	Providers     *providers.Service
	Imports       *imports.Service
	Exports       *exports.Service
	Migrations    *migrationflow.Service
	Tracking      *tracking.Service
	Analytics     *analytics.QueryService
	Audit         *audit.Logger
	Usage         *usage.Recorder

	Extractor *tracking.Extractor
	Health    *HealthChecker

	AuthLimiter  *ratelimit.Limiter
	WriteLimiter *ratelimit.Limiter
}

type Server struct {
	deps   Dependencies
	router chi.Router
}

func NewServer(deps Dependencies) *Server {
	s := &Server{deps: deps}
	s.router = s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.router.ServeHTTP(w, r)
}

func (s *Server) HTTPServer(addr string) *http.Server {
	cfg := s.deps.Config.HTTP
	return &http.Server{
		Addr:              addr,
		Handler:           s,
		ReadHeaderTimeout: cfg.ReadTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ErrorLog:          slog.NewLogLogger(s.deps.Logger.Handler(), slog.LevelError),
	}
}
