# ==============================================================================
# Build Metadata & Linker Flags
# ==============================================================================
VERSION    ?= $(shell git describe --tags --match "*[0-9]*.[0-9]*.[0-9]*" --dirty 2>/dev/null || echo "dev")
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_DATE := $(shell date -u +"%Y%m%d%H%M%S")

# ==============================================================================
# Directories & Artifact Discovery
# ==============================================================================
DIST_DIR    := dist
BIN_DIR     := $(DIST_DIR)/bin
PLUGIN_DIR  := $(DIST_DIR)/plugins

GO          := go

# Auto-discover all executables in ./cmd/<name>
CMD_DIRS    := $(wildcard cmd/*)
EXES        := $(patsubst cmd/%, $(BIN_DIR)/%, $(CMD_DIRS))

# Auto-discover all plugins in ./plugins/<name>
PLUGIN_DIRS := $(wildcard plugins/*)
PLUGINS     := $(patsubst plugins/%, $(PLUGIN_DIR)/%.so, $(PLUGIN_DIRS))

# Web Source
WEB_SRC     := web

# Version
MODULE     := $(shell $(GO) list -m)
BUILD_PKG  := github.com/babourine/x/pkg/build

LDFLAGS := -s -w \
	-X $(BUILD_PKG).Version=$(VERSION) \
	-X $(BUILD_PKG).Commit=$(COMMIT) \
	-X $(BUILD_PKG).Date=$(BUILD_DATE)

.PHONY: all exe plugins web test test-cover fmt tidy clean help docker-up

# Default target builds executables and plugins
all: tidy fmt exe plugins web

# ==============================================================================
# Build Targets (Output -> dist/)
# ==============================================================================

exe: $(EXES)

.PHONY: force-build
force-build:

$(BIN_DIR)/%: cmd/% force-build
	@mkdir -p $(@D)
	$(GO) build -ldflags="$(LDFLAGS)" -o $@ ./$<
	@echo "[EXE] Built $@ (version=$(VERSION), commit=$(COMMIT))"

plugins: $(PLUGINS)

$(PLUGIN_DIR)/%.so: plugins/% force-build
	@mkdir -p $(@D)
	$(GO) build -buildmode=plugin -ldflags="$(LDFLAGS)" -o $@ ./$<
	@echo "[PLUGIN] Built $@ (version=$(VERSION), commit=$(COMMIT))"

web-deps:
	@if ! command -v pnpm > /dev/null 2>&1; then \
		npm install --global "$$(node -p "require('./$(WEB_SRC)/package.json').packageManager")"; \
	fi
	pnpm --dir $(WEB_SRC) install --frozen-lockfile

web: web-deps
	pnpm --dir $(WEB_SRC) run build

test: web-deps
	$(GO) test -race -v ./...
	pnpm --dir $(WEB_SRC) test

test-cover:
	@mkdir -p $(DIST_DIR)
	$(GO) test -race -coverprofile=$(DIST_DIR)/coverage.out ./...
	$(GO) tool cover -html=$(DIST_DIR)/coverage.out -o $(DIST_DIR)/coverage.html
	@echo "[COVER] Report generated at $(DIST_DIR)/coverage.html"

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

clean:
	rm -rf $(DIST_DIR)

docker-up:
	BUILD_VERSION=$(VERSION) docker compose up --build -d

help:
	@echo "Usage: make [target1] [target2] ..."
	@echo ""
	@echo "Build Targets (output -> $(DIST_DIR)/):"
	@echo "  all        - Build default artifacts (exe, plugins, web)"
	@echo "  exe        - Build all ./cmd/* binaries into $(BIN_DIR)/"
	@echo "  plugins    - Build all ./plugins/* modules into $(PLUGIN_DIR)/"
	@echo "  web        - Build web assets"
	@echo ""
	@echo "Quality & Maintenance:"
	@echo "  test       - Run unit tests with race detector"
	@echo "  test-cover - Run tests and generate HTML coverage report in $(DIST_DIR)/"
	@echo "  fmt        - Format all Go source files"
	@echo "  tidy       - Run go mod tidy"
	@echo "  clean      - Remove $(DIST_DIR)/"
