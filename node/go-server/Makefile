# RigRun TUI - Makefile
# Build, test, and release automation for the Go desktop TUI
#
# Usage:
#   make          - Run default target (all)
#   make build    - Build for current platform
#   make test     - Run all tests
#   make help     - Show all available targets

SHELL := /bin/bash

# Version injection variables
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")

# Go build settings
MODULE     := github.com/jeranaias/rigrun-tui
BINARY     := rigrun
LDFLAGS    := -X main.Version=$(VERSION) -X main.BuildDate=$(BUILD_TIME) -X main.GitCommit=$(GIT_COMMIT)
GOFLAGS    ?=

# Detect OS for binary extension
ifeq ($(OS),Windows_NT)
  BINARY_EXT := .exe
else
  BINARY_EXT :=
endif

# Cross-compilation targets
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

# Default target
.DEFAULT_GOAL := all

##@ General

.PHONY: all
all: fmt vet lint test build ## Run fmt, vet, lint, test, and build

.PHONY: help
help: ## Show this help message
	@echo "RigRun TUI - Build Targets"
	@echo ""
	@awk 'BEGIN {FS = ":.*##"; printf "  \033[36m%-15s\033[0m %s\n", "Target", "Description"; printf "  \033[36m%-15s\033[0m %s\n", "------", "-----------"} /^[a-zA-Z_-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

##@ Build

.PHONY: build
build: ## Build for current platform
	go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BINARY)$(BINARY_EXT) .

.PHONY: build-all
build-all: ## Cross-compile for all platforms
	@mkdir -p dist
	@for platform in $(PLATFORMS); do \
		GOOS=$${platform%/*}; \
		GOARCH=$${platform#*/}; \
		ext=""; \
		if [ "$$GOOS" = "windows" ]; then ext=".exe"; fi; \
		output="dist/$(BINARY)-$${GOOS}-$${GOARCH}$${ext}"; \
		echo "Building $$output ..."; \
		GOOS=$$GOOS GOARCH=$$GOARCH CGO_ENABLED=0 go build $(GOFLAGS) \
			-ldflags '$(LDFLAGS)' \
			-o "$$output" . || exit 1; \
	done
	@echo "All builds complete. Artifacts in dist/"

.PHONY: build-server
build-server: ## Build HTTP server for current platform
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o rigrun-server$(BINARY_EXT) ./cmd/serve

.PHONY: build-airgap
build-airgap: ## Build air-gapped server (no cloud, NIST SC-7)
	CGO_ENABLED=0 go build -tags airgap $(GOFLAGS) -ldflags '$(LDFLAGS)' -o rigrun-server-airgap$(BINARY_EXT) ./cmd/serve

.PHONY: build-fips
build-fips: ## Build with FIPS 140-2 (Linux only, requires CGO)
	@./scripts/build_fips.sh

.PHONY: install
install: ## Install binary to GOBIN
	go install $(GOFLAGS) -ldflags '$(LDFLAGS)' .

.PHONY: clean
clean: ## Remove build artifacts
	rm -f $(BINARY) $(BINARY).exe
	rm -rf dist/
	rm -f coverage.out coverage.html
	rm -f security.test.exe test.exe

##@ Test

.PHONY: test
test: ## Run all tests
	go test ./...

.PHONY: test-cover
test-cover: ## Run tests with coverage report
	go test -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out
	@echo "To view HTML report: go tool cover -html=coverage.out -o coverage.html"

.PHONY: test-race
test-race: ## Run tests with race detector
	go test -race ./...

.PHONY: test-stress
test-stress: ## Run stress tests (build tag: stress)
	go test -v -race -tags stress -timeout 10m ./...

.PHONY: test-fuzz
test-fuzz: ## Run fuzz tests for 30 seconds
	@echo "Running fuzz tests (30s per target)..."
	@for pkg in $$(go list ./... 2>/dev/null); do \
		fuzz_targets=$$(go test -list '^Fuzz' "$$pkg" 2>/dev/null | grep '^Fuzz' || true); \
		for target in $$fuzz_targets; do \
			echo "Fuzzing $$pkg/$$target ..."; \
			go test -fuzz="$$target" -fuzztime=30s "$$pkg" || exit 1; \
		done; \
	done
	@echo "Fuzz testing complete."

##@ Code Quality

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run ./...

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: vuln
vuln: ## Run govulncheck for known vulnerabilities
	govulncheck ./...

.PHONY: fmt
fmt: ## Format Go source files
	gofmt -w .
