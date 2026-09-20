# AnalyticsPort development tasks. `make help` lists them.

SHELL := /bin/bash
GO ?= go

TEST_DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/analyticsport_test?sslmode=disable
TEST_REDIS_URL ?= redis://localhost:6379/15

export TEST_DATABASE_URL
export TEST_REDIS_URL

.DEFAULT_GOAL := help

.PHONY: help
help: ## List the available targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build both binaries into ./bin
	$(GO) build -trimpath -o bin/api ./cmd/api
	$(GO) build -trimpath -o bin/worker ./cmd/worker

.PHONY: run-api
run-api: ## Run the API against the datastores in .env
	$(GO) run ./cmd/api

.PHONY: run-worker
run-worker: ## Run the background worker
	$(GO) run ./cmd/worker

.PHONY: test
test: ## Run the unit tests (integration tests skip without a database)
	$(GO) test ./...

.PHONY: test-integration
test-integration: ## Run every test, requiring PostgreSQL and Redis
	ANALYTICSPORT_TEST_REQUIRE_DB=1 $(GO) test -count=1 ./...

.PHONY: test-race
test-race: ## Run every test under the race detector
	ANALYTICSPORT_TEST_REQUIRE_DB=1 $(GO) test -count=1 -race ./...

.PHONY: cover
cover: ## Produce a coverage profile at coverage.out
	ANALYTICSPORT_TEST_REQUIRE_DB=1 $(GO) test -count=1 -coverprofile=coverage.out -covermode=atomic ./...
	$(GO) tool cover -func=coverage.out | tail -1

.PHONY: check
check: fmt vet test ## Format, vet and test: run this before opening a pull request

.PHONY: fmt
fmt: ## Check that every file is gofmt clean
	@unformatted=$$(gofmt -l . | grep -v '^vendor/' || true); \
	if [ -n "$$unformatted" ]; then echo "not gofmt clean:"; echo "$$unformatted"; exit 1; fi

.PHONY: vet
vet: ## Run go vet
	$(GO) vet ./...

.PHONY: tidy
tidy: ## Tidy and verify the module graph
	$(GO) mod tidy
	$(GO) mod verify

.PHONY: openapi
openapi: ## Regenerate docs/openapi.json
	python3 scripts/gen_openapi.py

.PHONY: secrets
secrets: ## Print a JWT_SECRET and ENCRYPTION_KEY for a local .env
	@echo "JWT_SECRET=$$(head -c 48 /dev/urandom | base64 | tr -d '\n')"
	@echo "ENCRYPTION_KEY=$$(head -c 32 /dev/urandom | base64 | tr -d '\n')"

.PHONY: env
env: ## Create .env from .env.example with freshly generated secrets
	@if [ -f .env ]; then echo ".env already exists; refusing to overwrite it"; exit 1; fi
	@sed -e "s|^JWT_SECRET=.*|JWT_SECRET=$$(head -c 48 /dev/urandom | base64 | tr -d '\n')|" \
	     -e "s|^ENCRYPTION_KEY=.*|ENCRYPTION_KEY=$$(head -c 32 /dev/urandom | base64 | tr -d '\n')|" \
	     .env.example > .env
	@echo "wrote .env"

.PHONY: up
up: ## Start the full stack with Docker Compose
	docker compose up --build -d
	@echo "api:  http://localhost:8080"
	@echo "docs: http://localhost:8080/docs"

.PHONY: down
down: ## Stop the stack, keeping the volumes
	docker compose down

.PHONY: clean
clean: ## Stop the stack and delete its data
	docker compose down -v
	rm -rf bin coverage.out

.PHONY: logs
logs: ## Follow the API and worker logs
	docker compose logs -f api worker

.PHONY: db-test-create
db-test-create: ## Create the local test database
	createdb analyticsport_test 2>/dev/null || echo "analyticsport_test already exists"

.PHONY: demo
demo: ## Run the end-to-end migration walkthrough against a running API
	./scripts/demo.sh
