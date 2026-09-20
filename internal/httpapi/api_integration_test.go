package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

func (e *env) newAccount(t *testing.T, email string) (token, orgID string) {
	t.Helper()

	var session struct {
		Token        string
		Organization struct{ ID string }
	}
	e.mustStatus(e.do(http.MethodPost, "/v1/auth/register", map[string]any{
		"email":             email,
		"password":          "correct-horse-battery",
		"organization_name": "Org for " + email,
	}), http.StatusCreated).decode(t, &session)
	return session.Token, session.Organization.ID
}

func (e *env) newProject(t *testing.T, orgID, name string) (id, trackingID string) {
	t.Helper()

	var project struct {
		ID         string
		TrackingID string `json:"tracking_id"`
	}
	e.mustStatus(e.do(http.MethodPost, "/v1/projects", map[string]any{
		"organization_id": orgID,
		"name":            name,
	}), http.StatusCreated).decode(t, &project)
	return project.ID, project.TrackingID
}

func TestAuthentication(t *testing.T) {
	env := newEnv(t)

	t.Run("duplicate registration is rejected", func(t *testing.T) {
		env.token = ""
		body := map[string]any{"email": "dup@example.com", "password": "correct-horse-battery"}
		env.mustStatus(env.do(http.MethodPost, "/v1/auth/register", body), http.StatusCreated)

		got := env.do(http.MethodPost, "/v1/auth/register", body)
		if got.Status != http.StatusConflict || got.Error.Code != "email_already_registered" {
			t.Fatalf("status = %d, code = %v", got.Status, got.Error)
		}
	})

	t.Run("weak passwords are rejected", func(t *testing.T) {
		env.token = ""
		got := env.do(http.MethodPost, "/v1/auth/register", map[string]any{
			"email": "weak@example.com", "password": "short",
		})
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})

	t.Run("invalid emails are rejected", func(t *testing.T) {
		env.token = ""
		for _, email := range []string{"", "not-an-email", "a@", "@b.com", "a b@c.com"} {
			got := env.do(http.MethodPost, "/v1/auth/register", map[string]any{
				"email": email, "password": "correct-horse-battery",
			})
			if got.Status != http.StatusUnprocessableEntity {
				t.Errorf("email %q: status = %d, want 422", email, got.Status)
			}
		}
	})

	t.Run("login works and rejects bad credentials identically", func(t *testing.T) {
		env.token = ""
		env.mustStatus(env.do(http.MethodPost, "/v1/auth/register", map[string]any{
			"email": "login@example.com", "password": "correct-horse-battery",
		}), http.StatusCreated)

		env.mustStatus(env.do(http.MethodPost, "/v1/auth/login", map[string]any{
			"email": "login@example.com", "password": "correct-horse-battery",
		}), http.StatusOK)

		wrongPassword := env.do(http.MethodPost, "/v1/auth/login", map[string]any{
			"email": "login@example.com", "password": "wrong-password-entirely",
		})
		unknownAccount := env.do(http.MethodPost, "/v1/auth/login", map[string]any{
			"email": "nobody@example.com", "password": "correct-horse-battery",
		})

		if wrongPassword.Status != unknownAccount.Status {
			t.Fatalf("statuses differ: %d vs %d", wrongPassword.Status, unknownAccount.Status)
		}
		if wrongPassword.Error.Code != unknownAccount.Error.Code {
			t.Fatalf("codes differ: %s vs %s", wrongPassword.Error.Code, unknownAccount.Error.Code)
		}
		if wrongPassword.Error.Message != unknownAccount.Error.Message {
			t.Fatalf("messages differ: %q vs %q", wrongPassword.Error.Message, unknownAccount.Error.Message)
		}
	})

	t.Run("protected routes require a credential", func(t *testing.T) {
		env.token = ""
		for _, path := range []string{"/v1/auth/me", "/v1/projects", "/v1/organizations"} {
			got := env.do(http.MethodGet, path, nil)
			if got.Status != http.StatusUnauthorized {
				t.Errorf("%s: status = %d, want 401", path, got.Status)
			}
		}
	})

	t.Run("forged tokens are rejected", func(t *testing.T) {
		forged := []string{
			"not-a-jwt",

			"eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiIwMDAwMDAwMC0wMDAwLTAwMDAtMDAwMC0wMDAwMDAwMDAwMDEifQ.",
		}
		for _, token := range forged {
			env.token = token
			got := env.do(http.MethodGet, "/v1/auth/me", nil)
			if got.Status != http.StatusUnauthorized {
				t.Errorf("token %q was accepted with status %d", token, got.Status)
			}
		}
		env.token = ""
	})
}

func TestAPIKeyAuthentication(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "apikey@example.com")
	env.token = token

	var created struct {
		ID  string
		Key string
	}
	env.mustStatus(env.do(http.MethodPost, "/v1/organizations/"+orgID+"/api-keys",
		map[string]any{"name": "CI bot"}), http.StatusCreated).decode(t, &created)

	if created.Key == "" || !strings.Contains(created.Key, ".") {
		t.Fatalf("key = %q, want prefix.secret", created.Key)
	}

	var listed []struct{ Key string }
	env.mustStatus(env.do(http.MethodGet, "/v1/organizations/"+orgID+"/api-keys", nil),
		http.StatusOK).decode(t, &listed)
	for _, key := range listed {
		if key.Key != "" {
			t.Fatal("a listed API key exposed its secret")
		}
	}

	t.Run("the key authenticates", func(t *testing.T) {
		env.token = ""
		got := env.do(http.MethodGet, "/v1/auth/me", nil, map[string]string{
			"Authorization": "ApiKey " + created.Key,
		})
		if got.Status != http.StatusOK {
			t.Fatalf("status = %d, want 200", got.Status)
		}
	})

	t.Run("a tampered key is rejected", func(t *testing.T) {
		env.token = ""
		prefix, _, _ := strings.Cut(created.Key, ".")
		got := env.do(http.MethodGet, "/v1/auth/me", nil, map[string]string{
			"Authorization": "ApiKey " + prefix + ".wrong-secret",
		})
		if got.Status != http.StatusUnauthorized {
			t.Fatalf("a tampered key was accepted with status %d", got.Status)
		}
	})

	t.Run("a revoked key stops working", func(t *testing.T) {
		env.token = token
		env.mustStatus(env.do(http.MethodDelete, "/v1/organizations/"+orgID+"/api-keys/"+created.ID, nil),
			http.StatusNoContent)

		env.token = ""
		got := env.do(http.MethodGet, "/v1/auth/me", nil, map[string]string{
			"Authorization": "ApiKey " + created.Key,
		})
		if got.Status != http.StatusUnauthorized {
			t.Fatalf("a revoked key still works: status %d", got.Status)
		}
	})
}

func TestTenantIsolation(t *testing.T) {
	env := newEnv(t)

	ownerToken, ownerOrg := env.newAccount(t, "owner@example.com")
	env.token = ownerToken
	projectID, _ := env.newProject(t, ownerOrg, "Private Project")

	strangerToken, strangerOrg := env.newAccount(t, "stranger@example.com")
	env.token = strangerToken

	t.Run("another organization's project is invisible", func(t *testing.T) {
		paths := []string{
			"/v1/projects/" + projectID,
			"/v1/projects/" + projectID + "/analytics/overview",
			"/v1/projects/" + projectID + "/imports",
			"/v1/projects/" + projectID + "/exports",
			"/v1/projects/" + projectID + "/domains",
			"/v1/projects/" + projectID + "/migrations",
		}
		for _, path := range paths {
			got := env.do(http.MethodGet, path, nil)

			if got.Status != http.StatusNotFound {
				t.Errorf("%s: status = %d, want 404", path, got.Status)
			}
		}
	})

	t.Run("another organization's project cannot be modified", func(t *testing.T) {
		got := env.do(http.MethodPatch, "/v1/projects/"+projectID, map[string]any{"name": "Hijacked"})
		if got.Status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", got.Status)
		}

		got = env.do(http.MethodDelete, "/v1/projects/"+projectID, nil)
		if got.Status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", got.Status)
		}
	})

	t.Run("projects cannot be created in another organization", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects", map[string]any{
			"organization_id": ownerOrg, "name": "Intruder",
		})
		if got.Status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", got.Status)
		}
	})

	t.Run("the project list is scoped to the caller", func(t *testing.T) {
		var projects []struct{ ID string }
		env.mustStatus(env.do(http.MethodGet, "/v1/projects", nil), http.StatusOK).decode(t, &projects)
		for _, project := range projects {
			if project.ID == projectID {
				t.Fatal("another organization's project appeared in the list")
			}
		}
	})

	t.Run("the owner is unaffected", func(t *testing.T) {
		env.token = ownerToken
		env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+projectID, nil), http.StatusOK)
		_ = strangerOrg
	})
}

func TestRoleEnforcement(t *testing.T) {
	env := newEnv(t)

	ownerToken, orgID := env.newAccount(t, "boss@example.com")
	env.token = ownerToken
	projectID, _ := env.newProject(t, orgID, "Shared Project")

	viewerToken, _ := env.newAccount(t, "viewer@example.com")

	env.token = ownerToken
	env.mustStatus(env.do(http.MethodPost, "/v1/organizations/"+orgID+"/members", map[string]any{
		"email": "viewer@example.com", "role": "viewer",
	}), http.StatusCreated)

	env.token = viewerToken

	t.Run("a viewer can read analytics", func(t *testing.T) {
		env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+projectID+"/analytics/overview", nil),
			http.StatusOK)
	})

	t.Run("a viewer cannot change the project", func(t *testing.T) {
		got := env.do(http.MethodPatch, "/v1/projects/"+projectID, map[string]any{"name": "Renamed"})
		if got.Status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", got.Status)
		}
	})

	t.Run("a viewer cannot start an import", func(t *testing.T) {
		got := env.uploadCSV("/v1/projects/"+projectID+"/imports/csv", "x.csv",
			"date,page_views\n2026-01-01,1\n")
		if got.Status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", got.Status)
		}
	})

	t.Run("a viewer cannot manage members", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/organizations/"+orgID+"/members", map[string]any{
			"email": "another@example.com", "role": "admin",
		})
		if got.Status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", got.Status)
		}
	})

	t.Run("the last owner cannot be removed", func(t *testing.T) {
		env.token = ownerToken
		var members []struct {
			UserID string `json:"user_id"`
			Role   string
		}
		env.mustStatus(env.do(http.MethodGet, "/v1/organizations/"+orgID+"/members", nil),
			http.StatusOK).decode(t, &members)

		var ownerID string
		for _, member := range members {
			if member.Role == "owner" {
				ownerID = member.UserID
			}
		}
		got := env.do(http.MethodDelete, "/v1/organizations/"+orgID+"/members/"+ownerID, nil)
		if got.Status != http.StatusConflict {
			t.Fatalf("status = %d, want 409", got.Status)
		}
	})
}

func TestProviderCapabilitiesAreHonest(t *testing.T) {
	env := newEnv(t)

	var matrix struct {
		Providers []struct {
			Name             string
			Status           string
			Source           bool
			Destination      bool
			HistoricalImport bool     `json:"historical_import"`
			SupportedMetrics []string `json:"supported_metrics"`
			Limitations      []string
		}
	}
	env.mustStatus(env.do(http.MethodGet, "/v1/providers/capabilities", nil),
		http.StatusOK).decode(t, &matrix)

	byName := make(map[string]int, len(matrix.Providers))
	for i, provider := range matrix.Providers {
		byName[provider.Name] = i
	}

	for _, name := range []string{"vercel", "netlify", "cloudflare", "brimble", "pxxl", "manual"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("provider %q is missing from the matrix", name)
		}
	}

	vercel := matrix.Providers[byName["vercel"]]
	if !vercel.HistoricalImport || !vercel.Source {
		t.Fatal("vercel should support historical import")
	}
	for _, metric := range vercel.SupportedMetrics {
		if metric == "sessions" {
			t.Fatal("vercel must not claim session support: its Web Analytics API has no session metric")
		}
	}

	for _, name := range []string{"netlify", "brimble", "pxxl"} {
		provider := matrix.Providers[byName[name]]
		if provider.HistoricalImport {
			t.Errorf("%s claims historical import but publishes no analytics API", name)
		}
		if !provider.Destination {
			t.Errorf("%s should be usable as a destination", name)
		}
		if len(provider.Limitations) == 0 {
			t.Errorf("%s documents no limitations", name)
		}
	}

	if matrix.Providers[byName["cloudflare"]].Status != "planned" {
		t.Error("cloudflare should be reported as planned")
	}
}

func TestCollectEndpointDefences(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "collect@example.com")
	env.token = token
	projectID, trackingID := env.newProject(t, orgID, "Tracked")

	t.Run("an unknown tracking id is rejected", func(t *testing.T) {
		got := env.collect(map[string]any{
			"project_id": "prj_does_not_exist", "type": "page_view", "url": "https://x.test/",
		})
		if got.Status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", got.Status)
		}
	})

	t.Run("a malformed tracking id is rejected", func(t *testing.T) {
		got := env.collect(map[string]any{
			"project_id": "not-a-tracking-id", "type": "page_view", "url": "https://x.test/",
		})
		if got.Status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", got.Status)
		}
	})

	t.Run("bots are filtered", func(t *testing.T) {
		env.token = ""
		got := env.do(http.MethodPost, "/v1/collect", map[string]any{
			"project_id": trackingID, "type": "page_view", "url": "https://myapp.com/",
		}, map[string]string{"User-Agent": "Mozilla/5.0 (compatible; Googlebot/2.1)"})

		var result struct {
			Accepted int
			Rejected []struct{ Code string }
		}
		env.mustStatus(got, http.StatusAccepted).decode(t, &result)
		if result.Accepted != 0 || len(result.Rejected) != 1 || result.Rejected[0].Code != "bot_filtered" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("replayed events are deduplicated", func(t *testing.T) {
		event := map[string]any{
			"project_id": trackingID, "type": "page_view",
			"url": "https://myapp.com/dedupe", "event_id": "stable-id",
		}
		env.mustStatus(env.collect(event), http.StatusAccepted)

		var second struct {
			Accepted   int
			Duplicates int
		}
		env.mustStatus(env.collect(event), http.StatusAccepted).decode(t, &second)
		if second.Accepted != 0 || second.Duplicates != 1 {
			t.Fatalf("replay result = %+v, want it counted as a duplicate", second)
		}
	})

	t.Run("a batch reports per-event failures", func(t *testing.T) {
		env.token = ""
		got := env.do(http.MethodPost, "/v1/collect", map[string]any{
			"project_id": trackingID,
			"events": []map[string]any{
				{"type": "page_view", "url": "https://myapp.com/ok", "event_id": "batch-ok"},
				{"type": "page_view"},
				{"type": "custom", "url": "https://myapp.com/x"},
			},
		}, map[string]string{"User-Agent": browserUA})

		var result struct {
			Accepted int
			Rejected []struct {
				Index  int
				Code   string
				Reason string
			}
		}
		env.mustStatus(got, http.StatusAccepted).decode(t, &result)
		if result.Accepted != 1 || len(result.Rejected) != 2 {
			t.Fatalf("result = %+v, want the good event kept and two rejections", result)
		}
	})

	t.Run("oversized payloads are refused", func(t *testing.T) {
		env.token = ""
		got := env.do(http.MethodPost, "/v1/collect", map[string]any{
			"project_id": trackingID, "type": "page_view",
			"url": "https://myapp.com/", "metadata": map[string]any{"blob": strings.Repeat("x", 100_000)},
		}, map[string]string{"User-Agent": browserUA})

		if got.Status != http.StatusRequestEntityTooLarge && got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want the payload refused", got.Status)
		}
	})

	t.Run("domain enforcement blocks unknown hosts", func(t *testing.T) {
		env.token = token
		env.mustStatus(env.do(http.MethodPost, "/v1/projects/"+projectID+"/domains",
			map[string]any{"domain": "myapp.com"}), http.StatusCreated)
		env.mustStatus(env.do(http.MethodPatch, "/v1/projects/"+projectID,
			map[string]any{"enforce_domains": true}), http.StatusOK)

		var result struct {
			Accepted int
			Rejected []struct{ Code string }
		}
		env.mustStatus(env.collect(map[string]any{
			"project_id": trackingID, "type": "page_view", "url": "https://evil.test/",
		}), http.StatusAccepted).decode(t, &result)

		if result.Accepted != 0 || len(result.Rejected) != 1 || result.Rejected[0].Code != "domain_not_allowed" {
			t.Fatalf("result = %+v", result)
		}

		allowed := env.mustStatus(env.collect(map[string]any{
			"project_id": trackingID, "type": "page_view",
			"url": "https://www.myapp.com/allowed", "event_id": "allowed-1",
		}), http.StatusAccepted)
		if len(allowed.Raw) != 0 {
			t.Fatalf("a registered domain was not accepted cleanly: %s", allowed.Raw)
		}
	})
}

func TestCSVImportValidationThroughAPI(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "csv@example.com")
	env.token = token
	projectID, _ := env.newProject(t, orgID, "CSV Project")

	tests := []struct {
		name    string
		content string
	}{
		{"empty file", ""},
		{"no date column", "path,page_views\n/,100\n"},
		{"no metric column", "date,path\n2026-01-01,/\n"},
		{"unknown column", "date,page_views,bounce\n2026-01-01,100,0.5\n"},
		{"two dimensions", "date,path,country,page_views\n2026-01-01,/,NG,100\n"},
		{"all rows invalid", "date,page_views\nnope,1\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := env.uploadCSV("/v1/projects/"+projectID+"/imports/csv", "bad.csv", tc.content)
			if got.Status != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422", got.Status)
			}
			if got.Error == nil || got.Error.Code != "invalid_csv" {
				t.Fatalf("error = %+v, want invalid_csv", got.Error)
			}
		})
	}

	t.Run("a missing file is reported clearly", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/imports/csv", nil)
		if got.Status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", got.Status)
		}
	})

	t.Run("a second import is refused while one is running", func(t *testing.T) {
		content := "date,page_views\n2026-01-01,100\n"
		env.mustStatus(env.uploadCSV("/v1/projects/"+projectID+"/imports/csv", "a.csv", content),
			http.StatusAccepted)

		got := env.uploadCSV("/v1/projects/"+projectID+"/imports/csv", "b.csv", content)
		if got.Status != http.StatusConflict || got.Error.Code != "import_already_in_progress" {
			t.Fatalf("status = %d, error = %+v", got.Status, got.Error)
		}
	})
}

func TestImportCancellation(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "cancel@example.com")
	env.token = token
	projectID, _ := env.newProject(t, orgID, "Cancel Project")

	var imported struct{ ID, Status string }
	env.mustStatus(env.uploadCSV("/v1/projects/"+projectID+"/imports/csv", "history.csv", historyCSV),
		http.StatusAccepted).decode(t, &imported)

	env.mustStatus(env.do(http.MethodPost,
		"/v1/projects/"+projectID+"/imports/"+imported.ID+"/cancel", nil), http.StatusOK).decode(t, &imported)
	if imported.Status != "cancelled" {
		t.Fatalf("status = %q, want cancelled", imported.Status)
	}

	got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/imports/"+imported.ID+"/cancel", nil)
	if got.Status != http.StatusConflict {
		t.Fatalf("status = %d, want 409", got.Status)
	}

	env.queue.drain(t, env.ctx)
	overview := env.analyticsOverview(t, projectID, "2026-08-01", "2026-08-31")
	if overview.Metrics.PageViews.Value != 0 {
		t.Fatalf("a cancelled import wrote %d page views", overview.Metrics.PageViews.Value)
	}
}

func TestUnsupportedProviderOperationsAreRefused(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "provider@example.com")
	env.token = token
	projectID, _ := env.newProject(t, orgID, "Provider Project")

	t.Run("importing from a provider without an analytics API is refused", func(t *testing.T) {
		for _, provider := range []string{"netlify", "brimble", "pxxl", "cloudflare"} {
			got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/imports", map[string]any{
				"provider": provider, "source_project_id": "x",
				"date_from": "2026-01-01", "date_to": "2026-01-31",
			})
			if got.Status != http.StatusUnprocessableEntity {
				t.Errorf("%s: status = %d, want 422", provider, got.Status)
				continue
			}
			if got.Error.Code != "provider_capability_unsupported" {
				t.Errorf("%s: code = %q", provider, got.Error.Code)
			}
			if got.Error.Details["limitations"] == nil {
				t.Errorf("%s: the refusal does not explain why", provider)
			}
		}
	})

	t.Run("connecting a provider that needs no credentials is refused", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/providers/brimble/connect",
			map[string]any{"token": "anything"})
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})

	t.Run("an unknown provider is a 404", func(t *testing.T) {
		got := env.do(http.MethodGet, "/v1/providers/notaprovider", nil)
		if got.Status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", got.Status)
		}
	})

	t.Run("importing from an unconnected provider is refused", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/imports", map[string]any{
			"provider": "vercel", "source_project_id": "prj_x",
			"date_from": "2026-01-01", "date_to": "2026-01-31",
		})
		if got.Status != http.StatusNotFound || got.Error.Code != "provider_not_connected" {
			t.Fatalf("status = %d, error = %+v", got.Status, got.Error)
		}
	})
}

func TestMigrationGuards(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "migration@example.com")
	env.token = token
	projectID, trackingID := env.newProject(t, orgID, "Migration Project")

	t.Run("a source that cannot be read from is refused", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/migrations", map[string]any{
			"source_provider": "brimble", "destination_provider": "netlify",
		})
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})

	var migration struct{ ID, Status string }
	env.mustStatus(env.do(http.MethodPost, "/v1/projects/"+projectID+"/migrations", map[string]any{
		"source_provider": "vercel", "destination_provider": "brimble",
	}), http.StatusCreated).decode(t, &migration)

	t.Run("only one migration runs at a time", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/migrations", map[string]any{
			"source_provider": "manual", "destination_provider": "netlify",
		})
		if got.Status != http.StatusConflict || got.Error.Code != "migration_already_active" {
			t.Fatalf("status = %d, error = %+v", got.Status, got.Error)
		}
	})

	t.Run("completing without tracking is refused", func(t *testing.T) {

		env.mustStatus(env.do(http.MethodPatch, "/v1/projects/"+projectID+"/migrations/"+migration.ID,
			map[string]any{"status": "tracking"}), http.StatusOK)

		got := env.do(http.MethodPatch, "/v1/projects/"+projectID+"/migrations/"+migration.ID,
			map[string]any{"status": "completed", "migration_at": "2026-08-21T00:00:00Z"})
		if got.Status != http.StatusConflict || got.Error.Code != "tracking_not_verified" {
			t.Fatalf("status = %d, error = %+v", got.Status, got.Error)
		}
	})

	t.Run("completing without a confirmed boundary is refused", func(t *testing.T) {
		env.mustStatus(env.collect(map[string]any{
			"project_id": trackingID, "type": "page_view", "url": "https://myapp.com/",
		}), http.StatusAccepted)

		got := env.do(http.MethodPatch, "/v1/projects/"+projectID+"/migrations/"+migration.ID,
			map[string]any{"status": "completed"})
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})

	t.Run("an illegal transition is refused", func(t *testing.T) {
		got := env.do(http.MethodPatch, "/v1/projects/"+projectID+"/migrations/"+migration.ID,
			map[string]any{"status": "not-a-status"})
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})
}

func TestRequestValidation(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "validation@example.com")
	env.token = token
	projectID, _ := env.newProject(t, orgID, "Validation Project")

	t.Run("unknown fields are rejected", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects", map[string]any{
			"organization_id": orgID, "name": "X", "typo_field": true,
		})
		if got.Status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", got.Status)
		}
	})

	t.Run("malformed identifiers are rejected", func(t *testing.T) {
		got := env.do(http.MethodGet, "/v1/projects/not-a-uuid", nil)
		if got.Status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", got.Status)
		}
	})

	t.Run("invalid timezones are rejected", func(t *testing.T) {
		got := env.do(http.MethodPatch, "/v1/projects/"+projectID, map[string]any{"timezone": "Mars/Olympus"})
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})

	t.Run("invalid domains are rejected", func(t *testing.T) {
		for _, domain := range []string{"", "localhost", "not a domain", "http://"} {
			got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/domains",
				map[string]any{"domain": domain})
			if got.Status != http.StatusUnprocessableEntity {
				t.Errorf("domain %q: status = %d, want 422", domain, got.Status)
			}
		}
	})

	t.Run("invalid analytics ranges are rejected", func(t *testing.T) {
		queries := []string{
			"?from=2026-12-01&to=2026-01-01",
			"?from=01-01-2026",
			"?from=2000-01-01&to=2026-01-01",
		}
		for _, query := range queries {
			got := env.do(http.MethodGet, "/v1/projects/"+projectID+"/analytics/overview"+query, nil)
			if got.Status != http.StatusUnprocessableEntity {
				t.Errorf("%s: status = %d, want 422", query, got.Status)
			}
		}
	})

	t.Run("an invalid granularity is rejected", func(t *testing.T) {
		got := env.do(http.MethodGet, "/v1/projects/"+projectID+"/analytics/timeseries?granularity=hour", nil)
		if got.Status != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", got.Status)
		}
	})

	t.Run("an unsupported export metric is rejected", func(t *testing.T) {
		got := env.do(http.MethodPost, "/v1/projects/"+projectID+"/exports", map[string]any{
			"metrics": []string{"bounce_rate"},
		})
		if got.Status != http.StatusUnprocessableEntity || got.Error.Code != "unsupported_metric" {
			t.Fatalf("status = %d, error = %+v", got.Status, got.Error)
		}
	})

	t.Run("a bad cursor is rejected", func(t *testing.T) {
		got := env.do(http.MethodGet, "/v1/projects/"+projectID+"/imports?cursor=nonsense", nil)
		if got.Status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", got.Status)
		}
	})
}

func TestOperationalEndpoints(t *testing.T) {
	env := newEnv(t)

	t.Run("health", func(t *testing.T) {
		env.mustStatus(env.do(http.MethodGet, "/health", nil), http.StatusOK)
	})

	t.Run("openapi document", func(t *testing.T) {
		got := env.mustStatus(env.do(http.MethodGet, "/openapi.json", nil), http.StatusOK)
		if !strings.Contains(string(got.Raw), `"openapi"`) {
			t.Fatal("the OpenAPI document was not served")
		}
	})

	t.Run("reference page", func(t *testing.T) {
		got := env.mustStatus(env.do(http.MethodGet, "/docs", nil), http.StatusOK)
		if !strings.Contains(string(got.Raw), "AnalyticsPort API") {
			t.Fatal("the reference page was not served")
		}
	})

	t.Run("tracker script", func(t *testing.T) {
		got := env.mustStatus(env.do(http.MethodGet, "/analyticsport.js", nil), http.StatusOK)
		body := string(got.Raw)
		if !strings.Contains(body, "data-project") || !strings.Contains(body, "sendBeacon") {
			t.Fatal("the tracker script does not look right")
		}

		if len(got.Raw) > 16*1024 {
			t.Fatalf("tracker is %d bytes, larger than expected", len(got.Raw))
		}
	})

	t.Run("unknown routes return the error envelope", func(t *testing.T) {
		got := env.do(http.MethodGet, "/v1/nope", nil)
		if got.Status != http.StatusNotFound || got.Error == nil {
			t.Fatalf("status = %d, error = %+v", got.Status, got.Error)
		}
	})

	t.Run("security headers are set", func(t *testing.T) {
		req, err := http.NewRequestWithContext(env.ctx, http.MethodGet, env.server.URL+"/health", nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		defer resp.Body.Close()

		for header, want := range map[string]string{
			"X-Content-Type-Options": "nosniff",
			"X-Frame-Options":        "DENY",
			"Referrer-Policy":        "no-referrer",
		} {
			if got := resp.Header.Get(header); got != want {
				t.Errorf("%s = %q, want %q", header, got, want)
			}
		}
		if resp.Header.Get("X-Request-ID") == "" {
			t.Error("no request id was returned")
		}
	})
}

func TestImportReconcileEndpoint(t *testing.T) {
	env := newEnv(t)
	token, orgID := env.newAccount(t, "reconcile@example.com")
	env.token = token
	projectID, _ := env.newProject(t, orgID, "Reconcile Project")

	var imported struct{ ID, Status string }
	env.mustStatus(env.uploadCSV("/v1/projects/"+projectID+"/imports/csv", "history.csv", historyCSV),
		http.StatusAccepted).decode(t, &imported)

	t.Run("an unfinished import cannot be reconciled", func(t *testing.T) {
		got := env.do(http.MethodPost,
			"/v1/projects/"+projectID+"/imports/"+imported.ID+"/reconcile", nil)
		if got.Status != http.StatusConflict {
			t.Fatalf("status = %d, want 409", got.Status)
		}
	})

	env.queue.drain(t, env.ctx)

	t.Run("a finished import reconciles again", func(t *testing.T) {
		env.mustStatus(env.do(http.MethodPost,
			"/v1/projects/"+projectID+"/imports/"+imported.ID+"/reconcile", nil), http.StatusAccepted)
		env.queue.drain(t, env.ctx)

		var reconciled struct {
			Status         string
			Reconciliation struct {
				Matched bool
				Summary string
			}
		}
		env.mustStatus(env.do(http.MethodGet, "/v1/projects/"+projectID+"/imports/"+imported.ID, nil),
			http.StatusOK).decode(t, &reconciled)

		if !reconciled.Reconciliation.Matched {
			t.Fatalf("reconciliation = %+v", reconciled.Reconciliation)
		}
	})
}
