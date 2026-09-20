package config

import (
	"strings"
	"testing"
	"time"
)

func minimalEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://postgres@localhost:5432/analyticsport")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("JWT_SECRET", strings.Repeat("s", 32))
	t.Setenv("ENCRYPTION_KEY", "gu9YbUq7C2WcJx0hVJ4t8Q1kPZrM6nD3sT5vXyA0bE8=")
}

func TestLoadAppliesDefaults(t *testing.T) {
	minimalEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if cfg.Env != EnvDevelopment {
		t.Errorf("env = %q, want development", cfg.Env)
	}
	if cfg.HTTP.Port != 8080 {
		t.Errorf("port = %d, want 8080", cfg.HTTP.Port)
	}
	if cfg.Auth.AccessTTL != 12*time.Hour {
		t.Errorf("token ttl = %v", cfg.Auth.AccessTTL)
	}
	if cfg.Tracking.CollectRateLimit.Requests != 600 || cfg.Tracking.CollectRateLimit.Window != time.Minute {
		t.Errorf("collect rate limit = %+v", cfg.Tracking.CollectRateLimit)
	}
	if len(cfg.Secrets.EncryptionKey) != 32 {
		t.Errorf("encryption key length = %d, want 32", len(cfg.Secrets.EncryptionKey))
	}
	if cfg.Storage.Enabled {
		t.Error("object storage should be disabled when no bucket is configured")
	}

	if cfg.Auth.CookieSecure {
		t.Error("cookies should not be Secure by default outside production")
	}
	if cfg.Providers.Vercel.APIBaseURL != defaultVercelAPIBaseURL {
		t.Errorf("vercel base url = %q", cfg.Providers.Vercel.APIBaseURL)
	}
	if cfg.Providers.Pxxl.APIBaseURL != defaultPxxlAPIBaseURL {
		t.Errorf("pxxl base url = %q", cfg.Providers.Pxxl.APIBaseURL)
	}
}

func TestLoadRejectsMissingRequiredValues(t *testing.T) {
	tests := []struct {
		name    string
		unset   string
		wantMsg string
	}{
		{"database", "DATABASE_URL", "DATABASE_URL"},
		{"redis", "REDIS_URL", "REDIS_URL"},
		{"jwt secret", "JWT_SECRET", "JWT_SECRET"},
		{"encryption key", "ENCRYPTION_KEY", "ENCRYPTION_KEY"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			minimalEnv(t)
			t.Setenv(tc.unset, "")

			_, err := Load()
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not mention %s", err, tc.wantMsg)
			}
		})
	}
}

func TestLoadReportsEveryProblemAtOnce(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("REDIS_URL", "")
	t.Setenv("JWT_SECRET", "")
	t.Setenv("ENCRYPTION_KEY", "")

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"DATABASE_URL", "REDIS_URL", "JWT_SECRET", "ENCRYPTION_KEY"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestLoadRejectsWeakSecrets(t *testing.T) {
	minimalEnv(t)
	t.Setenv("JWT_SECRET", "too-short")

	if _, err := Load(); err == nil {
		t.Fatal("a short JWT secret was accepted")
	}
}

func TestLoadRejectsInvalidEncryptionKey(t *testing.T) {
	for _, key := range []string{"not-base64!!", "c2hvcnQ=", strings.Repeat("a", 10)} {
		t.Run(key, func(t *testing.T) {
			minimalEnv(t)
			t.Setenv("ENCRYPTION_KEY", key)

			if _, err := Load(); err == nil {
				t.Fatal("an invalid encryption key was accepted")
			}
		})
	}
}

func TestLoadParsesRateLimits(t *testing.T) {
	tests := []struct {
		value        string
		wantRequests int
		wantWindow   time.Duration
		wantErr      bool
	}{
		{value: "100/1m", wantRequests: 100, wantWindow: time.Minute},
		{value: "5/10s", wantRequests: 5, wantWindow: 10 * time.Second},
		{value: "1/1h", wantRequests: 1, wantWindow: time.Hour},
		{value: "100", wantErr: true},
		{value: "0/1m", wantErr: true},
		{value: "-1/1m", wantErr: true},
		{value: "100/forever", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			minimalEnv(t)
			t.Setenv("AUTH_RATE_LIMIT", tc.value)

			cfg, err := Load()
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			got := cfg.Tracking.AuthRateLimit
			if got.Requests != tc.wantRequests || got.Window != tc.wantWindow {
				t.Fatalf("rate limit = %+v", got)
			}
		})
	}
}

func TestLoadParsesWorkerQueues(t *testing.T) {
	minimalEnv(t)
	t.Setenv("WORKER_QUEUES", "critical=10,default=5")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Worker.Queues["critical"] != 10 || cfg.Worker.Queues["default"] != 5 {
		t.Fatalf("queues = %v", cfg.Worker.Queues)
	}

	minimalEnv(t)
	t.Setenv("WORKER_QUEUES", "")
	if cfg, err := Load(); err != nil || len(cfg.Worker.Queues) == 0 {
		t.Fatalf("an empty WORKER_QUEUES did not fall back to the default: %v", err)
	}

	for _, invalid := range []string{"critical", "critical=0", "critical=x", ","} {
		t.Run("invalid "+invalid, func(t *testing.T) {
			minimalEnv(t)
			t.Setenv("WORKER_QUEUES", invalid)
			if _, err := Load(); err == nil {
				t.Fatal("an invalid queue definition was accepted")
			}
		})
	}
}

func TestProductionRequiresObjectStorage(t *testing.T) {
	minimalEnv(t)
	t.Setenv("APP_ENV", "production")

	if _, err := Load(); err == nil {
		t.Fatal("production started without object storage configured")
	}

	t.Setenv("S3_ENDPOINT", "https://s3.example.com")
	t.Setenv("S3_BUCKET", "analyticsport")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Storage.Enabled {
		t.Fatal("object storage was not enabled")
	}

	if !cfg.Auth.CookieSecure {
		t.Fatal("cookies are not Secure in production")
	}
}

func TestLoadRejectsUnknownEnvironment(t *testing.T) {
	minimalEnv(t)
	t.Setenv("APP_ENV", "qa")

	if _, err := Load(); err == nil {
		t.Fatal("an unknown APP_ENV was accepted")
	}
}

func TestOAuthConfigured(t *testing.T) {
	tests := []struct {
		name     string
		provider OAuthProvider
		want     bool
	}{
		{"complete", OAuthProvider{ClientID: "id", ClientSecret: "secret", RedirectURL: "https://x"}, true},
		{"missing redirect", OAuthProvider{ClientID: "id", ClientSecret: "secret"}, false},
		{"missing secret", OAuthProvider{ClientID: "id", RedirectURL: "https://x"}, false},
		{"empty", OAuthProvider{}, false},
	}

	for _, tc := range tests {
		if got := tc.provider.OAuthConfigured(); got != tc.want {
			t.Errorf("%s: configured = %v, want %v", tc.name, got, tc.want)
		}
	}
}
