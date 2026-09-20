package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

const APIPrefix = "/v1"

func (s *Server) routes() chi.Router {
	r := chi.NewRouter()

	r.Use(requestID)
	r.Use(injectLogger(s.deps.Logger))
	r.Use(recoverPanic)
	r.Use(securityHeaders)
	r.Use(hsts)
	r.Use(requestLogger)
	r.Use(metricsMiddleware)

	r.Get("/health", s.handleHealth)
	r.Get("/ready", s.handleReady)
	r.Handle("/metrics", metricsHandler())
	r.Get("/openapi.json", s.handleOpenAPI)
	r.Get("/docs", s.handleDocs)

	r.Group(func(r chi.Router) {
		r.Use(collectCORS)
		r.Get("/analyticsport.js", s.handleTrackerScript)
		r.Get("/v1/script.js", s.handleTrackerScript)
	})

	r.Route(APIPrefix, func(r chi.Router) {

		r.Group(func(r chi.Router) {
			r.Use(collectCORS)
			r.Use(limitBody(collectMaxBodyBytes))
			r.Post("/collect", s.handleCollect)
			r.Get("/collect", s.handleCollectPixel)
		})

		r.Group(func(r chi.Router) {
			r.Use(dashboardCORS(s.deps.Config.HTTP.CORSOrigins))
			r.Use(limitBody(s.deps.Config.HTTP.MaxBodyBytes))

			r.Route("/auth", func(r chi.Router) {
				authLimit := s.deps.Config.Tracking.AuthRateLimit
				r.With(rateLimit(s.deps.AuthLimiter, "register", authLimit.Requests, authLimit.Window)).
					Post("/register", s.handleRegister)
				r.With(rateLimit(s.deps.AuthLimiter, "login", authLimit.Requests, authLimit.Window)).
					Post("/login", s.handleLogin)
				r.Post("/logout", s.handleLogout)
				r.With(s.authenticated).Get("/me", s.handleMe)
			})

			r.Get("/providers", s.handleListProviders)
			r.Get("/providers/capabilities", s.handleProviderCapabilities)
			r.Get("/providers/{provider}", s.handleGetProvider)

			r.Group(func(r chi.Router) {
				r.Use(s.authenticated)
				writeLimit := s.deps.Config.Tracking.WriteRateLimit
				r.Use(rateLimit(s.deps.WriteLimiter, "api", writeLimit.Requests, writeLimit.Window))

				s.mountOrganizations(r)
				s.mountProjects(r)
			})
		})
	})

	r.NotFound(s.handleNotFound)
	r.MethodNotAllowed(s.handleMethodNotAllowed)
	return r
}

func (s *Server) mountOrganizations(r chi.Router) {
	r.Route("/organizations", func(r chi.Router) {
		r.Post("/", s.handleCreateOrganization)
		r.Get("/", s.handleListOrganizations)

		r.Route("/{organization_id}", func(r chi.Router) {
			r.Get("/", s.handleGetOrganization)
			r.Get("/members", s.handleListMembers)
			r.Post("/members", s.handleAddMember)
			r.Delete("/members/{user_id}", s.handleRemoveMember)
			r.Get("/audit-logs", s.handleListAuditLogs)
			r.Get("/usage", s.handleOrganizationUsage)
			r.Get("/api-keys", s.handleListAPIKeys)
			r.Post("/api-keys", s.handleCreateAPIKey)
			r.Delete("/api-keys/{key_id}", s.handleRevokeAPIKey)
		})
	})
}

func (s *Server) mountProjects(r chi.Router) {
	r.Route("/projects", func(r chi.Router) {
		r.Post("/", s.handleCreateProject)
		r.Get("/", s.handleListProjects)

		r.Route("/{project_id}", func(r chi.Router) {
			r.Get("/", s.handleGetProject)
			r.Patch("/", s.handleUpdateProject)
			r.Delete("/", s.handleDeleteProject)

			r.Get("/tracking", s.handleTrackingStatus)

			r.Route("/domains", func(r chi.Router) {
				r.Get("/", s.handleListDomains)
				r.Post("/", s.handleAddDomain)
				r.Delete("/{domain_id}", s.handleDeleteDomain)
			})

			r.Route("/providers", func(r chi.Router) {
				r.Get("/", s.handleListConnections)
				r.Post("/{provider}/connect", s.handleConnectProvider)
				r.Delete("/{provider}", s.handleDisconnectProvider)
				r.Get("/{provider}/projects", s.handleListRemoteProjects)
				r.Post("/{provider}/oauth/start", s.handleStartOAuth)
			})

			r.Route("/imports", func(r chi.Router) {
				r.Get("/", s.handleListImports)
				r.Post("/", s.handleCreateImport)
				r.Post("/csv", s.handleCreateCSVImport)
				r.Get("/{import_id}", s.handleGetImport)
				r.Post("/{import_id}/cancel", s.handleCancelImport)
				r.Post("/{import_id}/reconcile", s.handleReconcileImport)
				r.Get("/{import_id}/events", s.handleImportEvents)
			})

			r.Route("/analytics", func(r chi.Router) {
				r.Get("/overview", s.handleAnalyticsOverview)
				r.Get("/timeseries", s.handleAnalyticsTimeseries)
				r.Get("/pages", s.breakdownHandler(dimensionPages))
				r.Get("/countries", s.breakdownHandler(dimensionCountries))
				r.Get("/referrers", s.breakdownHandler(dimensionReferrers))
				r.Get("/devices", s.breakdownHandler(dimensionDevices))
				r.Get("/browsers", s.breakdownHandler(dimensionBrowsers))
				r.Get("/os", s.breakdownHandler(dimensionOS))
			})

			r.Route("/exports", func(r chi.Router) {
				r.Get("/", s.handleListExports)
				r.Post("/", s.handleCreateExport)
				r.Get("/{export_id}", s.handleGetExport)
				r.Get("/{export_id}/download", s.handleDownloadExport)
			})

			r.Route("/migrations", func(r chi.Router) {
				r.Get("/", s.handleListMigrations)
				r.Post("/", s.handleCreateMigration)
				r.Get("/current", s.handleCurrentMigration)
				r.Get("/{migration_id}", s.handleGetMigration)
				r.Patch("/{migration_id}", s.handleUpdateMigration)
				r.Post("/{migration_id}/verify-tracking", s.handleVerifyTracking)
				r.Get("/{migration_id}/report", s.handleMigrationReport)
			})
		})
	})
}

func (s *Server) authenticated(next http.Handler) http.Handler {
	a := &authenticator{
		tokens:  s.deps.Auth.Tokens(),
		apiKeys: s.deps.APIKeys,
		cookie:  s.deps.Config.Auth.CookieName,
	}
	return a.middleware(next)
}
