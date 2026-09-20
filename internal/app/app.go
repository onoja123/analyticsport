package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/internal/exports"
	"github.com/onoja123/analyticsport/internal/httpapi"
	"github.com/onoja123/analyticsport/internal/imports"
	"github.com/onoja123/analyticsport/internal/jobs"
	"github.com/onoja123/analyticsport/internal/migrationflow"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/ratelimit"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/internal/tracking"
	"github.com/onoja123/analyticsport/internal/usage"
	"github.com/onoja123/analyticsport/internal/users"
	"github.com/onoja123/analyticsport/migrations"
	"github.com/onoja123/analyticsport/pkg/crypto"
	"github.com/onoja123/analyticsport/pkg/httpclient"
)

type App struct {
	Config *config.Config
	Logger *slog.Logger

	DB      *database.Pool
	Redis   *redis.Client
	Queue   *jobs.Client
	Storage *storage.Client

	Registry *providers.Registry

	Users         *users.Service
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

	Extractor  *tracking.Extractor
	Aggregator *analytics.Aggregator
	Retention  *analytics.Retention

	Pipeline  *imports.Pipeline
	Generator *exports.Generator

	ImportStore *imports.Store
	ExportStore *exports.Store
	Connections *providers.ConnectionStore

	authLimiter  *ratelimit.Limiter
	writeLimiter *ratelimit.Limiter
}

const providerHTTPTimeout = 60 * time.Second

func New(ctx context.Context, cfg *config.Config, log *slog.Logger) (*App, error) {
	pool, err := database.Connect(ctx, cfg.Database)
	if err != nil {
		return nil, err
	}

	if cfg.Database.AutoMigrate {
		if err := pool.Migrate(ctx, migrations.FS, log); err != nil {
			pool.Close()
			return nil, err
		}
	}

	redisOpts, err := redis.ParseURL(cfg.Redis.URL)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	redisClient := redis.NewClient(redisOpts)
	if err := redisClient.Ping(ctx).Err(); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}

	objectStorage, err := storage.New(ctx, cfg.Storage)
	if err != nil {
		_ = redisClient.Close()
		pool.Close()
		return nil, err
	}

	secrets, err := crypto.NewAESSecretManager(cfg.Secrets.EncryptionKey)
	if err != nil {
		_ = redisClient.Close()
		pool.Close()
		return nil, err
	}

	app := &App{
		Config:  cfg,
		Logger:  log,
		DB:      pool,
		Redis:   redisClient,
		Storage: objectStorage,
		Queue:   jobs.NewClient(asynq.RedisClientOpt{Addr: redisOpts.Addr, Password: redisOpts.Password, DB: redisOpts.DB}),
	}

	app.Audit = audit.New(pool)
	app.Usage = usage.NewRecorder(pool)

	userStore := users.NewStore(pool)
	app.Users = users.NewService(userStore, crypto.NewPasswordHasher(crypto.DefaultArgon2idParams()))

	orgStore := organizations.NewStore(pool)
	app.Organizations = organizations.NewService(pool, orgStore, userStore, app.Audit)

	tokens := auth.NewTokenIssuer(cfg.Auth.JWTSecret, cfg.Auth.SessionIssuer, cfg.Auth.AccessTTL)
	app.APIKeys = auth.NewAPIKeyStore(pool)
	app.Auth = auth.NewService(app.Users, app.Organizations, tokens, app.Audit)

	projectStore := projects.NewStore(pool)
	domainStore := projects.NewDomainStore(pool)
	app.Projects = projects.NewService(projectStore, domainStore, app.Organizations, app.Audit,
		cfg.Tracking.BaseURL, cfg.Tracking.CDNBaseURL)

	providerHTTP := httpclient.New(
		httpclient.WithRetryPolicy(httpclient.DefaultRetryPolicy()),
		httpclient.WithHTTPClient(newProviderHTTPClient(providerHTTPTimeout)),
	)
	app.Registry = BuildProviderRegistry(cfg, providerHTTP)
	app.Connections = providers.NewConnectionStore(pool, secrets)
	app.Providers = providers.NewService(app.Registry, app.Connections, app.Projects, app.Audit,
		providers.NewOAuthStates(redisClient), cfg.Providers)

	eventStore := analytics.NewEventStore(pool)
	factStore := analytics.NewFactStore(pool)
	app.Analytics = analytics.NewQueryService(pool, eventStore)
	app.Aggregator = analytics.NewAggregator(pool)
	app.Retention = analytics.NewRetention(pool)

	app.ImportStore = imports.NewStore(pool)
	payloadStore := imports.NewPayloadStore(pool)
	app.Imports = imports.NewService(app.ImportStore, payloadStore, app.Projects, app.Connections,
		app.Registry, app.Queue, app.Audit, app.Usage)
	app.Pipeline = imports.NewPipeline(app.ImportStore, payloadStore, factStore, app.Aggregator,
		projectStore, app.Connections, app.Registry, objectStorage, app.Audit)

	app.ExportStore = exports.NewStore(pool)
	exportFiles := exports.NewFileStore(pool)
	app.Exports = exports.NewService(app.ExportStore, exportFiles, app.Projects, app.Queue,
		objectStorage, app.Audit, app.Usage)
	app.Generator = exports.NewGenerator(app.ExportStore, exportFiles, app.Analytics, eventStore,
		projectStore, objectStorage, app.Audit)

	app.Migrations = migrationflow.NewService(migrationflow.NewStore(pool), app.Projects,
		app.Registry, app.Connections, app.Analytics, app.Audit)

	trustedProxies, err := tracking.NewTrustedProxies(cfg.HTTP.TrustedProxies)
	if err != nil {
		app.Close()
		return nil, fmt.Errorf("parse TRUSTED_PROXY_CIDRS: %w", err)
	}
	app.Extractor = tracking.NewExtractor(trustedProxies, cfg.Tracking.GeoHeaders)

	collectLimiter := ratelimit.New(redisClient, "ratelimit:collect", true)
	app.authLimiter = ratelimit.New(redisClient, "ratelimit:auth", false)
	app.writeLimiter = ratelimit.New(redisClient, "ratelimit:write", false)

	app.Tracking = tracking.NewService(projectStore, domainStore, eventStore,
		tracking.NewResolver(redisClient, cfg.Tracking.SessionTimeout),
		collectLimiter, app.Extractor, app.Usage, app.Queue, cfg.Tracking)

	return app, nil
}

func (a *App) Close() {
	if a.Queue != nil {
		if err := a.Queue.Close(); err != nil {
			a.Logger.Error("close job queue", slog.String("error", err.Error()))
		}
	}
	if a.Redis != nil {
		if err := a.Redis.Close(); err != nil {
			a.Logger.Error("close redis", slog.String("error", err.Error()))
		}
	}
	if a.DB != nil {
		a.DB.Close()
	}
}

func (a *App) HTTPDependencies() httpapi.Dependencies {
	return httpapi.Dependencies{
		Config:        a.Config,
		Logger:        a.Logger,
		Auth:          a.Auth,
		APIKeys:       a.APIKeys,
		Organizations: a.Organizations,
		Projects:      a.Projects,
		Providers:     a.Providers,
		Imports:       a.Imports,
		Exports:       a.Exports,
		Migrations:    a.Migrations,
		Tracking:      a.Tracking,
		Analytics:     a.Analytics,
		Audit:         a.Audit,
		Usage:         a.Usage,
		Extractor:     a.Extractor,
		Health:        a.HealthChecker(),
		AuthLimiter:   a.authLimiter,
		WriteLimiter:  a.writeLimiter,
	}
}

func (a *App) HealthChecker() *httpapi.HealthChecker {
	return &httpapi.HealthChecker{
		Version: a.Config.Version,
		Checks: map[string]func(context.Context) error{
			"postgres": func(ctx context.Context) error {
				return a.DB.Ping(ctx)
			},
			"redis": func(ctx context.Context) error {
				return a.Redis.Ping(ctx).Err()
			},
			"object_storage": func(ctx context.Context) error {
				return a.Storage.Ping(ctx)
			},
		},
	}
}

func (a *App) JobHandlers() *jobs.Handlers {
	return &jobs.Handlers{
		Imports:     a.Pipeline,
		ImportStore: a.ImportStore,
		Exports:     a.Generator,
		ExportStore: a.ExportStore,
		Aggregator:  a.Aggregator,
		Retention:   a.Retention,
		Projects:    a.Projects.Store(),
		Connections: a.Connections,
		Registry:    a.Registry,
		Storage:     a.Storage,
		Logger:      a.Logger,
	}
}

func (a *App) RedisConnOpt() (asynq.RedisConnOpt, error) {
	opts, err := redis.ParseURL(a.Config.Redis.URL)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	return asynq.RedisClientOpt{Addr: opts.Addr, Password: opts.Password, DB: opts.DB}, nil
}
