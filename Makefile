# Engine-agnostic container targets. Podman is the default; override for Docker:
#   make up CONTAINER_ENGINE=docker
#   make up COMPOSE="podman-compose"
CONTAINER_ENGINE ?= podman
COMPOSE          ?= $(CONTAINER_ENGINE) compose

GO           ?= go
BIN          ?= bin/server
PKG          := ./...
DATABASE_URL ?= postgres://payments:payments@localhost:5432/payments?sslmode=disable
IMAGE        ?= payments:dev

.PHONY: help build run test test-race test-integration cover vet fmt gofmt-check lint tidy migrate \
        seed loadtest rotate-totp hooks db db-stop image image-run up down logs ps restart clean

SEED_ARGS     ?=
LOADTEST_ARGS ?=

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

# --- Go ---------------------------------------------------------------------
build: ## Build the server binary
	$(GO) build -trimpath -o $(BIN) ./cmd/server

run: ## Run the server locally (needs a reachable DATABASE_URL)
	$(GO) run ./cmd/server

test: ## Run all tests
	$(GO) test -count=1 $(PKG)

test-race: ## Run tests with the race detector (needs CGO + a C compiler)
	CGO_ENABLED=1 $(GO) test -race -count=1 $(PKG)

test-integration: ## Run integration tests (needs Docker or Podman; see docs/OPERATIONS.md)
	$(GO) test -tags=integration -count=1 $(PKG)

cover: ## Run tests and produce an HTML coverage report
	$(GO) test -coverprofile=coverage.out $(PKG)
	$(GO) tool cover -html=coverage.out -o coverage.html

vet: ## Run go vet
	$(GO) vet $(PKG)

fmt: ## Format the code
	$(GO) fmt $(PKG)

gofmt-check: ## Fail if any file is not gofmt-clean (used by CI)
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "unformatted files:"; echo "$$out"; exit 1; fi

lint: vet gofmt-check ## Vet + formatting check

tidy: ## Tidy go.mod / go.sum
	$(GO) mod tidy

migrate: ## Apply embedded migrations and exit
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/migrate

seed: ## Create demo users (funded, KYC verified) for local dev (SEED_ARGS="-handles ada,bob -fund 100000")
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/seed $(SEED_ARGS)

loadtest: ## Run a load test against a running server (LOADTEST_ARGS="-tps 500 -duration 10s")
	$(GO) run ./cmd/loadtest $(LOADTEST_ARGS)

rotate-totp: ## Re-encrypt stored TOTP secrets with the current TOTP_ENCRYPTION_KEY
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/rotate-totp

hooks: ## Point git at the repo hooks (.githooks/pre-commit runs lint + tests)
	git config core.hooksPath .githooks

# --- Containers -------------------------------------------------------------
db: ## Run a standalone Postgres container (compose-free quickstart)
	$(CONTAINER_ENGINE) run -d --name payments-postgres \
		-e POSTGRES_USER=payments -e POSTGRES_PASSWORD=payments -e POSTGRES_DB=payments \
		-p 5432:5432 postgres:16-alpine

db-stop: ## Remove the standalone Postgres container
	-$(CONTAINER_ENGINE) rm -f payments-postgres

image: ## Build the container image
	$(CONTAINER_ENGINE) build -t $(IMAGE) -f Dockerfile .

image-run: ## Run the app image against a reachable DATABASE_URL
	$(CONTAINER_ENGINE) run --rm -p 8080:8080 \
		--network host \
		-e DATABASE_URL="$(DATABASE_URL)" \
		-e PAYSTACK_SECRET_KEY="$${PAYSTACK_SECRET_KEY}" \
		-e MIGRATE_ON_START=true \
		$(IMAGE)

up: ## Start Postgres + app via the compose provider
	$(COMPOSE) -f docker-compose.yml up --build -d

down: ## Stop compose services
	$(COMPOSE) -f docker-compose.yml down

logs: ## Tail app logs
	$(COMPOSE) -f docker-compose.yml logs -f app

ps: ## List compose services
	$(COMPOSE) -f docker-compose.yml ps

restart: down up ## Restart compose services

clean: ## Remove build output
	rm -rf bin coverage.out coverage.html
