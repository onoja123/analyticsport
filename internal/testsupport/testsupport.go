package testsupport

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/database"
	"github.com/onoja123/analyticsport/migrations"
)

const (
	envDatabaseURL = "TEST_DATABASE_URL"
	envRedisURL    = "TEST_REDIS_URL"
	envRequire     = "ANALYTICSPORT_TEST_REQUIRE_DB"

	defaultDatabaseURL = "postgres://postgres@localhost:5432/analyticsport_test?sslmode=disable"

	defaultRedisURL = "redis://localhost:6379/15"
)

var (
	migrateOnce sync.Once
	migrateErr  error

	setupOnce  sync.Once
	setupErr   error
	testSchema string
)

func schemaFor() string {
	return fmt.Sprintf("ap_test_%d_%d", os.Getpid(), time.Now().UnixNano()%1e6)
}

func prepareSchema(ctx context.Context, url string) error {
	testSchema = schemaFor()

	bootstrap, err := pgx.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("connect to test database: %w", err)
	}
	defer bootstrap.Close(context.WithoutCancel(ctx))

	if _, err := bootstrap.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{testSchema}.Sanitize()); err != nil {
		return fmt.Errorf("create test schema: %w", err)
	}
	return nil
}

func dropSchema(url string) {
	if testSchema == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return
	}
	defer conn.Close(ctx)

	_, _ = conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{testSchema}.Sanitize()+" CASCADE")
}

func Cleanup() { dropSchema(databaseURL()) }

func skipOrFail(t *testing.T, err error) {
	t.Helper()
	if os.Getenv(envRequire) == "1" {
		t.Fatalf("%s is set but the datastore is unavailable: %v", envRequire, err)
	}
	t.Skipf("skipping: %v (set %s or %s to run this test)", err, envDatabaseURL, envRedisURL)
}

func databaseURL() string {
	if url := os.Getenv(envDatabaseURL); url != "" {
		return url
	}
	return defaultDatabaseURL
}

func Pool(t *testing.T) *database.Pool {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	setupOnce.Do(func() { setupErr = prepareSchema(ctx, databaseURL()) })
	if setupErr != nil {
		skipOrFail(t, setupErr)
		return nil
	}

	pool, err := connectToSchema(ctx, databaseURL(), testSchema)
	if err != nil {
		skipOrFail(t, err)
		return nil
	}

	migrateOnce.Do(func() {
		migrateErr = pool.Migrate(ctx, migrations.FS, nil)
	})
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("apply migrations: %v", migrateErr)
	}

	truncateAll(ctx, t, pool)
	t.Cleanup(pool.Close)
	return pool
}

func connectToSchema(ctx context.Context, url, schema string) (*database.Pool, error) {
	pool, err := database.Connect(ctx, config.Database{
		URL:             url,
		MaxConns:        8,
		MinConns:        1,
		MaxConnLifetime: time.Minute,
		ConnectTimeout:  5 * time.Second,
		SearchPath:      schema,
	})
	if err != nil {
		return nil, fmt.Errorf("connect to test database: %w", err)
	}
	return pool, nil
}

func truncateAll(ctx context.Context, t *testing.T, pool *database.Pool) {
	t.Helper()

	rows, err := pool.Query(ctx,
		`SELECT tablename FROM pg_tables
		 WHERE schemaname = $1 AND tablename <> 'schema_migrations'`, testSchema)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, `"`+name+`"`)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table names: %v", err)
	}
	if len(tables) == 0 {
		return
	}

	stmt := "TRUNCATE " + strings.Join(tables, ", ") + " RESTART IDENTITY CASCADE"
	if _, err := pool.Exec(ctx, stmt); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}
}

func Redis(t *testing.T) *redis.Client {
	t.Helper()

	url := os.Getenv(envRedisURL)
	if url == "" {
		url = defaultRedisURL
	}

	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("parse %s: %v", envRedisURL, err)
	}
	client := redis.NewClient(opts)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		skipOrFail(t, fmt.Errorf("connect to test redis: %w", err))
		return nil
	}

	t.Cleanup(func() { _ = client.Close() })
	return client
}

func Context(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}
