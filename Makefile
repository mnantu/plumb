# plumb — developer Makefile (PLAN.md §17 hygiene)
#
# Release tooling (CI, golangci-lint, GoReleaser) is configured to handle
# MULTIPLE binaries from one tag. Today only cmd/pg-resilience exists; when
# more tools land under cmd/, `make build` and `make test` pick them up
# automatically.
#
# The shared three-zone lab (PLAN.md §18 M0) lives in lab/ and is driven
# by the lab-up / lab-stop / lab-down targets below.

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

# --- Lab (lab/, PLAN.md §18 M0) ---------------------------------------------

COMPOSE  := docker compose -f lab/docker-compose.yml
ETCD_VER := 3.5.15

.PHONY: lab-stage
lab-stage: ## Stage build inputs: etcd binaries for the scratch image, proxy CA for pip
	@mkdir -p lab/etcd/bin
	@if [ -x lab/etcd/bin/etcd ] && [ -x lab/etcd/bin/etcdctl ]; then \
	  echo "==> lab/etcd/bin already staged"; \
	else \
	  if [ -x /tmp/opencode/bin/etcd ] && [ -x /tmp/opencode/bin/etcdctl ]; then \
	    echo "==> staging etcd binaries from /tmp/opencode/bin"; \
	    cp /tmp/opencode/bin/etcd /tmp/opencode/bin/etcdctl lab/etcd/bin/; \
	  else \
	    echo "==> downloading etcd v$(ETCD_VER) (linux-amd64, static)"; \
	    t=$$(mktemp -d) && \
	    curl -fsSL https://github.com/etcd-io/etcd/releases/download/v$(ETCD_VER)/etcd-v$(ETCD_VER)-linux-amd64.tar.gz \
	      | tar xz -C $$t && \
	    cp $$t/etcd-v$(ETCD_VER)-linux-amd64/etcd $$t/etcd-v$(ETCD_VER)-linux-amd64/etcdctl lab/etcd/bin/ \
	      && rm -rf $$t; \
	  fi; \
	fi
	@if [ -n "$$PROXY_CA_CERT_B64" ]; then \
	  echo "==> staging MITM proxy CA (PROXY_CA_CERT_B64) for the patroni build"; \
	  echo "$$PROXY_CA_CERT_B64" | base64 -d > lab/patroni/ca.pem; \
	else \
	  echo "==> no PROXY_CA_CERT_B64 set; staging empty ca.pem (direct internet)"; \
	  : > lab/patroni/ca.pem; \
	fi

.PHONY: lab-up
lab-up: ## Build + start the 3-zone lab, wait for health, verify the app route
	@$(MAKE) --no-print-directory lab-stage
	# Proxy build args: in environments where egress goes through a MITM HTTPS
	# proxy (e.g. the sbx sandbox) these let pip verify PyPI; empty otherwise.
	$(COMPOSE) build \
		--build-arg HTTP_PROXY=$$HTTP_PROXY \
		--build-arg HTTPS_PROXY=$$HTTPS_PROXY \
		--build-arg NO_PROXY=$$NO_PROXY
	$(COMPOSE) up -d
	@echo "==> waiting for all 10 lab services to become healthy"
	# POSIX sh: make runs recipes with /bin/sh (dash on this host), so use
	# date +%s instead of the bash-only SECONDS variable, and guard the
	# health count so a transient docker failure cannot produce a bare
	# `[: -ge: unexpected operator`.
	@start=$$(date +%s); \
	while :; do \
	  healthy=$$(docker ps --filter name=plumb-lab- --filter health=healthy --format '{{.Names}}' 2>/dev/null | wc -l); \
	  case "$$healthy" in '' | *[!0-9]*) healthy=0;; esac; \
	  if [ "$$healthy" -ge 10 ]; then break; fi; \
	  now=$$(date +%s); \
	  if [ $$((now - start)) -ge 600 ]; then \
	    echo "lab did not reach a healthy state (after $$((now - start))s)"; \
	    $(COMPOSE) ps; $(COMPOSE) logs --tail 40; exit 1; \
	  fi; \
	  sleep 5; \
	done
	@echo "==> all 10 lab services healthy"
	@$(MAKE) --no-print-directory lab-test
	@echo "==> patronictl list"
	# Patroni 4.x has no `patroni list` subcommand; patronictl takes the
	# config file as a group-level -c option and the scope as an argument.
	$(COMPOSE) exec -T patroni1 patronictl -c /etc/patroni/patroni.yml list plumb-lab
	@echo "==> etcd endpoint status"
	$(COMPOSE) exec -T etcd1 /usr/local/bin/etcdctl endpoint status --endpoints=http://etcd1:2379,http://etcd2:2379,http://etcd3:2379 -w table

.PHONY: lab-test
lab-test: ## Write + read a row through the application route (pgb1)
	docker run --rm --network plumb-lab_app -e PGPASSWORD=plumb postgres:16 \
	  psql -h pgb1 -U postgres -d postgres -v ON_ERROR_STOP=1 \
	  -c "CREATE TABLE IF NOT EXISTS m0_lab_write (id serial PRIMARY KEY, v text NOT NULL, ts timestamptz NOT NULL DEFAULT now())" \
	  -c "INSERT INTO m0_lab_write (v) VALUES ('write-through-pgbouncer @ ' || now()::text)" \
	  -c "SELECT id, v, ts FROM m0_lab_write ORDER BY id DESC LIMIT 3" \
	  -c "SELECT pg_is_in_recovery() AS in_recovery"

.PHONY: lab-stop
lab-stop: ## Stop the lab, keep the etcd volumes
	$(COMPOSE) stop

.PHONY: lab-down
lab-down: ## Stop the lab and remove its volumes
	$(COMPOSE) down -v

.PHONY: clean
clean: ## Remove local build artifacts
	rm -rf $(BIN) dist coverage.* *.test
