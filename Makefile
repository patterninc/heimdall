# ------------------------------------------------------------------------------
# Build metadata & linker flags
# ------------------------------------------------------------------------------
VERSION    ?= $(shell git describe --tags --match "*[0-9]*.[0-9]*.[0-9]*" --dirty 2>/dev/null || echo "dev")
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_DATE := $(shell date -u +"%Y%m%d%H%M%S")

BUILD_PKG  := github.com/babourine/x/pkg/build
LDFLAGS    := -s -w \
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

CMD_DIRS    := $(wildcard cmd/*)
EXES        := $(patsubst cmd/%, $(BIN_DIR)/%, $(CMD_DIRS))
PLUGIN_DIRS := $(wildcard plugins/*)
PLUGINS     := $(patsubst plugins/%, $(PLUGIN_DIR)/%.so, $(PLUGIN_DIRS))

WEB_DIR     := web
WEB_MAKE    := $(MAKE) --no-print-directory -C $(WEB_DIR)

.DEFAULT_GOAL := all

# ==============================================================================
##@ Whole project
# ==============================================================================
.PHONY: all build test cover fmt tidy clean docker-up help

all: ## tidy + fmt (Go), then build everything
	@$(MAKE) --no-print-directory go-tidy go-fmt
	@$(MAKE) --no-print-directory build

build: go-build web-build ## Build Go binaries, plugins and web assets

test: go-test web-test ## Run Go and web tests

cover: go-cover web-cover ## Run Go and web tests with coverage

fmt: go-fmt ## Format Go sources

tidy: go-tidy ## go mod tidy

clean: ## Remove dist/
	rm -rf $(DIST_DIR)

docker-up: ## Build and start the docker compose stack
	BUILD_VERSION=$(VERSION) docker compose up --build -d

help: ## Show this help
	@echo "Usage: make [target ...] [VAR=value ...]"
	@awk 'BEGIN {FS = ":.*## "} \
		/^##@/ { printf "\n%s:\n", substr($$0, 5); next } \
		/^[a-zA-Z0-9_-]+:.*## / { printf "  %-14s %s\n", $$1, $$2 }' $(firstword $(MAKEFILE_LIST))

# ==============================================================================
##@ Go
# ==============================================================================
.PHONY: go-all go-build go-exe go-plugins go-test go-cover go-fmt go-tidy go-vet go-clean FORCE

go-all: ## Clean, tidy, fmt, build, then test with coverage (Go only)
	@$(MAKE) --no-print-directory go-clean
	@$(MAKE) --no-print-directory go-tidy go-fmt
	@$(MAKE) --no-print-directory go-build
	@$(MAKE) --no-print-directory go-cover

go-build: go-exe go-plugins ## Build all Go binaries and plugins

go-exe: $(EXES) ## Build ./cmd/* into dist/bin/

go-plugins: $(PLUGINS) ## Build ./plugins/* into dist/plugins/

# Always hand off to `go build`; its own cache decides what is stale.
FORCE:

$(BIN_DIR)/%: cmd/% FORCE
	@mkdir -p $(@D)
	$(GO) build -ldflags="$(LDFLAGS)" -o $@ ./$<
	@echo "[EXE] Built $@ (version=$(VERSION), commit=$(COMMIT))"

$(PLUGIN_DIR)/%.so: plugins/% FORCE
	@mkdir -p $(@D)
	$(GO) build -buildmode=plugin -ldflags="$(LDFLAGS)" -o $@ ./$<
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

go-vet: ## go vet
	$(GO) vet ./...

go-clean: ## Remove Go build outputs and coverage
	rm -rf $(BIN_DIR) $(PLUGIN_DIR) $(GO_COVER).out $(GO_COVER).html

# ==============================================================================
##@ Web (delegates to web/Makefile)
# ==============================================================================
.PHONY: web-all web-deps web-build web-test web-cover web-lint web-clean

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

# ------------------------------------------------------------------------------
# Backward-compatible aliases (old target names)
# ------------------------------------------------------------------------------
.PHONY: exe plugins web test-cover
exe: go-exe
plugins: go-plugins
web: web-build
test-cover: cover