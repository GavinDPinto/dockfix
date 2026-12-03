BINARY  := dockfix
PKG     := ./cmd/dockfix
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO      ?= go

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*##/ {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: all
all: lint test build ## Lint, test and build

.PHONY: build
build: ## Build bin/dockfix
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) $(PKG)

.PHONY: install
install: ## Install dockfix into GOBIN
	$(GO) install -trimpath -ldflags "$(LDFLAGS)" $(PKG)

.PHONY: test
test: ## Run all tests (including golden-file tests)
	$(GO) test ./...

.PHONY: race
race: ## Run tests with the race detector
	$(GO) test -race ./...

.PHONY: cover
cover: ## Run tests with coverage
	$(GO) test -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out | tail -1

.PHONY: golden
golden: ## Regenerate golden files and docs/rules.md after an intended output change
	$(GO) test ./internal/cli -run 'Golden|Docs' -update
	@git --no-pager diff --stat -- testdata/golden docs/rules.md 2>/dev/null || true

.PHONY: fmt
fmt: ## Format code
	gofmt -w .

.PHONY: lint
lint: ## gofmt check, go vet, and golangci-lint if installed
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	$(GO) vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipped"; fi

.PHONY: tidy
tidy: ## go mod tidy
	$(GO) mod tidy

.PHONY: demo
demo: build ## Lint and preview fixes for the deliberately terrible fixture
	-./bin/$(BINARY) lint testdata/fixtures/terrible
	-./bin/$(BINARY) fix testdata/fixtures/terrible

.PHONY: snapshot
snapshot: ## Build release artifacts locally with GoReleaser (no publish)
	goreleaser release --snapshot --clean

.PHONY: release-check
release-check: ## Validate .goreleaser.yaml
	goreleaser check

.PHONY: clean
clean: ## Remove build output
	rm -rf bin dist coverage.out
