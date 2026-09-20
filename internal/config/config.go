package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onoja123/analyticsport/pkg/crypto"
)

type Environment string

const (
	EnvDevelopment Environment = "development"
	EnvStaging     Environment = "staging"
	EnvProduction  Environment = "production"
)

func (e Environment) IsProduction() bool { return e == EnvProduction }

type Config struct {
	Env     Environment
	Version string

	HTTP      HTTP
	Log       Log
	Database  Database
	Redis     Redis
	Auth      Auth
	Secrets   Secrets
	Storage   Storage
	Tracking  Tracking
	Worker    Worker
	Providers Providers
	Retention Retention
}

type HTTP struct {
	Port            int
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	IdleTimeout     time.Duration
	ShutdownTimeout time.Duration
	MaxBodyBytes    int64
	CORSOrigins     []string
	TrustedProxies  []string
}

type Log struct {
	Level  string
	Format string
}

type Database struct {
	URL string

	SearchPath      string
	MaxConns        int32
	MinConns        int32
	MaxConnLifetime time.Duration
	ConnectTimeout  time.Duration
	AutoMigrate     bool
}

type Redis struct {
	URL string
}

type Auth struct {
	JWTSecret     []byte
	AccessTTL     time.Duration
	CookieName    string
	CookieDomain  string
	CookieSecure  bool
	SessionIssuer string
}

type Secrets struct {
	EncryptionKey []byte
}

type Storage struct {
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	UseSSL    bool
	Enabled   bool
}

type Tracking struct {
	BaseURL           string
	CDNBaseURL        string
	SessionTimeout    time.Duration
	CollectRateLimit  RateLimit
	AuthRateLimit     RateLimit
	WriteRateLimit    RateLimit
	MaxEventsPerBatch int
	GeoHeaders        []string
	BotFiltering      bool
}

type RateLimit struct {
	Requests int
	Window   time.Duration
}

type Worker struct {
	Concurrency  int
	Queues       map[string]int
	ShutdownWait time.Duration
	HealthPort   int
}

type Providers struct {
	Vercel  OAuthProvider
	Netlify OAuthProvider
	Pxxl    OAuthProvider
}

type OAuthProvider struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
	APIBaseURL   string
	AuthorizeURL string
	TokenURL     string
}

func (p OAuthProvider) OAuthConfigured() bool {
	return p.ClientID != "" && p.ClientSecret != "" && p.RedirectURL != ""
}

type Retention struct {
	DefaultEventDays int
	SweepInterval    time.Duration
}

const (
	defaultVercelAPIBaseURL   = "https://api.vercel.com"
	defaultVercelAuthorizeURL = "https://vercel.com/integrations"
	defaultVercelTokenURL     = "https://api.vercel.com/v2/oauth/access_token"

	defaultNetlifyAPIBaseURL   = "https://api.netlify.com"
	defaultNetlifyAuthorizeURL = "https://app.netlify.com/authorize"
	defaultNetlifyTokenURL     = "https://api.netlify.com/oauth/token"

	defaultPxxlAPIBaseURL = "https://gateway.pxxl.dev/api/v3"
)

func Load() (*Config, error) {
	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	env := Environment(stringOr("APP_ENV", string(EnvDevelopment)))
	switch env {
	case EnvDevelopment, EnvStaging, EnvProduction:
	default:
		collect(fmt.Errorf("APP_ENV must be one of development, staging, production (got %q)", env))
	}

	cfg := &Config{
		Env:     env,
		Version: stringOr("APP_VERSION", "dev"),
	}

	port, err := intOr("APP_PORT", 8080)
	collect(err)
	cfg.HTTP = HTTP{
		Port:            port,
		ReadTimeout:     durationOr(&errs, "HTTP_READ_TIMEOUT", 15*time.Second),
		WriteTimeout:    durationOr(&errs, "HTTP_WRITE_TIMEOUT", 30*time.Second),
		IdleTimeout:     durationOr(&errs, "HTTP_IDLE_TIMEOUT", 90*time.Second),
		ShutdownTimeout: durationOr(&errs, "HTTP_SHUTDOWN_TIMEOUT", 20*time.Second),
		MaxBodyBytes:    int64(intOrDefault(&errs, "HTTP_MAX_BODY_BYTES", 1<<20)),
		CORSOrigins:     listOr("CORS_ALLOWED_ORIGINS", nil),
		TrustedProxies:  listOr("TRUSTED_PROXY_CIDRS", nil),
	}

	cfg.Log = Log{
		Level:  stringOr("LOG_LEVEL", "info"),
		Format: stringOr("LOG_FORMAT", "json"),
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		collect(errors.New("DATABASE_URL is required"))
	} else if _, err := url.Parse(dbURL); err != nil {
		collect(fmt.Errorf("DATABASE_URL is not a valid URL: %w", err))
	}
	cfg.Database = Database{
		URL:             dbURL,
		MaxConns:        int32(intOrDefault(&errs, "DATABASE_MAX_CONNS", 20)),
		MinConns:        int32(intOrDefault(&errs, "DATABASE_MIN_CONNS", 2)),
		MaxConnLifetime: durationOr(&errs, "DATABASE_MAX_CONN_LIFETIME", time.Hour),
		ConnectTimeout:  durationOr(&errs, "DATABASE_CONNECT_TIMEOUT", 10*time.Second),
		AutoMigrate:     boolOr(&errs, "DATABASE_AUTO_MIGRATE", true),
	}

	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		collect(errors.New("REDIS_URL is required"))
	}
	cfg.Redis = Redis{URL: redisURL}

	jwtSecret := os.Getenv("JWT_SECRET")
	const minJWTSecretLength = 32
	if len(jwtSecret) < minJWTSecretLength {
		collect(fmt.Errorf("JWT_SECRET is required and must be at least %d characters", minJWTSecretLength))
	}
	cfg.Auth = Auth{
		JWTSecret:     []byte(jwtSecret),
		AccessTTL:     durationOr(&errs, "AUTH_TOKEN_TTL", 12*time.Hour),
		CookieName:    stringOr("AUTH_COOKIE_NAME", "ap_session"),
		CookieDomain:  os.Getenv("AUTH_COOKIE_DOMAIN"),
		CookieSecure:  boolOr(&errs, "AUTH_COOKIE_SECURE", env.IsProduction()),
		SessionIssuer: stringOr("AUTH_TOKEN_ISSUER", "analyticsport"),
	}

	if raw := os.Getenv("ENCRYPTION_KEY"); raw == "" {
		collect(errors.New("ENCRYPTION_KEY is required (base64-encoded 32-byte key)"))
	} else if key, err := crypto.ParseKey(raw); err != nil {
		collect(fmt.Errorf("ENCRYPTION_KEY is invalid: %w", err))
	} else {
		cfg.Secrets = Secrets{EncryptionKey: key}
	}

	cfg.Storage = Storage{
		Endpoint:  os.Getenv("S3_ENDPOINT"),
		Region:    stringOr("S3_REGION", "us-east-1"),
		Bucket:    os.Getenv("S3_BUCKET"),
		AccessKey: os.Getenv("S3_ACCESS_KEY"),
		SecretKey: os.Getenv("S3_SECRET_KEY"),
		UseSSL:    boolOr(&errs, "S3_USE_SSL", true),
	}
	cfg.Storage.Enabled = cfg.Storage.Endpoint != "" && cfg.Storage.Bucket != ""
	if !cfg.Storage.Enabled && env.IsProduction() {
		collect(errors.New("S3_ENDPOINT and S3_BUCKET are required in production"))
	}

	cfg.Tracking = Tracking{
		BaseURL:           stringOr("TRACKING_BASE_URL", fmt.Sprintf("http://localhost:%d", port)),
		CDNBaseURL:        stringOr("CDN_BASE_URL", fmt.Sprintf("http://localhost:%d", port)),
		SessionTimeout:    durationOr(&errs, "TRACKING_SESSION_TIMEOUT", 30*time.Minute),
		CollectRateLimit:  rateLimitOr(&errs, "TRACKING_RATE_LIMIT", RateLimit{Requests: 600, Window: time.Minute}),
		AuthRateLimit:     rateLimitOr(&errs, "AUTH_RATE_LIMIT", RateLimit{Requests: 10, Window: time.Minute}),
		WriteRateLimit:    rateLimitOr(&errs, "API_WRITE_RATE_LIMIT", RateLimit{Requests: 120, Window: time.Minute}),
		MaxEventsPerBatch: intOrDefault(&errs, "TRACKING_MAX_BATCH", 20),
		GeoHeaders:        listOr("TRUSTED_GEO_HEADERS", []string{"CF-IPCountry", "X-Vercel-IP-Country"}),
		BotFiltering:      boolOr(&errs, "TRACKING_BOT_FILTERING", true),
	}

	cfg.Worker = Worker{
		Concurrency:  intOrDefault(&errs, "WORKER_CONCURRENCY", 10),
		Queues:       parseQueues(&errs, stringOr("WORKER_QUEUES", "critical=6,default=3,low=1")),
		ShutdownWait: durationOr(&errs, "WORKER_SHUTDOWN_TIMEOUT", 30*time.Second),
		HealthPort:   intOrDefault(&errs, "WORKER_HEALTH_PORT", 8081),
	}

	cfg.Providers = Providers{
		Vercel: OAuthProvider{
			ClientID:     os.Getenv("VERCEL_CLIENT_ID"),
			ClientSecret: os.Getenv("VERCEL_CLIENT_SECRET"),
			RedirectURL:  os.Getenv("VERCEL_REDIRECT_URL"),
			APIBaseURL:   stringOr("VERCEL_API_BASE_URL", defaultVercelAPIBaseURL),
			AuthorizeURL: stringOr("VERCEL_AUTHORIZE_URL", defaultVercelAuthorizeURL),
			TokenURL:     stringOr("VERCEL_TOKEN_URL", defaultVercelTokenURL),
		},
		Netlify: OAuthProvider{
			ClientID:     os.Getenv("NETLIFY_CLIENT_ID"),
			ClientSecret: os.Getenv("NETLIFY_CLIENT_SECRET"),
			RedirectURL:  os.Getenv("NETLIFY_REDIRECT_URL"),
			APIBaseURL:   stringOr("NETLIFY_API_BASE_URL", defaultNetlifyAPIBaseURL),
			AuthorizeURL: stringOr("NETLIFY_AUTHORIZE_URL", defaultNetlifyAuthorizeURL),
			TokenURL:     stringOr("NETLIFY_TOKEN_URL", defaultNetlifyTokenURL),
		},
		Pxxl: OAuthProvider{
			APIBaseURL: stringOr("PXXL_API_BASE_URL", defaultPxxlAPIBaseURL),
		},
	}

	cfg.Retention = Retention{
		DefaultEventDays: intOrDefault(&errs, "RETENTION_DEFAULT_DAYS", 90),
		SweepInterval:    durationOr(&errs, "RETENTION_SWEEP_INTERVAL", 24*time.Hour),
	}

	if len(errs) > 0 {
		return nil, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func stringOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func listOr(key string, fallback []string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func intOr(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return v, nil
}

func intOrDefault(errs *[]error, key string, fallback int) int {
	v, err := intOr(key, fallback)
	if err != nil {
		*errs = append(*errs, err)
	}
	return v
}

func durationOr(errs *[]error, key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be a duration such as 30s or 5m: %w", key, err))
		return fallback
	}
	return v
}

func boolOr(errs *[]error, key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s must be a boolean: %w", key, err))
		return fallback
	}
	return v
}

func rateLimitOr(errs *[]error, key string, fallback RateLimit) RateLimit {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	requests, window, ok := strings.Cut(raw, "/")
	if !ok {
		*errs = append(*errs, fmt.Errorf("%s must use the form <requests>/<window>, for example 600/1m", key))
		return fallback
	}
	n, err := strconv.Atoi(strings.TrimSpace(requests))
	if err != nil || n <= 0 {
		*errs = append(*errs, fmt.Errorf("%s request count must be a positive integer", key))
		return fallback
	}
	d, err := time.ParseDuration(strings.TrimSpace(window))
	if err != nil || d <= 0 {
		*errs = append(*errs, fmt.Errorf("%s window must be a positive duration", key))
		return fallback
	}
	return RateLimit{Requests: n, Window: d}
}

func parseQueues(errs *[]error, raw string) map[string]int {
	queues := make(map[string]int)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		name, weight, ok := strings.Cut(pair, "=")
		if !ok {
			*errs = append(*errs, fmt.Errorf("WORKER_QUEUES entry %q must use name=weight", pair))
			continue
		}
		w, err := strconv.Atoi(strings.TrimSpace(weight))
		if err != nil || w <= 0 {
			*errs = append(*errs, fmt.Errorf("WORKER_QUEUES weight for %q must be a positive integer", name))
			continue
		}
		queues[strings.TrimSpace(name)] = w
	}
	if len(queues) == 0 {
		*errs = append(*errs, errors.New("WORKER_QUEUES must define at least one queue"))
	}
	return queues
}
