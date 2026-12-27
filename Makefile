# ------------------------------------------------------------------------------
# Build metadata & linker flags
# ------------------------------------------------------------------------------
# Tags are vX.Y.Z; the leading "v" is dropped so the UI (which renders "v<version>") doesn't show "vv".
# Docker builds have no .git, so the Dockerfile passes VERSION/COMMIT in on the make command line.
VERSION    ?= $(patsubst v%,%,$(shell git describe --tags --match "*[0-9]*.[0-9]*.[0-9]*" --dirty 2>/dev/null || echo "dev"))
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_DATE := $(shell date -u +"%Y%m%d%H%M%S")

BUILD_PKG  := github.com/babourine/x/pkg/build
# DEBUG=1 keeps symbols and disables optimizations (for dlv). It applies to binaries, plugins
# and `make dev` alike: Go plugins only load into a host built with the same flags.
DEBUG      ?=
ifeq ($(DEBUG),1)
STRIP_FLAGS    :=
GO_BUILD_FLAGS ?= -gcflags=all=-N\ -l
else
STRIP_FLAGS    := -s -w
GO_BUILD_FLAGS ?=
endif
LDFLAGS    := $(STRIP_FLAGS) \
	-X $(BUILD_PKG).Version=$(VERSION) \
	-X $(BUILD_PKG).Commit=$(COMMIT) \
	-X $(BUILD_PKG).Date=$(BUILD_DATE)

# ------------------------------------------------------------------------------
# Directories & artifact discovery
# ------------------------------------------------------------------------------
DIST_DIR    := dist
BIN_DIR     := $(DIST_DIR)/bin
PLUGIN_DIR  := $(DIST_DIR)/plugins
GO_COVER    := $(DIST_DIR)/go-coverage

GO            ?= go
# Narrow Go test scope, e.g. make go-test PKG=./pkg/foo/...
PKG           ?= ./...
GO_TEST_FLAGS ?= -race

# Pinned tool versions (run via `go run`, so nothing is added to go.mod)
STATICCHECK_VERSION ?= 2026.2.2
GOVULNCHECK_VERSION ?= v1.11.0
# ANTLR-generated parser (regenerated from the grammar, never edited by hand)
GENERATED_PKG := internal/pkg/sql/parser/trino/grammar
# Excluded from the coverage summary and ratchet: generated code, and test-only code under test/
COVER_EXCLUDE ?= /$(GENERATED_PKG)/|/heimdall/test/
COVER_BASELINE := scripts/ci/coverage-baseline.txt

# Local dev: postgres in docker, heimdall from source
COMPOSE     := BUILD_VERSION=$(VERSION) BUILD_COMMIT=$(COMMIT) docker compose
DB_SERVICE  := postgres
SVC_SERVICE := heimdall
DEV_CONF    ?= configs/local-cli.yaml
DB_LIST     := assets/databases/postgres/heimdall/build/heimdall.lst
DEV_API_URL ?= http://localhost:9090
E2E_BASE_URL ?= http://localhost:9090
# Throwaway database for `make test-integration`, dropped and recreated on every run.
# `override`: the name can't come from the command line, so the drop never hits the dev database.
override TEST_DB := heimdall_test
TEST_DB_URL := postgres://heimdall:heimdall@localhost:5433/$(TEST_DB)?sslmode=disable

CMD_DIRS    := $(wildcard cmd/*)
EXES        := $(patsubst cmd/%, $(BIN_DIR)/%, $(CMD_DIRS))
# plugins/<kind>/<name>/ builds $(PLUGIN_DIR)/<kind>/<name>.so
PLUGIN_DIRS := $(patsubst %/,%,$(wildcard plugins/*/*/))
PLUGINS     := $(patsubst plugins/%, $(PLUGIN_DIR)/%.so, $(PLUGIN_DIRS))

WEB_DIR     := web
WEB_MAKE    := $(MAKE) --no-print-directory -C $(WEB_DIR)

.DEFAULT_GOAL := all

# ==============================================================================
##@ Whole project
# ==============================================================================
.PHONY: all build test cover fmt tidy lint vuln check clean help

all: ## tidy + fmt (Go), then build everything
	@$(MAKE) --no-print-directory go-tidy go-fmt
	@$(MAKE) --no-print-directory build

build: go-build web-build ## Build Go binaries, plugins and web assets

test: go-test web-test ## Run Go and web tests

cover: go-cover web-cover ## Run Go and web tests with coverage

fmt: go-fmt ## Format Go sources

tidy: go-tidy ## go mod tidy

lint: go-lint web-lint ## Run Go and web linters

vuln: go-vuln ## Check Go dependencies for known vulnerabilities

check: go-fmt-check go-tidy-check go-vet lint vuln build cover go-cover-check ## Every CI check plus vuln; must pass

clean: ## Remove dist/
	rm -rf $(DIST_DIR)

help: ## Show this help
	@echo "Usage: make [target ...] [VAR=value ...]"
	@awk 'BEGIN {FS = ":.*## "} \
		/^##@/ { printf "\n%s:\n", substr($$0, 5); next } \
		/^[a-zA-Z0-9_-]+:.*## / { printf "  %-18s %s\n", $$1, $$2 }' $(firstword $(MAKEFILE_LIST))

# ==============================================================================
##@ Go
# ==============================================================================
.PHONY: go-all go-build go-exe go-plugins go-test go-cover go-fmt go-tidy go-vet go-clean FORCE \
	go-lint go-vuln go-fmt-check go-tidy-check go-cover-summary go-cover-check go-cover-baseline

go-all: ## Clean, tidy, fmt, build, then test with coverage (Go only)
	@$(MAKE) --no-print-directory go-clean
	@$(MAKE) --no-print-directory go-tidy go-fmt
	@$(MAKE) --no-print-directory go-build
	@$(MAKE) --no-print-directory go-cover

go-build: go-exe go-plugins ## Build all Go binaries and plugins

go-exe: $(EXES) ## Build ./cmd/* into dist/bin/

go-plugins: $(PLUGINS) ## Build ./plugins/* into dist/plugins/
	@# heimdall loads every .so under plugin_directory: drop any no plugins/<kind>/<name>/ builds,
	@# such as one from an older layout, or it fails (or shadows a compiled-in plugin) at startup
	@find $(PLUGIN_DIR) -name '*.so' $(foreach p,$(PLUGINS),! -path '$(p)') -printf '[PLUGIN] Removed stale %p\n' -delete
	@find $(PLUGIN_DIR) -mindepth 1 -type d -empty -delete

# Always hand off to `go build`; its own cache decides what is stale.
FORCE:

$(BIN_DIR)/%: cmd/% FORCE
	@mkdir -p $(@D)
	$(GO) build $(GO_BUILD_FLAGS) -ldflags="$(LDFLAGS)" -o $@ ./$<
	@echo "[EXE] Built $@ (version=$(VERSION), commit=$(COMMIT))"

$(PLUGIN_DIR)/%.so: plugins/% FORCE
	@mkdir -p $(@D)
	$(GO) build -buildmode=plugin $(GO_BUILD_FLAGS) -ldflags="$(LDFLAGS)" -o $@ ./$<
	@echo "[PLUGIN] Built $@ (version=$(VERSION), commit=$(COMMIT))"

go-test: ## Run Go tests with race detector (PKG=./... to narrow)
	$(GO) test $(GO_TEST_FLAGS) -v $(PKG)

go-cover: ## Go coverage -> dist/go-coverage.html
	@mkdir -p $(DIST_DIR)
	$(GO) test $(GO_TEST_FLAGS) -coverprofile=$(GO_COVER).out $(PKG)
	$(GO) tool cover -html=$(GO_COVER).out -o $(GO_COVER).html
	@echo "[COVER] Go report at $(GO_COVER).html"

go-fmt: ## go fmt
	$(GO) fmt ./...

go-tidy: ## go mod tidy
	$(GO) mod tidy

go-vet: ## go vet (generated parser: every check except "unreachable")
	$(GO) vet $$($(GO) list ./... | grep -v '/$(GENERATED_PKG)$$')
	$(GO) vet -unreachable=false ./$(GENERATED_PKG)

go-lint: ## staticcheck (pinned via STATICCHECK_VERSION; skips the generated parser)
	$(GO) run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) $$($(GO) list ./... | grep -v '/$(GENERATED_PKG)$$')

go-vuln: ## govulncheck (pinned via GOVULNCHECK_VERSION; needs vuln.go.dev)
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

go-fmt-check: ## Fail if any Go file is not gofmt-formatted
	@out="$$(gofmt -l $$(git ls-files '*.go'))"; \
	if [ -n "$$out" ]; then echo "[FMT] not formatted:"; echo "$$out"; exit 1; fi

go-tidy-check: ## Fail if go.mod/go.sum are not tidy
	$(GO) mod tidy -diff

go-cover-summary: ## Per-package coverage table (markdown) from the last go-cover run
	@scripts/ci/coverage.sh summary $(GO_COVER).out "$(COVER_EXCLUDE)"

go-cover-check: ## Fail if total coverage dropped below the recorded baseline
	@scripts/ci/coverage.sh check $(GO_COVER).out "$(COVER_EXCLUDE)" $(COVER_BASELINE)

go-cover-baseline: ## Record the current total coverage as the new baseline
	@scripts/ci/coverage.sh baseline $(GO_COVER).out "$(COVER_EXCLUDE)" $(COVER_BASELINE)

go-clean: ## Remove Go build outputs and coverage
	rm -rf $(BIN_DIR) $(PLUGIN_DIR) $(GO_COVER).out $(GO_COVER).html

# ==============================================================================
##@ Web (delegates to web/Makefile)
# ==============================================================================
.PHONY: web-all web-deps web-build web-test web-cover web-lint web-clean web-dev web-start

web-all: ## Clean, install, build, then test with coverage (web only)
	@$(WEB_MAKE) all

web-deps: ## Install web dependencies
	@$(WEB_MAKE) deps

web-build: ## Build web assets
	@$(WEB_MAKE) build

web-test: ## Run web tests
	@$(WEB_MAKE) test

web-cover: ## Run web tests with coverage
	@$(WEB_MAKE) cover

web-lint: ## Lint web sources
	@$(WEB_MAKE) lint

web-clean: ## Remove web node_modules and build output
	@$(WEB_MAKE) clean

web-dev: ## next dev on :4000 against DEV_API_URL (hot reload)
	@$(WEB_MAKE) dev API_URL=$(DEV_API_URL)

web-start: ## Serve the built UI on :3000, where heimdall proxies it (run web-build first)
	@$(WEB_MAKE) start

# ------------------------------------------------------------------------------
# Backward-compatible aliases (old target names)
# ------------------------------------------------------------------------------
.PHONY: exe plugins web test-cover
exe: go-exe
plugins: go-plugins
web: web-build
test-cover: cover

# ==============================================================================
##@ Docker stack
# ==============================================================================
.PHONY: docker-up docker-down docker-reset docker-logs docker-ps docker-smoke test-e2e test-integration test-stack

docker-up: ## Build and start postgres + heimdall (with UI); waits until healthy
	$(COMPOSE) up --build -d --wait

docker-down: ## Stop and remove the stack (keeps the database volume)
	$(COMPOSE) down

docker-reset: ## Stop the stack AND delete the database volume
	$(COMPOSE) down -v

docker-logs: ## Follow logs (SVC=heimdall|postgres to narrow)
	$(COMPOSE) logs -f $(SVC)

docker-ps: ## Show stack containers
	$(COMPOSE) ps

docker-smoke: ## Smoke-test a running stack (BASE_URL to override)
	@scripts/ci/smoke.sh

# -count=1: never cache results from a live stack; no -race: the server runs in another process
test-e2e: ## e2e API tests against a running stack (make docker-up first; E2E_BASE_URL to override)
	HEIMDALL_E2E_BASE_URL=$(E2E_BASE_URL) $(GO) test -count=1 -v ./test/e2e/...

# Separate -c flags run outside a transaction, which drop/create database requires.
test-integration: ## DB tests in a fresh heimdall_test database (make db-up first; PKG to narrow)
	$(COMPOSE) exec -T $(DB_SERVICE) psql -U heimdall -d heimdall -v ON_ERROR_STOP=1 \
		-c 'drop database if exists $(TEST_DB) with (force)' -c 'create database $(TEST_DB)'
	HEIMDALL_TEST_DATABASE='$(TEST_DB_URL)' $(GO) test -count=1 -race $(PKG)

test-stack: ## Integration tests, then e2e and smoke tests against a freshly built stack (what CI runs)
	$(MAKE) db-up
	$(MAKE) test-integration
	$(MAKE) docker-up
	$(MAKE) test-e2e
	$(MAKE) docker-smoke

# ==============================================================================
##@ Local dev (postgres in docker, heimdall from source)
# ==============================================================================
.PHONY: db-up db-down db-schema db-psql svc-stop svc-up dev dev-validate

db-up: ## Start only postgres and wait until it's healthy (host port 5433)
	$(COMPOSE) up -d --wait $(DB_SERVICE)

db-down: ## Stop postgres (data is kept)
	$(COMPOSE) stop $(DB_SERVICE)

db-schema: ## Deploy/upgrade the schema into the local postgres (idempotent)
	$(GO) run ./cmd/deploydb -conf $(DEV_CONF) $(DB_LIST)

db-psql: ## psql shell into the local database
	$(COMPOSE) exec $(DB_SERVICE) psql -U heimdall heimdall

svc-stop: ## Stop the heimdall container so :9090 is free for `make dev`
	$(COMPOSE) stop $(SVC_SERVICE)

svc-up: ## Rebuild and start the heimdall container again
	$(COMPOSE) up --build -d --wait $(SVC_SERVICE)

dev: svc-stop db-up db-schema go-plugins ## Run heimdall from source against docker postgres (DEBUG=1 for dlv builds)
	$(GO) run $(GO_BUILD_FLAGS) -ldflags="$(LDFLAGS)" ./cmd/heimdall server -conf $(DEV_CONF)

dev-validate: go-plugins ## Validate DEV_CONF (loads plugins, so builds them first)
	$(GO) run $(GO_BUILD_FLAGS) -ldflags="$(LDFLAGS)" ./cmd/heimdall validate -conf $(DEV_CONF)