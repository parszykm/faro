# Faro developer entry points. Defaults target the local docker compose
# Postgres on 127.0.0.1:54329; override any variable via the environment.

DATABASE_URL           ?= postgres://app_user@127.0.0.1:54329/faro?sslmode=disable
MIGRATION_DATABASE_URL ?= postgres://app_migrator@127.0.0.1:54329/faro?sslmode=disable
TEST_DATABASE_URL      ?= postgres://postgres@127.0.0.1:54329/postgres?sslmode=disable
HTTP_ADDR              ?= :8080
TEST_FLAGS             ?=
VERSION                ?= dev
IMAGE_TAG              ?= faro:local

export DATABASE_URL MIGRATION_DATABASE_URL TEST_DATABASE_URL HTTP_ADDR

.PHONY: db-up db-down db-psql migrate test test-short test-managed verify-managed lint vuln build image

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

lint: ## gofmt must be clean, then go vet
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi
	go vet ./...
	go vet -tags managed ./...

vuln: ## Scan reachable dependencies for known vulnerabilities
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

build: ## Build the server binary into bin/faro
	go build -ldflags "-X main.version=$(VERSION)" -o bin/faro ./cmd/server

image: ## Build the runtime container image with VERSION stamped in
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE_TAG) .
