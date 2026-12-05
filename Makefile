# plumb — developer Makefile (PLAN.md §17 hygiene)
#
# Release tooling (CI, golangci-lint, GoReleaser) is configured to handle
# MULTIPLE binaries from one tag. Today only cmd/pg-resilience exists; when
# more tools land under cmd/, `make build` and `make test` pick them up
# automatically. The shared docker-compose lab and its `lab-up`/`lab-down`
# targets arrive with the lab milestone (PLAN.md §18 M0) and are deliberately
# not stubbed here.

GO      ?= go
BIN     := bin
MODULE  := github.com/mnantu/plumb

# Every directory under cmd/ is a buildable tool.
CMDS    := $(patsubst cmd/%,%,$(wildcard cmd/*))

.PHONY: help
help: ## Show available targets
	@echo "plumb — common targets:"
	@grep -hE '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN{FS=":.*## "}{printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build every tool under cmd/ into bin/
	@mkdir -p $(BIN)
	@for b in $(CMDS); do \
	  v=$$(git describe --tags --always --dirty 2>/dev/null || echo dev); \
	  c=$$(git rev-parse --short HEAD 2>/dev/null || echo none); \
	  d=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	  echo "==> building $$b (v$$v, $$c)"; \
	  $(GO) build -trimpath \
	    -ldflags "-s -w -X main.version=$$v -X main.commit=$$c -X main.date=$$d" \
	    -o $(BIN)/$$b ./cmd/$$b || exit 1; \
	done

.PHONY: test
test: ## Run all tests
	$(GO) test -count=1 ./...

.PHONY: vet
vet: ## Run go vet
	$(GO) vet ./...

.PHONY: fmt
fmt: ## Format all Go source (gofmt -w)
	$(GO) fmt ./...

.PHONY: fmt-check
fmt-check: ## Fail if any Go source is not gofmt-clean
	@test -z "$$(gofmt -l .)" && echo "gofmt: clean" || { echo "gofmt: these files need formatting:"; gofmt -l .; exit 1; }

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run

.PHONY: check
check: ## Local pre-push gate: fmt-check + vet + test
	@$(MAKE) --no-print-directory fmt-check
	@$(MAKE) --no-print-directory vet
	@$(MAKE) --no-print-directory test

.PHONY: release-check
release-check: ## Validate the GoReleaser config
	goreleaser check

.PHONY: snapshot
snapshot: ## Build a local (non-published) release into dist/
	goreleaser release --clean --snapshot

.PHONY: clean
clean: ## Remove local build artifacts
	rm -rf $(BIN) dist coverage.* *.test
