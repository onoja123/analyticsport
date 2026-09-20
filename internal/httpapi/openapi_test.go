package httpapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/onoja123/analyticsport/docs"
)

type openAPIDocument struct {
	OpenAPI string `json:"openapi"`
	Info    struct {
		Title       string `json:"title"`
		Version     string `json:"version"`
		Description string `json:"description"`
	} `json:"info"`
	Tags       []struct{ Name string } `json:"tags"`
	Components struct {
		SecuritySchemes map[string]any `json:"securitySchemes"`
		Schemas         map[string]any `json:"schemas"`
		Responses       map[string]any `json:"responses"`
	} `json:"components"`
	Paths map[string]map[string]operation `json:"paths"`
}

type operation struct {
	Tags        []string       `json:"tags"`
	Summary     string         `json:"summary"`
	Description string         `json:"description"`
	Responses   map[string]any `json:"responses"`
	Security    *[]any         `json:"security"`
}

func loadDocument(t *testing.T) openAPIDocument {
	t.Helper()
	var doc openAPIDocument
	if err := json.Unmarshal(docs.OpenAPI, &doc); err != nil {
		t.Fatalf("docs/openapi.json is not valid JSON: %v", err)
	}
	return doc
}

type route struct {
	method string
	path   string
}

func registeredRoutes(t *testing.T) []route {
	t.Helper()

	server := &Server{deps: testDependencies()}
	router := server.routes()

	var routes []route
	err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {

		routes = append(routes, route{method: strings.ToUpper(method), path: strings.TrimSuffix(path, "/")})
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	return routes
}

func TestOpenAPICoversEveryRoute(t *testing.T) {
	doc := loadDocument(t)

	documented := make(map[route]struct{})
	for path, operations := range doc.Paths {
		for method := range operations {
			documented[route{method: strings.ToUpper(method), path: strings.TrimSuffix(path, "/")}] = struct{}{}
		}
	}

	var missing []string
	for _, r := range registeredRoutes(t) {

		if r.path == "/metrics" {
			continue
		}
		if _, ok := documented[r]; !ok {
			missing = append(missing, r.method+" "+r.path)
		}
	}

	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("routes are missing from docs/openapi.json:\n  %s\n\nRegenerate with: python3 scripts/gen_openapi.py",
			strings.Join(missing, "\n  "))
	}
}

func TestOpenAPIDocumentsNoPhantomRoutes(t *testing.T) {
	doc := loadDocument(t)

	registered := make(map[route]struct{})
	for _, r := range registeredRoutes(t) {
		registered[r] = struct{}{}
	}

	var phantom []string
	for path, operations := range doc.Paths {
		for method := range operations {
			r := route{method: strings.ToUpper(method), path: strings.TrimSuffix(path, "/")}
			if r.path == "/metrics" {
				continue
			}
			if _, ok := registered[r]; !ok {
				phantom = append(phantom, r.method+" "+r.path)
			}
		}
	}

	if len(phantom) > 0 {
		sort.Strings(phantom)
		t.Fatalf("docs/openapi.json documents routes that do not exist:\n  %s", strings.Join(phantom, "\n  "))
	}
}

func TestOpenAPIOperationsAreComplete(t *testing.T) {
	doc := loadDocument(t)

	for path, operations := range doc.Paths {
		for method, op := range operations {
			name := strings.ToUpper(method) + " " + path

			if op.Summary == "" {
				t.Errorf("%s has no summary", name)
			}
			if len(op.Description) < 20 {
				t.Errorf("%s has no meaningful description", name)
			}
			if len(op.Tags) == 0 {
				t.Errorf("%s has no tag", name)
			}
			if op.Security == nil {
				t.Errorf("%s does not state its authentication requirements", name)
			}

			var hasSuccess, hasFailure bool
			for code := range op.Responses {
				switch code[0] {
				case '2', '3':
					hasSuccess = true
				case '4', '5':
					hasFailure = true
				}
			}
			if !hasSuccess {
				t.Errorf("%s documents no success response", name)
			}
			if !hasFailure {
				t.Errorf("%s documents no error response", name)
			}
		}
	}
}

func TestOpenAPIStructure(t *testing.T) {
	doc := loadDocument(t)

	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Fatalf("openapi version = %q, want 3.x", doc.OpenAPI)
	}
	if doc.Info.Title == "" || doc.Info.Version == "" {
		t.Fatal("the document has no title or version")
	}
	for _, scheme := range []string{"sessionCookie", "bearerToken", "apiKey"} {
		if _, ok := doc.Components.SecuritySchemes[scheme]; !ok {
			t.Errorf("security scheme %q is not declared", scheme)
		}
	}
	if len(doc.Components.Schemas) == 0 || len(doc.Components.Responses) == 0 {
		t.Fatal("the document has no reusable components")
	}
}

func TestOpenAPITagsAreDeclared(t *testing.T) {
	doc := loadDocument(t)

	declared := make(map[string]struct{}, len(doc.Tags))
	for _, tag := range doc.Tags {
		declared[tag.Name] = struct{}{}
	}

	for path, operations := range doc.Paths {
		for method, op := range operations {
			for _, tag := range op.Tags {
				if _, ok := declared[tag]; !ok {
					t.Errorf("%s %s uses the undeclared tag %q", strings.ToUpper(method), path, tag)
				}
			}
		}
	}
}
