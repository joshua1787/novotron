SHELL := /bin/sh

BIN_DIR := bin
BIN_ABS := $(CURDIR)/$(BIN_DIR)
GO_CACHE_DIR := $(CURDIR)/.cache/go-build
GO_MOD_CACHE_DIR := $(CURDIR)/.cache/gomod
GOLANGCI_LINT_CACHE_DIR := $(CURDIR)/.cache/golangci-lint
ENV_FILE ?= deploy/.env.example
DEPLOY_ENV_FILE ?= deploy/prod.env
COMPOSE_FILE := deploy/docker-compose.dev.yml
OBSERVABILITY_COMPOSE_FILE := deploy/docker-compose.observability.yml
PROD_COMPOSE_FILE := deploy/docker-compose.prod.yml
PROD_ENV_FILE ?= deploy/prod.env.example
GOOSE_DIR := backend/migrations
SQLC_CONFIG := backend/sqlc/sqlc.yaml
MOBILE_DIR := mobile

export GOCACHE := $(GO_CACHE_DIR)
export GOMODCACHE := $(GO_MOD_CACHE_DIR)
export GOLANGCI_LINT_CACHE := $(GOLANGCI_LINT_CACHE_DIR)

ENVIRONMENT ?= $(shell sed -n 's/^ENVIRONMENT=//p' $(ENV_FILE))
export ENVIRONMENT
HTTP_ADDR ?= $(shell sed -n 's/^HTTP_ADDR=//p' $(ENV_FILE))
export HTTP_ADDR
LOG_LEVEL ?= $(shell sed -n 's/^LOG_LEVEL=//p' $(ENV_FILE))
export LOG_LEVEL
DATABASE_URL ?= $(shell sed -n 's/^DATABASE_URL=//p' $(ENV_FILE))
export DATABASE_URL
APP_DATABASE_URL ?= $(shell sed -n 's/^APP_DATABASE_URL=//p' $(ENV_FILE))
export APP_DATABASE_URL
WORKER_DATABASE_URL ?= $(shell sed -n 's/^WORKER_DATABASE_URL=//p' $(ENV_FILE))
export WORKER_DATABASE_URL
MINIO_ENDPOINT ?= $(shell sed -n 's/^MINIO_ENDPOINT=//p' $(ENV_FILE))
export MINIO_ENDPOINT
MINIO_BUCKET ?= $(shell sed -n 's/^MINIO_BUCKET=//p' $(ENV_FILE))
export MINIO_BUCKET
MINIO_ACCESS_KEY ?= $(shell sed -n 's/^MINIO_ACCESS_KEY=//p' $(ENV_FILE))
export MINIO_ACCESS_KEY
MINIO_SECRET_KEY ?= $(shell sed -n 's/^MINIO_SECRET_KEY=//p' $(ENV_FILE))
export MINIO_SECRET_KEY
MINIO_REGION ?= $(shell sed -n 's/^MINIO_REGION=//p' $(ENV_FILE))
export MINIO_REGION
JWT_SECRET ?= $(shell sed -n 's/^JWT_SECRET=//p' $(ENV_FILE))
export JWT_SECRET
NTFY_BASE_URL ?= $(shell sed -n 's/^NTFY_BASE_URL=//p' $(ENV_FILE))
export NTFY_BASE_URL
NTFY_TOPIC ?= $(shell sed -n 's/^NTFY_TOPIC=//p' $(ENV_FILE))
export NTFY_TOPIC
SMTP_HOST ?= $(shell sed -n 's/^SMTP_HOST=//p' $(ENV_FILE))
export SMTP_HOST
SMTP_PORT ?= $(shell sed -n 's/^SMTP_PORT=//p' $(ENV_FILE))
export SMTP_PORT
SMTP_FROM ?= $(shell sed -n 's/^SMTP_FROM=//p' $(ENV_FILE))
export SMTP_FROM
DIGEST_EMAIL_TO ?= $(shell sed -n 's/^DIGEST_EMAIL_TO=//p' $(ENV_FILE))
export DIGEST_EMAIL_TO
WHATSAPP_ENABLED ?= $(shell sed -n 's/^WHATSAPP_ENABLED=//p' $(ENV_FILE))
export WHATSAPP_ENABLED
WHATSAPP_ENDPOINT ?= $(shell sed -n 's/^WHATSAPP_ENDPOINT=//p' $(ENV_FILE))
export WHATSAPP_ENDPOINT
WHATSAPP_TOKEN ?= $(shell sed -n 's/^WHATSAPP_TOKEN=//p' $(ENV_FILE))
export WHATSAPP_TOKEN
WHATSAPP_DAILY_CAP ?= $(shell sed -n 's/^WHATSAPP_DAILY_CAP=//p' $(ENV_FILE))
export WHATSAPP_DAILY_CAP
WHATSAPP_WINDOW_CAP ?= $(shell sed -n 's/^WHATSAPP_WINDOW_CAP=//p' $(ENV_FILE))
export WHATSAPP_WINDOW_CAP
WHATSAPP_WINDOW_SECONDS ?= $(shell sed -n 's/^WHATSAPP_WINDOW_SECONDS=//p' $(ENV_FILE))
export WHATSAPP_WINDOW_SECONDS
GLITCHTIP_DSN ?= $(shell sed -n 's/^GLITCHTIP_DSN=//p' $(ENV_FILE))
export GLITCHTIP_DSN
OBSERVABILITY_RELEASE ?= $(shell sed -n 's/^OBSERVABILITY_RELEASE=//p' $(ENV_FILE))
export OBSERVABILITY_RELEASE
BACKUP_COMMAND ?= $(shell sed -n 's/^BACKUP_COMMAND=//p' $(ENV_FILE))
export BACKUP_COMMAND
BACKUP_OFFSITE_TARGET ?= $(shell sed -n 's/^BACKUP_OFFSITE_TARGET=//p' $(ENV_FILE))
export BACKUP_OFFSITE_TARGET
BACKUP_DRY_RUN ?= $(shell sed -n 's/^BACKUP_DRY_RUN=//p' $(ENV_FILE))
export BACKUP_DRY_RUN
BACKUP_MAX_AGE_HOURS ?= $(shell sed -n 's/^BACKUP_MAX_AGE_HOURS=//p' $(ENV_FILE))
export BACKUP_MAX_AGE_HOURS
RESTORE_TEST_COMMAND ?= $(shell sed -n 's/^RESTORE_TEST_COMMAND=//p' $(ENV_FILE))
export RESTORE_TEST_COMMAND
DPDP_PII_RETENTION_DAYS ?= $(shell sed -n 's/^DPDP_PII_RETENTION_DAYS=//p' $(ENV_FILE))
export DPDP_PII_RETENTION_DAYS

GOOSE_MODULE := github.com/pressly/goose/v3
GOOSE_CMD := github.com/pressly/goose/v3/cmd/goose
GOOSE_VERSION := $(shell go list -m -f '{{.Version}}' $(GOOSE_MODULE))
GOOSE := $(BIN_DIR)/goose

SQLC_MODULE := github.com/sqlc-dev/sqlc
SQLC_CMD := github.com/sqlc-dev/sqlc/cmd/sqlc
SQLC_VERSION := $(shell go list -m -f '{{.Version}}' $(SQLC_MODULE))
SQLC := $(BIN_DIR)/sqlc

GOLANGCI_LINT_MODULE := github.com/golangci/golangci-lint/v2
GOLANGCI_LINT_CMD := github.com/golangci/golangci-lint/v2/cmd/golangci-lint
GOLANGCI_LINT_VERSION := $(shell go list -m -f '{{.Version}}' $(GOLANGCI_LINT_MODULE))
GOLANGCI_LINT := $(BIN_DIR)/golangci-lint

GITLEAKS_MODULE := github.com/zricethezav/gitleaks/v8
GITLEAKS_CMD := github.com/zricethezav/gitleaks/v8
GITLEAKS_VERSION := $(shell go list -m -f '{{.Version}}' $(GITLEAKS_MODULE))
GITLEAKS := $(BIN_DIR)/gitleaks

GOVULNCHECK_MODULE := golang.org/x/vuln
GOVULNCHECK_CMD := golang.org/x/vuln/cmd/govulncheck
GOVULNCHECK_VERSION := $(shell go list -m -f '{{.Version}}' $(GOVULNCHECK_MODULE))
GOVULNCHECK := $(BIN_DIR)/govulncheck

GO_FILES := $(shell find . -name '*.go' -not -path './bin/*' -not -path './.cache/*')

.PHONY: up down observability observability-down prod-config prod-up prod-down deploy migrate migrate-down migrate-status seed-demo sqlc sqlc-verify run-api run-worker backup restore-test test e2e lint gitleaks govulncheck fmt fmt-check tidy flutter-get flutter-analyze flutter-test dart-test mobile-ci ci tools

up:
	docker compose -f $(COMPOSE_FILE) --env-file $(ENV_FILE) up -d --wait --wait-timeout 60

down:
	docker compose -f $(COMPOSE_FILE) --env-file $(ENV_FILE) down

observability:
	docker compose -f $(COMPOSE_FILE) -f $(OBSERVABILITY_COMPOSE_FILE) --env-file $(ENV_FILE) up -d --wait --wait-timeout 180 loki promtail grafana glitchtip-db glitchtip-redis glitchtip glitchtip-worker uptime-kuma

observability-down:
	docker compose -f $(COMPOSE_FILE) -f $(OBSERVABILITY_COMPOSE_FILE) --env-file $(ENV_FILE) down

prod-config:
	docker compose -f $(PROD_COMPOSE_FILE) --env-file $(PROD_ENV_FILE) config >/dev/null

prod-up:
	docker compose -f $(PROD_COMPOSE_FILE) --env-file $(PROD_ENV_FILE) up -d --wait --wait-timeout 240

prod-down:
	docker compose -f $(PROD_COMPOSE_FILE) --env-file $(PROD_ENV_FILE) down

deploy:
	PROD_COMPOSE_FILE="$(PROD_COMPOSE_FILE)" PROD_ENV_FILE="$(DEPLOY_ENV_FILE)" ./scripts/deploy-prod.sh

migrate:
	@if ls "$(GOOSE_DIR)"/*.sql >/dev/null 2>&1; then \
		go run ./backend/cmd/migrate -dir "$(GOOSE_DIR)" up; \
	else \
		echo "goose migrations not present yet; skipping"; \
	fi

migrate-down:
	@if ls "$(GOOSE_DIR)"/*.sql >/dev/null 2>&1; then \
		go run ./backend/cmd/migrate -dir "$(GOOSE_DIR)" down; \
	else \
		echo "goose migrations not present yet; skipping"; \
	fi

migrate-status:
	@if ls "$(GOOSE_DIR)"/*.sql >/dev/null 2>&1; then \
		go run ./backend/cmd/migrate -dir "$(GOOSE_DIR)" status; \
	else \
		echo "goose migrations not present yet; skipping"; \
	fi

seed-demo:
	go run ./backend/cmd/seed-demo

sqlc: $(SQLC)
	@if [ -f "$(SQLC_CONFIG)" ]; then \
		"$(SQLC)" generate -f "$(SQLC_CONFIG)"; \
	else \
		echo "sqlc config not present yet; skipping"; \
	fi

sqlc-verify: $(SQLC)
	@if [ -f "$(SQLC_CONFIG)" ]; then \
		before_diff="$$(mktemp)"; \
		after_diff="$$(mktemp)"; \
		before_status="$$(mktemp)"; \
		after_status="$$(mktemp)"; \
		trap 'rm -f "$$before_diff" "$$after_diff" "$$before_status" "$$after_status"' EXIT; \
		git diff -- backend/internal/db backend/sqlc > "$$before_diff"; \
		git status --porcelain -- backend/internal/db backend/sqlc > "$$before_status"; \
		"$(SQLC)" generate -f "$(SQLC_CONFIG)"; \
		git diff -- backend/internal/db backend/sqlc > "$$after_diff"; \
		git status --porcelain -- backend/internal/db backend/sqlc > "$$after_status"; \
		if ! cmp -s "$$before_diff" "$$after_diff" || ! cmp -s "$$before_status" "$$after_status"; then \
			cat "$$after_status"; \
			echo "sqlc output is stale; run make sqlc"; \
			exit 1; \
		fi; \
	fi

run-api:
	@if [ -f backend/cmd/api/main.go ]; then \
		go run ./backend/cmd/api; \
	else \
		echo "backend/cmd/api/main.go not present yet; skipping until M2"; \
	fi

run-worker:
	@if [ -f backend/cmd/worker/main.go ]; then \
		go run ./backend/cmd/worker; \
	else \
		echo "backend/cmd/worker/main.go not present yet; skipping until M2"; \
	fi

backup:
	./scripts/backup-walg.sh

restore-test:
	./scripts/restore-test.sh

test:
	go test -count=1 ./...

e2e:
	NOVOTRON_E2E=true go test -count=1 ./backend/e2e

lint: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" run ./...

gitleaks: $(GITLEAKS)
	"$(GITLEAKS)" detect --source . --no-banner --redact --config .gitleaks.toml

govulncheck: $(GOVULNCHECK)
	"$(GOVULNCHECK)" ./...

fmt:
	gofmt -w $(GO_FILES)

fmt-check:
	@files="$$(gofmt -l $(GO_FILES))"; \
	if [ -n "$$files" ]; then \
		echo "gofmt needed:"; \
		echo "$$files"; \
		exit 1; \
	fi

tidy:
	go mod tidy

flutter-get:
	@if [ -f "$(MOBILE_DIR)/pubspec.yaml" ]; then \
		cd "$(MOBILE_DIR)" && flutter pub get; \
	else \
		echo "mobile/pubspec.yaml not present; skipping"; \
	fi

flutter-analyze: flutter-get
	@if [ -f "$(MOBILE_DIR)/pubspec.yaml" ]; then \
		cd "$(MOBILE_DIR)" && flutter analyze; \
	fi

flutter-test: flutter-get
	@if [ -f "$(MOBILE_DIR)/pubspec.yaml" ]; then \
		cd "$(MOBILE_DIR)" && flutter test; \
	fi

dart-test: flutter-get
	@if [ -d "$(MOBILE_DIR)/test_dart" ]; then \
		cd "$(MOBILE_DIR)" && dart run test test_dart; \
	fi

mobile-ci: flutter-analyze flutter-test dart-test

ci: gitleaks govulncheck fmt-check lint sqlc-verify test e2e mobile-ci

tools: $(GOOSE) $(SQLC) $(GOLANGCI_LINT) $(GITLEAKS) $(GOVULNCHECK)

$(BIN_DIR):
	mkdir -p "$(BIN_DIR)"

$(GOOSE): | $(BIN_DIR)
	GOBIN="$(BIN_ABS)" go install $(GOOSE_CMD)@$(GOOSE_VERSION)

$(SQLC): | $(BIN_DIR)
	GOBIN="$(BIN_ABS)" go install $(SQLC_CMD)@$(SQLC_VERSION)

$(GOLANGCI_LINT): | $(BIN_DIR)
	GOBIN="$(BIN_ABS)" go install $(GOLANGCI_LINT_CMD)@$(GOLANGCI_LINT_VERSION)

$(GITLEAKS): | $(BIN_DIR)
	GOBIN="$(BIN_ABS)" go install $(GITLEAKS_CMD)@$(GITLEAKS_VERSION)

$(GOVULNCHECK): | $(BIN_DIR)
	GOBIN="$(BIN_ABS)" go install $(GOVULNCHECK_CMD)@$(GOVULNCHECK_VERSION)
