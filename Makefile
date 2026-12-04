# ANSL Ground Control: developer entry points. Run `make help`.
SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

COMPOSE   := docker compose -f deploy/compose/docker-compose.yml --env-file .env
# Profiles started by `make up`. Lighter machine: make up PROFILES="app sim"
PROFILES  ?= app sim obs
PROFILE_FLAGS := $(foreach p,$(PROFILES),--profile $(p))
ALL_PROFILES  := --profile app --profile sim --profile obs
BACKEND   := backend
GO        ?= go
BUF       ?= buf
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS   := -s -w -X main.version=$(VERSION)

.env:
	cp .env.example .env
	@echo "created .env from .env.example (development defaults)"

## ---------- Contracts --------------------------------------------------------
.PHONY: proto proto-lint proto-breaking proto-ts
proto: ## Regenerate Go code from proto/ (requires buf, protoc-gen-go, protoc-gen-connect-go)
	cd proto && $(BUF) lint && $(BUF) generate

proto-lint: ## Lint protobuf contracts
	cd proto && $(BUF) lint

proto-breaking: ## Check contracts for breaking changes against main
	cd proto && $(BUF) breaking --against '../.git#branch=main,subdir=proto'

proto-ts: ## Generate TypeScript client into frontend/src/gen (needs frontend deps)
	cd proto && $(BUF) generate --template buf.gen.ts.yaml

## ---------- Backend ----------------------------------------------------------
.PHONY: build test test-race test-integration lint fmt cover
build: ## Build orgcs and orgcs-edge into backend/bin
	cd $(BACKEND) && $(GO) build -ldflags "$(LDFLAGS)" -o bin/orgcs ./cmd/orgcs && \
		$(GO) build -ldflags "$(LDFLAGS)" -o bin/orgcs-edge ./cmd/orgcs-edge

test: ## Unit tests
	cd $(BACKEND) && $(GO) test ./...

test-race: ## Unit tests with the race detector
	cd $(BACKEND) && $(GO) test -race ./...

test-integration: .env certs ## End-to-end tests against real NATS + PostGIS (starts infra)
	$(COMPOSE) up -d --wait nats postgres seaweedfs
	url=$$(scripts/test-db.sh) && cd $(BACKEND) && set -a && source ../.env && set +a && \
		ORGCS_DATABASE_URL="$$url" $(GO) test -tags integration -count=1 -timeout 5m ./test/integration/...

lint: ## go vet + gofmt check
	cd $(BACKEND) && $(GO) vet ./... && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)

fmt: ## Format Go code
	cd $(BACKEND) && gofmt -w .

cover: ## Unit test coverage report
	cd $(BACKEND) && $(GO) test -coverprofile=coverage.out ./... && $(GO) tool cover -func=coverage.out | tail -1

## ---------- Local development (binaries on the host) --------------------------
.PHONY: infra run-backend run-backend-devauth run-sim
infra: .env certs ## Start infrastructure only (NATS, PostGIS, Keycloak, LiveKit, SeaweedFS)
	$(COMPOSE) up -d --wait nats postgres keycloak livekit seaweedfs

run-backend: .env build ## Run all services in one process (Keycloak auth)
	set -a && source .env && set +a && ORGCS_FLEET_SEED_FILE=deploy/seed/robots.json $(BACKEND)/bin/orgcs all

run-backend-devauth: .env build ## Same, accepting `Bearer dev:<user>` tokens (no Keycloak needed)
	set -a && source .env && set +a && ORGCS_AUTH_MODE=dev ORGCS_FLEET_SEED_FILE=deploy/seed/robots.json $(BACKEND)/bin/orgcs all

run-sim: build ## Run the simulated fleet against local NATS
	$(BACKEND)/bin/orgcs-edge sim --fleet deploy/seed/sim-fleet.json

## ---------- Full stack in Docker ---------------------------------------------
.PHONY: up down logs ps images smoke
up: .env certs ## Build and start everything (infra + services + simulator + observability)
	$(COMPOSE) $(PROFILE_FLAGS) up -d --build --wait
	@# Pick up regenerated deploy/nats/auth.conf and Caddy routes (bind mounts are not watched).
	@$(COMPOSE) exec -T nats kill -HUP 1; sleep 1; \
	  if $(COMPOSE) logs --since 10s nats 2>&1 | grep -q "Failed to reload server configuration"; then \
	    echo "NATS cannot hot-reload the auth callout change: restarting NATS"; $(COMPOSE) restart nats >/dev/null; fi
	@$(COMPOSE) --profile app restart gateway >/dev/null
	@if [[ " $(PROFILES) " == *" obs "* ]]; then $(MAKE) --no-print-directory db-monitor-role; fi

down: ## Stop everything (keeps volumes)
	$(COMPOSE) $(ALL_PROFILES) down

logs: ## Follow logs of all containers
	$(COMPOSE) $(ALL_PROFILES) logs -f --tail=100

ps: ## Show container status
	$(COMPOSE) $(ALL_PROFILES) ps

.PHONY: obs db-monitor-role
obs: .env ## Start only the observability stack (Grafana http://localhost:3001)
	$(COMPOSE) --profile obs up -d --wait prometheus grafana loki tempo alloy nats-exporter postgres-exporter
	$(MAKE) --no-print-directory db-monitor-role

db-monitor-role: ## Create/refresh the read-only Postgres role used by postgres-exporter (idempotent)
	$(COMPOSE) exec -T postgres bash /docker-entrypoint-initdb.d/10-monitor.sh

images: ## Build server and edge images
	docker build --target server -t orgcs/server:$(VERSION) --build-arg VERSION=$(VERSION) $(BACKEND)
	docker build --target edge -t orgcs/edge:$(VERSION) --build-arg VERSION=$(VERSION) $(BACKEND)

smoke: ## Smoke-test a running stack through the gateway (Keycloak login)
	scripts/smoke.sh http://localhost:8080

.PHONY: stress stress-cleanup
stress: .env ## Stress test a running stack (make up). Disables the per-IP rate limit for the run, restores it after
	ORGCS_RATE_LIMIT_RPS=0 ORGCS_RATE_LIMIT_MAX_INFLIGHT=0 $(COMPOSE) $(PROFILE_FLAGS) up -d --wait
	cd $(BACKEND) && set -a && source ../.env && set +a && $(GO) build -o bin/stress ./test/stress && \
		(bin/stress -robots $${ROBOTS:-300} -scenario fleet -hold >bin/stress-robots.log 2>&1 & echo $$! > bin/stress-robots.pid) && \
		for i in $$(seq 1 120); do grep -qE '^(PASS|FAIL) fleet' bin/stress-robots.log && break; sleep 1; done; \
		grep -E '^(===|PASS|FAIL|  )' bin/stress-robots.log; \
		if grep -q '^PASS fleet' bin/stress-robots.log; then \
		bin/stress -robots $${ROBOTS:-300} -streams $${STREAMS:-300} -workers $${WORKERS:-128} -duration $${DURATION:-45s} \
			-scenario streams,api,lease,mission,isolation,chaos 2>/dev/null; rc=$$?; else rc=1; fi; \
		kill $$(cat bin/stress-robots.pid) 2>/dev/null; \
		cd .. && $(COMPOSE) $(PROFILE_FLAGS) up -d --wait; exit $$rc

stress-cleanup: .env ## Remove the stress-* robots from the registry
	cd $(BACKEND) && $(GO) run ./test/stress -cleanup

.PHONY: prod-up prod-down prod-ps
PROD_COMPOSE := $(COMPOSE) -f deploy/compose/docker-compose.prod.yml
prod-up: certs ## Production: HTTPS, prod Keycloak, TLS-only NATS (needs scripts/gen-secrets.sh --production)
	@grep -q '^ORGCS_ENV=production' .env || { echo ".env is not a production env: run scripts/gen-secrets.sh --production ..."; exit 1; }
	@test -f deploy/keycloak/realm-orgcs.prod.json || { echo "missing deploy/keycloak/realm-orgcs.prod.json (scripts/gen-secrets.sh --production)"; exit 1; }
	$(PROD_COMPOSE) --profile app --profile obs up -d --build --wait
	$(MAKE) --no-print-directory db-monitor-role

prod-down: ## Production: stop (keeps volumes)
	$(PROD_COMPOSE) --profile app --profile obs down

prod-ps: ## Production: container status
	$(PROD_COMPOSE) --profile app --profile obs ps

.PHONY: tiles
tiles: ## Download the self-hosted basemap bundle into deploy/tiles/data (ADR-010)
	scripts/fetch-tiles.sh

.PHONY: certs certs-renew
certs: .env ## Create the private CA + NATS TLS certificate in deploy/certs (once; SANs from ORGCS_TLS_SANS)
	@set -a && source .env && set +a && scripts/gen-certs.sh

certs-renew: .env ## Re-issue the NATS certificate (keeps the CA), e.g. after changing ORGCS_TLS_SANS
	set -a && source .env && set +a && scripts/gen-certs.sh --force
	$(COMPOSE) restart nats

.PHONY: nats-users
nats-users: ## Regenerate per-robot NATS users (edit the robot list in the target)
	scripts/gen-nats-robots.sh ugv-001 ugv-002 usv-001 uav-001 quadruped-001 ugv-101

.PHONY: help
help:
	@awk 'BEGIN {FS = ":.*##"} /^## /{printf "\n\033[1m%s\033[0m\n", substr($$0,4)} /^[a-zA-Z_-]+:.*##/ {printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)
