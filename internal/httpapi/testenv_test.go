package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/audit"
	"github.com/onoja123/analyticsport/internal/auth"
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/exports"
	"github.com/onoja123/analyticsport/internal/httpapi"
	"github.com/onoja123/analyticsport/internal/imports"
	"github.com/onoja123/analyticsport/internal/migrationflow"
	"github.com/onoja123/analyticsport/internal/organizations"
	"github.com/onoja123/analyticsport/internal/projects"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/providers/brimble"
	"github.com/onoja123/analyticsport/internal/providers/cloudflare"
	"github.com/onoja123/analyticsport/internal/providers/netlify"
	"github.com/onoja123/analyticsport/internal/providers/pxxl"
	"github.com/onoja123/analyticsport/internal/providers/vercel"
	"github.com/onoja123/analyticsport/internal/ratelimit"
	"github.com/onoja123/analyticsport/internal/storage"
	"github.com/onoja123/analyticsport/internal/testsupport"
	"github.com/onoja123/analyticsport/internal/tracking"
	"github.com/onoja123/analyticsport/internal/usage"
	"github.com/onoja123/analyticsport/internal/users"
	"github.com/onoja123/analyticsport/pkg/crypto"
	"github.com/onoja123/analyticsport/pkg/logger"
)

type testQueue struct {
	mu           sync.Mutex
	imports      []uuid.UUID
	reconciles   []uuid.UUID
	exports      []uuid.UUID
	aggregations []aggregationRequest

	pipeline   *imports.Pipeline
	generator  *exports.Generator
	aggregator *analytics.Aggregator
}

type aggregationRequest struct {
	projectID uuid.UUID
	day       time.Time
}

func (q *testQueue) EnqueueImport(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.imports = append(q.imports, id)
	return nil
}

func (q *testQueue) EnqueueReconcile(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reconciles = append(q.reconciles, id)
	return nil
}

func (q *testQueue) EnqueueExport(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.exports = append(q.exports, id)
	return nil
}

func (q *testQueue) ScheduleTrackedAggregation(_ context.Context, projectID uuid.UUID, day time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.aggregations = append(q.aggregations, aggregationRequest{projectID: projectID, day: day})
	return nil
}

func (q *testQueue) drain(t *testing.T, ctx context.Context) {
	t.Helper()

	q.mu.Lock()
	importIDs, reconcileIDs := q.imports, q.reconciles
	exportIDs, aggregations := q.exports, q.aggregations
	q.imports, q.reconciles, q.exports, q.aggregations = nil, nil, nil, nil
	q.mu.Unlock()

	for _, id := range importIDs {
		if err := q.pipeline.Run(ctx, id); err != nil {
			t.Fatalf("run import %s: %v", id, err)
		}
	}
	for _, id := range reconcileIDs {
		if err := q.pipeline.Reconcile(ctx, id); err != nil {
			t.Fatalf("reconcile import %s: %v", id, err)
		}
	}
	for _, req := range aggregations {
		r := analytics.DateRange{From: req.day, To: req.day}
		if err := q.aggregator.Recompute(ctx, req.projectID, analytics.OriginTracked, r); err != nil {
			t.Fatalf("aggregate %s: %v", req.projectID, err)
		}
	}
	for _, id := range exportIDs {
		if err := q.generator.Run(ctx, id); err != nil {
			t.Fatalf("run export %s: %v", id, err)
		}
	}
}

type env struct {
	t      *testing.T
	ctx    context.Context
	server *httptest.Server
	queue  *testQueue
	token  string
}

func newEnv(t *testing.T) *env {
	t.Helper()

	pool := testsupport.Pool(t)
	redisClient := testsupport.Redis(t)
	ctx := testsupport.Context(t)

	quiet := logger.New(io.Discard, logger.Options{Level: "error", Format: logger.FormatJSON})
	slog.SetDefault(quiet)

	cfg := &config.Config{
		Env:     config.EnvDevelopment,
		Version: "test",
		HTTP: config.HTTP{
			Port: 0, MaxBodyBytes: 1 << 20, CORSOrigins: []string{"http://localhost:3000"},
		},
		Auth: config.Auth{
			JWTSecret: []byte("test-secret-that-is-long-enough!!"),
			AccessTTL: time.Hour, CookieName: "ap_session", SessionIssuer: "analyticsport-test",
		},
		Tracking: config.Tracking{
			BaseURL: "http://localhost", CDNBaseURL: "http://localhost",
			SessionTimeout:    30 * time.Minute,
			CollectRateLimit:  config.RateLimit{Requests: 1000, Window: time.Minute},
			AuthRateLimit:     config.RateLimit{Requests: 1000, Window: time.Minute},
			WriteRateLimit:    config.RateLimit{Requests: 1000, Window: time.Minute},
			MaxEventsPerBatch: 20,
			BotFiltering:      true,
		},
	}

	secrets, err := crypto.NewAESSecretManager(make([]byte, crypto.KeySize))
	if err != nil {
		t.Fatalf("secret manager: %v", err)
	}

	auditLog := audit.New(pool)
	usageRecorder := usage.NewRecorder(pool)

	userStore := users.NewStore(pool)
	userSvc := users.NewService(userStore, crypto.NewPasswordHasher(crypto.Argon2idParams{

		Memory: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
	}))
	orgSvc := organizations.NewService(pool, organizations.NewStore(pool), userStore, auditLog)

	tokens := auth.NewTokenIssuer(cfg.Auth.JWTSecret, cfg.Auth.SessionIssuer, cfg.Auth.AccessTTL)
	authSvc := auth.NewService(userSvc, orgSvc, tokens, auditLog)

	projectStore := projects.NewStore(pool)
	domainStore := projects.NewDomainStore(pool)
	projectSvc := projects.NewService(projectStore, domainStore, orgSvc, auditLog,
		cfg.Tracking.BaseURL, cfg.Tracking.CDNBaseURL)

	registry := providers.NewRegistry(
		vercel.New(vercel.Options{BaseURL: "https://api.vercel.com"}),
		providers.NewManual(),
		netlify.New(netlify.Options{BaseURL: "https://api.netlify.com"}),
		pxxl.New(pxxl.Options{BaseURL: "https://gateway.pxxl.dev/api/v3"}),
		brimble.New(),
		cloudflare.New(),
	)
	connections := providers.NewConnectionStore(pool, secrets)
	providerSvc := providers.NewService(registry, connections, projectSvc, auditLog,
		providers.NewOAuthStates(redisClient), cfg.Providers)

	events := analytics.NewEventStore(pool)
	facts := analytics.NewFactStore(pool)
	queries := analytics.NewQueryService(pool, events)
	aggregator := analytics.NewAggregator(pool)

	importStore := imports.NewStore(pool)
	payloads := imports.NewPayloadStore(pool)
	exportStore := exports.NewStore(pool)
	exportFiles := exports.NewFileStore(pool)

	var objectStorage *storage.Client
	queue := &testQueue{
		pipeline: imports.NewPipeline(importStore, payloads, facts, aggregator, projectStore,
			connections, registry, objectStorage, auditLog),
		generator: exports.NewGenerator(exportStore, exportFiles, queries, events, projectStore,
			objectStorage, auditLog),
		aggregator: aggregator,
	}

	importSvc := imports.NewService(importStore, payloads, projectSvc, connections, registry,
		queue, auditLog, usageRecorder)
	exportSvc := exports.NewService(exportStore, exportFiles, projectSvc, queue, objectStorage,
		auditLog, usageRecorder)
	migrationSvc := migrationflow.NewService(migrationflow.NewStore(pool), projectSvc, registry,
		connections, queries, auditLog)

	proxies, err := tracking.NewTrustedProxies(nil)
	if err != nil {
		t.Fatalf("trusted proxies: %v", err)
	}
	extractor := tracking.NewExtractor(proxies, cfg.Tracking.GeoHeaders)
	trackingSvc := tracking.NewService(projectStore, domainStore, events,
		tracking.NewResolver(redisClient, cfg.Tracking.SessionTimeout),
		ratelimit.New(redisClient, "test:collect", true), extractor, usageRecorder, queue, cfg.Tracking)

	server := httptest.NewServer(httpapi.NewServer(httpapi.Dependencies{
		Config:        cfg,
		Logger:        quiet,
		Auth:          authSvc,
		APIKeys:       auth.NewAPIKeyStore(pool),
		Organizations: orgSvc,
		Projects:      projectSvc,
		Providers:     providerSvc,
		Imports:       importSvc,
		Exports:       exportSvc,
		Migrations:    migrationSvc,
		Tracking:      trackingSvc,
		Analytics:     queries,
		Audit:         auditLog,
		Usage:         usageRecorder,
		Extractor:     extractor,
		Health:        &httpapi.HealthChecker{Version: "test", Checks: map[string]func(context.Context) error{}},
		AuthLimiter:   ratelimit.New(redisClient, "test:auth", true),
		WriteLimiter:  ratelimit.New(redisClient, "test:write", true),
	}))
	t.Cleanup(server.Close)

	return &env{t: t, ctx: ctx, server: server, queue: queue}
}

type response struct {
	Status int
	Data   json.RawMessage `json:"data"`
	Meta   json.RawMessage `json:"meta"`
	Error  *struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	} `json:"error"`
	Raw []byte
}

func (r response) decode(t *testing.T, dst any) {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("expected data, got error %s: %s", r.Error.Code, r.Error.Message)
	}
	if err := json.Unmarshal(r.Data, dst); err != nil {
		t.Fatalf("decode data: %v (body: %s)", err, r.Raw)
	}
}

func (r response) decodeMeta(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.Meta, dst); err != nil {
		t.Fatalf("decode meta: %v (body: %s)", err, r.Raw)
	}
}

func (e *env) do(method, path string, body any, headers ...map[string]string) response {
	e.t.Helper()

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("encode request: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(e.ctx, method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if e.token != "" {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	for _, set := range headers {
		for key, value := range set {
			req.Header.Set(key, value)
		}
	}
	return e.send(req)
}

func (e *env) send(req *http.Request) response {
	e.t.Helper()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}

	out := response{Status: resp.StatusCode, Raw: raw}
	if len(raw) > 0 && resp.Header.Get("Content-Type") != "" &&
		bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		if err := json.Unmarshal(raw, &out); err != nil {
			e.t.Fatalf("decode envelope: %v (body: %s)", err, raw)
		}
	}
	return out
}

func (e *env) uploadCSV(path, filename, content string) response {
	e.t.Helper()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		e.t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		e.t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		e.t.Fatalf("close writer: %v", err)
	}

	req, err := http.NewRequestWithContext(e.ctx, http.MethodPost, e.server.URL+path, &buf)
	if err != nil {
		e.t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.token)
	return e.send(req)
}

func (e *env) mustStatus(r response, want int) response {
	e.t.Helper()
	if r.Status != want {
		message := ""
		if r.Error != nil {
			message = r.Error.Code + ": " + r.Error.Message
		}
		e.t.Fatalf("status = %d, want %d (%s)", r.Status, want, message)
	}
	return r
}
