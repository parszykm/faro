# Faro developer entry points. Defaults target the local docker compose
# Postgres on 127.0.0.1:54329; override any variable via the environment.

DATABASE_URL           ?= postgres://app_user@127.0.0.1:54329/faro?sslmode=disable
MIGRATION_DATABASE_URL ?= postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable
TEST_DATABASE_URL      ?= postgres://postgres@127.0.0.1:54329/postgres?sslmode=disable
HTTP_ADDR              ?= :8080
TEST_FLAGS             ?=
VERSION                ?= dev
IMAGE_TAG              ?= faro:local
FARO_TARGET            ?= http://127.0.0.1:8080
SIM_ADDR               ?= 127.0.0.1:5179

export DATABASE_URL MIGRATION_DATABASE_URL TEST_DATABASE_URL HTTP_ADDR

.PHONY: db-up db-down db-psql migrate test test-short test-managed verify-managed lint vuln build build-go image web-install web-typecheck web-test web-build web-dev sim

db-up: ## Start local Postgres and wait until healthy
	docker compose up -d --wait

db-down: ## Stop local Postgres (data volume is kept)
	docker compose down

db-psql: ## Open psql as superuser on the dev database
	docker compose exec postgres psql -U postgres -d faro

migrate: ## Apply embedded migrations to the dev database as app_migrator
	go run ./cmd/server migrate

test: ## Full suite (unit + integration); needs `make db-up`
	go test -race $(TEST_FLAGS) ./...

test-short: ## Unit tests only; no database needed
	go test -short $(TEST_FLAGS) ./...

test-managed: ## Test managed-Postgres bootstrap, migrations, and isolation with a non-superuser admin
	./scripts/db/test-managed.sh

verify-managed: ## Run the managed verification suite against MANAGED_*_URL env vars
	go test -race -count=1 -tags managed -run '^TestManaged' $(TEST_FLAGS) ./internal/db

lint: ## gofmt must be clean (Go packages only), then go vet
	@out="$$(gofmt -l $$(go list -f '{{.Dir}}' ./...))"; if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags managed ./...

vuln: ## Scan reachable dependencies for known vulnerabilities
	GOTOOLCHAIN=go$$(go list -m -f '{{.GoVersion}}') go run golang.org/x/vuln/cmd/govulncheck@latest ./...

web-install: ## Install frontend dependencies
	npm --prefix web ci

web-typecheck: ## Type-check the frontend TypeScript code
	npm --prefix web run typecheck

web-test: ## Run frontend Vitest unit & component tests
	npm --prefix web run test

web-build: ## Build the frontend SPA into internal/webui/dist
	npm --prefix web run build

web-dev: ## Run Vite dev server (proxies /api and /healthz to :8080)
	npm --prefix web run dev

build-go: ## Build only the Go binary without rebuilding web assets
	go build -ldflags "-X main.version=$(VERSION)" -o bin/faro ./cmd/server

build: web-build build-go ## Build the frontend SPA and embed it into bin/faro

sim: ## Run the local lamp simulator against FARO_TARGET
	go run ./cmd/lampsim --addr $(SIM_ADDR) --target $(FARO_TARGET)

image: ## Build the runtime container image with VERSION stamped in
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE_TAG) .
