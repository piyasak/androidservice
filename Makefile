# DroidFleet AI — developer entry points. See README.md.
SHELL := /bin/bash
GO ?= go
WEB := apps/web
TEST_DATABASE_URL ?= postgres://droidfleet:droidfleet-dev@127.0.0.1:5432/droidfleet_test?sslmode=disable

DESKTOP := apps/desktop
DESKTOP_OUT := $(DESKTOP)/build

.PHONY: desktop-web desktop-linux desktop-windows desktop-macos desktop-selftest help env build build-go build-web test test-unit test-race web-test lint vet dev worker controlplane e2e load compose-up compose-down probe licensectl

help: ## List targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*##/\t/' | sort

env: ## Generate .env with random local secrets (refuses to overwrite)
	@./scripts/gen-env.sh

probe: ## Read-only host capability probe (KVM, binder, docker, adb)
	@./scripts/host-probe.sh

build: build-go build-web ## Build everything

build-go: ## Build Go binaries into ./bin
	$(GO) build -trimpath -o bin/droidfleet-controlplane ./services/control-plane/cmd/controlplane
	$(GO) build -trimpath -o bin/droidfleet-worker ./services/worker/cmd/worker
	$(GO) build -trimpath -o bin/licensectl ./services/control-plane/cmd/licensectl

build-web: ## Build the web UI into apps/web/dist
	cd $(WEB) && npm ci --no-audit --no-fund && npm run build

vet: ## go vet + gofmt check
	$(GO) vet ./...
	@test -z "$$(gofmt -l adapters packages services db)" || (gofmt -l adapters packages services db; exit 1)

test-unit: ## Go tests that need no database
	$(GO) test ./adapters/... ./packages/... ./services/worker/... ./services/control-plane/internal/auth/... ./services/control-plane/internal/bus/... ./services/control-plane/internal/artifacts/... ./services/control-plane/internal/entitlement/... ./services/control-plane/internal/secrets/...

test: vet ## All Go tests incl. PostgreSQL integration tests (TEST_DATABASE_URL)
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' $(GO) test -count=1 -p 1 ./...

test-race: ## Go tests with the race detector
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' $(GO) test -race -count=1 -p 1 ./...

web-test: ## Typecheck, lint and unit-test the web UI
	cd $(WEB) && npm run typecheck && npm run lint && npm test

lint: vet web-test ## All static checks

controlplane: build-go ## Run the control plane with .env
	set -a; source .env; set +a; ./bin/droidfleet-controlplane

worker: build-go ## Run a worker with .env (enrolls with the dev token on first start)
	set -a; source .env; set +a; ./bin/droidfleet-worker

dev: build ## Run control plane + one mock worker locally (Ctrl-C stops both)
	@./scripts/dev.sh

e2e: ## Playwright UI tests against a running stack (BASE_URL, DEMO_PASSWORD)
	cd tests/e2e && npm ci --no-audit --no-fund && npx playwright test --trace off

load: ## Control-plane load benchmark with mock devices (see tests/load/README.md)
	./tests/load/run.sh

compose-up: ## Full stack in Docker Compose
	docker compose -f infra/compose/docker-compose.yml --env-file .env up -d --build

compose-down: ## Stop the Compose stack (volumes are kept)
	docker compose -f infra/compose/docker-compose.yml --env-file .env down

licensectl: build-go ## Build the entitlement signing tool

# ---- DroidFleet Desktop (ADR 0006). Phase 1: mock engine only. ----
desktop-web: build-web ## Copy the production web UI into the desktop app
	@find $(DESKTOP)/frontend/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R $(WEB)/dist/. $(DESKTOP)/frontend/dist/

desktop-linux: ## Build the desktop app for Linux (needs libwebkit2gtk-4.1-dev; dev/CI only, not a v1 platform)
	cd $(DESKTOP) && CGO_ENABLED=1 $(GO) build -tags desktop,production,webkit2_41 -trimpath -ldflags "-s -w" -o build/droidfleet-desktop .

desktop-windows: ## Cross-compile the desktop app for Windows x64 (no cgo needed)
	cd $(DESKTOP) && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) build -tags desktop,production -trimpath -ldflags "-s -w -H windowsgui" -o build/droidfleet-desktop.exe .

desktop-macos: ## Build the desktop app on macOS (Apple Silicon; needs Xcode command line tools)
	cd $(DESKTOP) && CGO_ENABLED=1 CGO_CFLAGS="-mmacosx-version-min=13.0" \
		CGO_LDFLAGS="-framework UniformTypeIdentifiers -mmacosx-version-min=13.0" \
		$(GO) build -tags desktop,production -trimpath -ldflags "-s -w" -o build/droidfleet-desktop .
	./scripts/desktop-macos-bundle.sh $(DESKTOP_OUT)/droidfleet-desktop

desktop-selftest: ## Run the UI self-test of a built Linux desktop app under Xvfb
	./scripts/desktop-selftest.sh $(DESKTOP_OUT)/droidfleet-desktop
