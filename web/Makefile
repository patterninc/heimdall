PNPM       ?= pnpm
# Extra args for the "test" script when collecting coverage (vitest/jest style)
COVER_ARGS ?=

# Build output directory (removed by `clean`)
OUT_DIR    ?= dist

# Re-install only when package.json or the lockfile change.
STAMP := node_modules/.make-install-stamp

.DEFAULT_GOAL := build

.PHONY: all deps build test cover lint clean dev start help

all: ## Clean, install, build, then test with coverage
	@$(MAKE) --no-print-directory clean
	@$(MAKE) --no-print-directory build
	@$(MAKE) --no-print-directory cover

deps: $(STAMP) ## Install dependencies (only when lockfile changes)

$(STAMP): package.json pnpm-lock.yaml
	@if ! command -v $(PNPM) > /dev/null 2>&1; then \
		npm install --global "$$(node -p "require('./package.json').packageManager")"; \
	fi
	$(PNPM) install --frozen-lockfile
	@touch $@

build: deps ## Build web assets
	$(PNPM) run build

test: deps ## Run tests
	$(PNPM) test

cover: deps ## Run tests with coverage
	$(PNPM) test $(COVER_ARGS)

lint: deps ## Run the "lint" script
	$(PNPM) run lint

# API location for `dev`; next.config.ts rewrites /api/v1 there (read at dev-server start)
API_URL ?= http://localhost:9090

dev: deps ## next dev on :4000 with hot reload, API at API_URL
	API_URL=$(API_URL) $(PNPM) run dev

start: ## Serve the last build on :3000 (where heimdall proxies the UI)
	PORT=3000 $(PNPM) run start

clean: ## Remove node_modules and build output (forces reinstall)
	rm -rf node_modules .next coverage $(OUT_DIR)

help: ## Show this help
	@echo "Usage: make [target ...]"
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / { printf "  %-8s %s\n", $$1, $$2 }' $(firstword $(MAKEFILE_LIST))