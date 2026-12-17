# bowrain/Makefile
# =================
# Build, test, and lint targets for the Bowrain platform, plugin, and core modules.
# Modules: neokapi/bowrain/core (interface), neokapi/bowrain/plugin (kapi-bowrain plugin), neokapi/bowrain (server+app).
# Can be used standalone (cd bowrain && make test) or delegated from root.

# Node 22 requires --experimental-strip-types to load .ts config files
# (vite.config.ts) via native ESM in tools like vite-plus (vp check/lint).
export NODE_OPTIONS := --experimental-strip-types

# ── Shared Variables (inherit from root or compute standalone) ────────────────

ROOT_DIR    ?= $(shell cd .. && pwd)
VERSION     ?= $(shell git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo "dev")
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
# The commit time, so two builds of one commit carry the same date and the
# image layers after ARG BUILD_DATE are reused. Outside a git checkout, now.
BUILD_DATE  ?= $(shell TZ=UTC git show -s --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd HEAD 2>/dev/null || date -u +"%Y-%m-%dT%H:%M:%SZ")
VERSION_PKG ?= github.com/neokapi/neokapi/core/version
LDFLAGS     ?= -ldflags "-X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).BuildDate=$(BUILD_DATE)"

GO          := go
include $(ROOT_DIR)/scripts/lib/goflags.mk
GOTAGS      := -tags fts5
# macOS Homebrew ICU, resolved rather than pinned — see the root Makefile for
# why a hardcoded icu4c@NN breaks silently on the next ICU major bump.
ifeq ($(shell uname -s),Darwin)
ICU_PKGCONFIG := $(firstword $(wildcard /opt/homebrew/opt/icu4c/lib/pkgconfig /usr/local/opt/icu4c/lib/pkgconfig))
ifeq ($(ICU_PKGCONFIG),)
ICU_PKGCONFIG := $(shell ls -d /opt/homebrew/opt/icu4c@*/lib/pkgconfig /usr/local/opt/icu4c@*/lib/pkgconfig 2>/dev/null | sort -V | tail -1)
endif
ifneq ($(ICU_PKGCONFIG),)
export PKG_CONFIG_PATH := $(ICU_PKGCONFIG):$(PKG_CONFIG_PATH)
endif
endif
# Test binaries are linked without DWARF (-ldflags=-w): stack traces, panics
# and the race detector read the symbol table and pclntab, which stay, and a
# debugger builds its own binary (dlv test). DWARF is about a quarter of each
# test binary (bowrain/server: 143.6 MB with it, 108.5 MB without), and a
# `go test ./...` links every package's binary in the build work directory at
# once (1.34 GB at peak for the bowrain module). A target that passes its own
# -ldflags replaces this one.
# In CI, setup-go-modules names a directory in GO_ACTIONGRAPH_DIR, and every
# go test writes its action graph to a new file there.
# scripts/go-cache-hits.py reports from them how many package builds came
# from the build cache. The flag changes no cache key.
ifdef GO_ACTIONGRAPH_DIR
  _ACTIONGRAPH := -debug-actiongraph=$$(mktemp $(GO_ACTIONGRAPH_DIR)/actiongraph.XXXXXX)
endif
GOTEST      := $(GO) test $(GOTAGS) -ldflags=-w $(_ACTIONGRAPH)
GOBUILD     := $(GO) build $(GOTAGS)
GOVET       := $(GO) vet $(GOTAGS)
GOFMT       := gofmt
BIN_DIR     := $(ROOT_DIR)/bin
COVER_DIR   := $(ROOT_DIR)/coverage

FRONTEND_DIR := apps/bowrain/frontend
WEB_DIR      := apps/web
CTRL_DIR     := apps/ctrl
PULSE_DIR    := apps/pulse
KC_THEME_DIR := apps/keycloak-theme
EMAILS_DIR   := emails
CERT_DIR     := docker/traefik/certs
SERVER_PROTO_DIR := proto/v1

# Tools
GOLANGCI_LINT := $(shell which golangci-lint 2>/dev/null || { test -x "$$(go env GOPATH)/bin/golangci-lint" && echo "$$(go env GOPATH)/bin/golangci-lint"; })
PROTOC        := $(shell which protoc 2>/dev/null)
# The protoc release every committed *.pb.go header records. The proto targets
# refuse another, so a regeneration on any machine writes the same headers.
PROTOC_VERSION := 37.0
PROTOC_GEN_GO := $(shell which protoc-gen-go 2>/dev/null)

# ── CI auto-detection ────────────────────────────────────────────────────────
# Two CI profiles keyed off GITHUB_EVENT_NAME (see the root Makefile for the
# rationale). On pull_request we run FAST: no race, no -shuffle, no coverage
# (so Go's test cache serves unchanged packages) and -short — which skips the
# testcontainers-backed PostgreSQL suites (gated in testutil/pgtest). Push and
# the nightly schedule run the FULL suite, containers included.
ifdef CI
  _COVMODE := -covermode=atomic
  ifeq ($(GITHUB_EVENT_NAME),pull_request)
    _RACE    :=
    _SHUFFLE :=
    _SHORT   := -short
    _CI_FAST := 1
  else
    _RACE    := -race
    _SHUFFLE := -shuffle=on
    _SHORT   :=
    _CI_FAST :=
  endif
else
  _RACE    :=
  _SHUFFLE := -shuffle=on
  _COVMODE :=
  _SHORT   :=
  _CI_FAST :=
endif

# The per-package deadline. It is the SERVER package that sets it: on a CI
# runner that package needs about fifteen minutes, and it reached them.
#
# Measured rather than guessed, from the results of the run that first hit the
# wall: 677 top-level tests summing to 899.6s, the slowest of them 15s. Nothing
# hangs and nothing is pathological — every one of those tests stands a server
# up, which runs the whole migration set into a fresh schema, and 677 of those
# is simply what the suite now costs. The same package takes 231s on a
# developer laptop, so the runner is roughly four times slower and a deadline
# that fits locally says nothing about whether it fits there.
#
# Raised rather than trimmed because trimming the tests would not touch the
# cause: standing up a server is the cost, and the fix that would actually pay
# is migrating once per package and cloning the schema per test. Until that
# exists this has to be a deadline the suite can finish inside, or the lane
# fails on whichever pull request happens to add the test that crosses it.
GOTEST_BASE := $(GOTEST) $(_RACE) $(_SHUFFLE) -timeout 30m

# cov,<outfile>: coverage flags on the full gate; nothing in fast-PR mode
# (a -coverprofile flag would disable Go's test result cache).
ifdef _CI_FAST
  cov =
else
  cov = -coverprofile=$(1) $(_COVMODE)
endif

# Docker
DOCKER_IMAGE          := ghcr.io/neokapi/bowrain-server
DOCKER_WORKER_IMAGE   := ghcr.io/neokapi/bowrain-worker
DOCKER_WEB_IMAGE      := ghcr.io/neokapi/bowrain-web
DOCKER_KEYCLOAK_IMAGE := ghcr.io/neokapi/bowrain-keycloak
# The docker-push targets push $(VERSION), never latest.
include $(ROOT_DIR)/scripts/lib/refuse-latest-version.mk

.PHONY: all help i18n-catalogs \
        build-server build-worker build-kapi-bowrain-plugin build-bowrain build-headless install-kapi-bowrain-plugin \
        stripe-provision \
        ui-deps ui-build ui-check storybook storybook-dev storybook-build \
        frontend-deps frontend-dev frontend-build frontend-check build-ui \
        web-deps web-build web-check \
        ctrl-deps ctrl-dev ctrl-build ctrl-check \
        pulse-deps pulse-dev pulse-build pulse-check \
        email-deps email-build keycloak-theme keycloak-check \
        frontend-check-all \
        docker-server docker-web docker-keycloak docker-all \
        docker-push-server docker-push-web docker-push-keycloak docker-push \
        dev-deps dev-deps-down dev-server dev-worker dev-web dev-ctrl bowrain-dev certs \
        stack-up stack-up-web stack-up-e2e stack-up-disposable stack-up-shared stack-shared-down stack-down stack-logs stack-ps stack-build \
        test test-fast test-unit test-race test-verbose test-integration \
        test-platform test-bowrain-plugin test-bowrain test-e2e-bowrain test-e2e-cloud \
        test-images pull-test-images \
        cover fmt vet lint check proto deps deps-update clean

# ── General ──────────────────────────────────────────────────────────────────

all: help

help: ## Show bowrain targets
	@echo ""
	@echo "Bowrain targets (make -C bowrain <target>):"
	@awk '/^[a-zA-Z_-]+:.*## / { \
		match($$0, /## (.*)/); desc = substr($$0, RSTART+3); \
		match($$0, /^[a-zA-Z_-]+/); target = substr($$0, RSTART, RLENGTH); \
		printf "  \033[36m%-20s\033[0m %s\n", target, desc \
	}' $(MAKEFILE_LIST)
	@echo ""

# ── Build ────────────────────────────────────────────────────────────────────

# The framework's embedded gettext catalogs. Every binary and test here links
# core/i18n and host/i18n, whose `//go:embed catalogs/*.mo` resolves at compile
# time against build output the framework generates. Delegated so the recipe
# lives in one place — see the root Makefile's i18n-catalogs.
i18n-catalogs: ## Compile the framework's embedded MO catalogs
	@$(MAKE) --no-print-directory -C .. i18n-catalogs

build-server: i18n-catalogs ## Build the Bowrain REST server
	@mkdir -p $(BIN_DIR)
	$(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/bowrain-server ./cmd/bowrain-server

build-worker: i18n-catalogs ## Build the Bowrain worker
	@mkdir -p $(BIN_DIR)
	$(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/bowrain-worker ./cmd/bowrain-worker

# Operator tool, not shipped in any image. Idempotent: safe to re-run.
#   STRIPE_SECRET_KEY=sk_test_… make -C bowrain stripe-provision \
#     STRIPE_WEBHOOK_URL=https://app.bowrain.cloud/api/webhooks/stripe SSM_ENV=prod
stripe-provision: ## Create/confirm the Stripe products, prices, meter, and webhook
	$(GO) run ./cmd/stripe-provision \
		$(if $(STRIPE_WEBHOOK_URL),-webhook-url $(STRIPE_WEBHOOK_URL)) \
		$(if $(SSM_ENV),-env $(SSM_ENV))

build-kapi-bowrain-plugin: i18n-catalogs ## Build the kapi-bowrain plugin binary (manifest-driven)
	@mkdir -p $(BIN_DIR)
	cd plugin && $(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/kapi-bowrain ./cmd/kapi-bowrain

build-bowrain: frontend-build ## Build the Bowrain desktop app
	cd apps/bowrain && wails3 build -ldflags "-X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).BuildDate=$(BUILD_DATE)"

# One -tags flag, both tags. `go build -tags fts5 -tags server` does not union
# them — the second occurrence replaces the first, so $(GOBUILD)'s fts5 was
# silently dropped and the binary shipped without SQLite FTS5. Content memory
# and terms then fail at runtime with "no such function: fts5", which is the
# exact trap CONTRIBUTING.md warns about, and it would have met the first
# person to run the e2e suite against this binary (#1579).
build-headless: frontend-build ## Build headless desktop binary (server mode, no GUI deps)
	@mkdir -p $(BIN_DIR)
	cd apps/bowrain && $(GO) build -tags fts5,server $(LDFLAGS) -o $(BIN_DIR)/bowrain-headless .

install-kapi-bowrain-plugin: ## Install kapi-bowrain plugin binary to GOPATH/bin
	cd plugin && $(GO) install $(LDFLAGS) ./cmd/kapi-bowrain

# ── Frontend (Bowrain UI) ───────────────────────────────────────────────────

frontend-deps: ## Install frontend dependencies
	cd $(FRONTEND_DIR) && vp install

frontend-dev: ## Start frontend dev server
	@printf '\033]0;Bowrain Frontend\007'
	cd $(FRONTEND_DIR) && vp run dev

frontend-build: ui-build frontend-deps ## Build frontend for production
	cd $(FRONTEND_DIR) && vp run build

frontend-check: frontend-deps ## Lint, format-check, and typecheck Bowrain frontend
	cd $(FRONTEND_DIR) && vp check

build-ui: build-server frontend-build ## Build server + frontend

# ── Shared UI Package ──────────────────────────────────────────────────────

ui-deps: ## Install shared UI package dependencies
	cd packages/ui && vp install

ui-build: ui-deps ## Type-check shared UI (consumed from source; no emit)
	cd packages/ui && vp check --no-fmt --no-lint

ui-check: ui-deps ## Lint, format-check, and typecheck shared UI (stories included)
	cd packages/ui && vp check
	# Stories and the Storybook mock adapter are outside the workspace lint
	# ignore set that `vp check` reads; tsc over the package tsconfig is the
	# only thing that compiles them (#1801).
	cd packages/ui && vp run typecheck:stories

storybook: ui-deps email-deps ## Launch Storybook dev server (port 6006)
	@printf '\033]0;Storybook\007'
	cd storybook && vpx storybook dev -p 6006

storybook-dev: storybook ## Alias for storybook

storybook-build: ui-deps email-deps ## Build Storybook static site
	cd storybook && vpx storybook build -o storybook-static

# ── SaaS Web UI (bowrain-server) ───────────────────────────────────────────

web-deps: ## Install SaaS web UI dependencies
	cd $(WEB_DIR) && vp install

web-build: ui-build web-deps ## Build SaaS web UI for production
	@printf '{"version":"%s","commit":"%s","build_date":"%s","component":"web"}\n' "$(VERSION)" "$(COMMIT)" "$(BUILD_DATE)" > $(WEB_DIR)/public/version.json
	cd $(WEB_DIR) && vp run build

web-check: web-deps ## Lint, format-check, and typecheck SaaS web UI
	cd $(WEB_DIR) && vp check

# ── Control Plane (ctrl.bowrain.cloud) ───────────────────────────────────────

ctrl-deps: ## Install control plane dependencies
	cd $(CTRL_DIR) && vp install

ctrl-dev: ctrl-deps ## Start control plane dev server (port 3100)
	@printf '\033]0;Ctrl UI\007'
	cd $(CTRL_DIR) && \
	VITE_ADMIN_OIDC_ISSUER_URL=https://auth.bowrain.mymac/realms/bowrain-admin \
	vp run dev

ctrl-build: ui-build ctrl-deps ## Build control plane for production
	cd $(CTRL_DIR) && vp run build

ctrl-check: ctrl-deps ## Lint, format-check, and typecheck control plane
	cd $(CTRL_DIR) && vp check

# ── Pulse Dashboard (pulse.bowrain.cloud) ─────────────────────────────────

pulse-deps: ## Install Pulse dashboard dependencies
	cd $(PULSE_DIR) && vp install

pulse-dev: pulse-deps ## Start Pulse dev server (port 3200)
	@printf '\033]0;Pulse UI\007'
	cd $(PULSE_DIR) && vp run dev

pulse-build: ui-build pulse-deps ## Build Pulse dashboard for production
	cd $(PULSE_DIR) && vp run build

pulse-check: pulse-deps ## Lint, format-check, and typecheck Pulse dashboard
	cd $(PULSE_DIR) && vp check

# ── Email Templates (React Email -> HTML) ────────────────────────────────────

email-deps: ## Install React Email template dependencies
	cd $(EMAILS_DIR) && vp install

email-build: email-deps ## Pre-render React Email templates
	cd $(EMAILS_DIR) && vp run build

# ── Keycloak Theme ─────────────────────────────────────────────────────────

# keycloakify packages the theme with Maven. project.build.outputTimestamp
# makes the jar plugin write its entries in a fixed order with that time, so
# two builds of one commit give the same jar: the image build that copies it
# reuses its cached layers, and two builds' image scans compare equal. The
# time is the commit's (BUILD_DATE). MAVEN_ARGS keeps what the caller set.
keycloak-theme: ui-deps ## Build Keycloak login theme JAR
	cd $(KC_THEME_DIR) && MAVEN_ARGS="$${MAVEN_ARGS:+$$MAVEN_ARGS }-Dproject.build.outputTimestamp=$(BUILD_DATE)" vp run build-keycloak-theme

keycloak-check: ## Lint, format-check, and typecheck Keycloak theme
	cd $(KC_THEME_DIR) && vp check

# ── Frontend Checks (all) ────────────────────────────────────────────────

frontend-check-all: ui-check web-check ctrl-check pulse-check frontend-check keycloak-check ## Run checks across all frontend projects

# ── Docker ──────────────────────────────────────────────────────────────────

docker-server: ## Build server and worker images
	docker build -f docker/bowrain-server/Dockerfile --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(DOCKER_IMAGE):$(VERSION) -t $(DOCKER_IMAGE):latest $(ROOT_DIR)
	docker build -f docker/bowrain-worker/Dockerfile --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(DOCKER_WORKER_IMAGE):$(VERSION) -t $(DOCKER_WORKER_IMAGE):latest $(ROOT_DIR)

docker-web: ## Build web UI image
	docker build -f docker/bowrain-web/Dockerfile --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(DOCKER_WEB_IMAGE):$(VERSION) -t $(DOCKER_WEB_IMAGE):latest $(ROOT_DIR)

docker-keycloak: ## Build keycloak image
	docker build -f docker/keycloak/Dockerfile -t $(DOCKER_KEYCLOAK_IMAGE):$(VERSION) -t $(DOCKER_KEYCLOAK_IMAGE):latest $(ROOT_DIR)

docker-all: docker-server docker-web docker-keycloak ## Build all Docker images

docker-push-server: ## Push server and worker images
	docker push $(DOCKER_IMAGE):$(VERSION)
	docker push $(DOCKER_WORKER_IMAGE):$(VERSION)

docker-push-web: ## Push web UI image
	docker push $(DOCKER_WEB_IMAGE):$(VERSION)

docker-push-keycloak: ## Push keycloak image
	docker push $(DOCKER_KEYCLOAK_IMAGE):$(VERSION)

docker-push: docker-push-server docker-push-web docker-push-keycloak ## Push all Docker images

# ── Dev Environment ──────────────────────────────────────────────────────────

dev-deps: ## Start dev dependencies (Traefik + Keycloak + Mailpit) in Docker
	@printf '\033]0;Dev Dependencies\007'
	docker compose -f $(ROOT_DIR)/compose.yaml up -d --wait

dev-deps-down: ## Stop dev dependencies
	docker compose -f $(ROOT_DIR)/compose.yaml down -v

bowrain-dev: ## Launch Bowrain desktop app in dev mode (hot reload)
	@printf '\033]0;Bowrain Desktop\007'
	cd apps/bowrain && wails3 dev

certs: ## Generate mkcert TLS certificates for *.bowrain.mymac
	@mkdir -p $(CERT_DIR)
	mkcert -cert-file $(CERT_DIR)/wildcard.pem -key-file $(CERT_DIR)/wildcard-key.pem \
		"*.bowrain.mymac" "bowrain.mymac"

dev-server: ## Run bowrain-server locally (no UI build; use dev-web for HMR)
	@printf '\033]0;Bowrain Server\007'
	@mkdir -p $(BIN_DIR)
	$(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/bowrain-server ./cmd/bowrain-server
	BOWRAIN_JWT_SECRET=dev-secret-change-in-production \
	BOWRAIN_OIDC_ISSUER_URL=https://auth.bowrain.mymac/realms/bowrain \
	BOWRAIN_OIDC_CLIENT_ID=bowrain \
	BOWRAIN_OIDC_CLIENT_SECRET=bowrain-secret \
	BOWRAIN_SMTP_HOST=localhost:1025 \
	BOWRAIN_SMTP_FROM=noreply@bowrain.cloud \
	BOWRAIN_DATABASE_URL=postgres://bowrain:bowrain@localhost:5432/bowrain_test?sslmode=disable \
	BOWRAIN_REDIS_URL=redis://localhost:6379 \
	BOWRAIN_EVENT_BACKEND=redis \
	BOWRAIN_QUEUE_BACKEND=sqs \
	SQS_ENDPOINT=http://localhost:9324 \
	AWS_REGION=us-east-1 \
	AWS_ACCESS_KEY_ID=test \
	AWS_SECRET_ACCESS_KEY=test \
	BLOB_STORAGE_LOCAL_DIR=/tmp/bowrain-blobs \
	BOWRAIN_ADMIN_OIDC_ISSUER_URL=https://auth.bowrain.mymac/realms/bowrain-admin \
	BOWRAIN_ADMIN_OIDC_CLIENT_ID=bowrain-admin \
	$(BIN_DIR)/bowrain-server

dev-worker: ## Run bowrain-worker locally (processes sync push + translation jobs)
	@printf '\033]0;Bowrain Worker\007'
	@mkdir -p $(BIN_DIR)
	$(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/bowrain-worker ./cmd/bowrain-worker
	BOWRAIN_DATABASE_URL=postgres://bowrain:bowrain@localhost:5432/bowrain_test?sslmode=disable \
	BOWRAIN_REDIS_URL=redis://localhost:6379 \
	BOWRAIN_EVENT_BACKEND=redis \
	BOWRAIN_QUEUE_BACKEND=sqs \
	SQS_ENDPOINT=http://localhost:9324 \
	AWS_REGION=us-east-1 \
	AWS_ACCESS_KEY_ID=test \
	AWS_SECRET_ACCESS_KEY=test \
	LOCAL_BLOB_DIR=/tmp/bowrain-blobs \
	$(BIN_DIR)/bowrain-worker

dev-web: ## Run web UI dev server with HMR (proxy -> localhost:8080)
	@printf '\033]0;Web UI\007'
	cd apps/web && vp run dev

dev-ctrl: ctrl-deps ## Run control plane dev server with HMR (proxy -> localhost:8080)
	@printf '\033]0;Ctrl UI\007'
	cd $(CTRL_DIR) && \
	VITE_ADMIN_OIDC_ISSUER_URL=https://auth.bowrain.mymac/realms/bowrain-admin \
	vp run dev

# ── Full Local Stack (everything in Docker) ──────────────────────────────────
# Unlike dev-deps (deps only; server/web on the host), the stack-* targets run
# the entire platform — server + async worker + backing services — in Docker on
# plain-HTTP localhost. See compose.full.yaml. Set GEMINI_API_KEY etc. in
# bowrain/.env (cp .env.example .env) for real translations; otherwise the
# worker uses the offline "demo" provider so push → translate → pull still works.
#
# The host ports come from STACK_*_PORT variables (see compose.full.yaml). To
# run a second stack beside another, give it its own project name and ports:
#   COMPOSE_PROJECT_NAME=bowrain-two STACK_SERVER_PORT=18080 ... make stack-up

COMPOSE_FULL := docker compose -f compose.full.yaml

stack-up: ## Build + start the full local stack (server+worker+deps) in Docker
	$(COMPOSE_FULL) up -d --build --wait
	@echo "Bowrain server:  http://localhost:$${STACK_SERVER_PORT:-8080}  (health: /api/v1/health)"
	@echo "Keycloak:        http://localhost:$${STACK_KEYCLOAK_PORT:-8180}  (admin/admin)"
	@echo "Mailpit:         http://localhost:$${STACK_MAILPIT_PORT:-8025}"

stack-up-web: ## Full local stack including the web UI (served at the server port, 8080 by default)
	$(COMPOSE_FULL) --profile web up -d --build --wait

COMPOSE_E2E := docker compose -f compose.full.yaml -f compose.e2e.yaml
E2E_USERNAME ?= e2e-reviewer@example.com
E2E_PASSWORD ?= e2e-password

# The e2e stack includes the web UI: the server suite reads the page at / and
# follows the device sign-in to a page the web app serves, as CI's stack does.
stack-up-e2e: ## stack-up-web, then password sign-in and a test user on the bowrain realm (e2e runs only)
	$(COMPOSE_E2E) --profile web up -d --build --wait
	E2E_USERNAME='$(E2E_USERNAME)' E2E_PASSWORD='$(E2E_PASSWORD)' $(COMPOSE_E2E) run --rm --build keycloak-e2e
	@echo "Test user:       $(E2E_USERNAME) / $(E2E_PASSWORD)  (password sign-in on the bowrain realm)"
	@echo "Restore passkey-only sign-in with: make -C bowrain stack-down stack-up"

# The e2e stack marked disposable, the only local stack the e2e suites run
# against (compose.disposable.yaml). Use a project name of its own, so it never
# replaces a stack someone else is using.
COMPOSE_DISPOSABLE := $(COMPOSE_E2E) -f compose.disposable.yaml

stack-up-disposable: ## stack-up-e2e, marked as a disposable test stack the e2e suites may empty
	$(COMPOSE_DISPOSABLE) --profile web up -d --build --wait
	E2E_USERNAME='$(E2E_USERNAME)' E2E_PASSWORD='$(E2E_PASSWORD)' $(COMPOSE_DISPOSABLE) run --rm --build keycloak-e2e
	@echo "Disposable stack: the e2e suites delete every project in the workspace they use."

COMPOSE_SHARED := docker compose -f compose.yaml -f compose.override.yaml -f compose.app.yaml

stack-up-shared: ## Full Docker app sharing the local-dev deps + Traefik (https://bowrain.mymac)
	$(COMPOSE_SHARED) up -d --build --wait
	@echo "Web app + API:  https://bowrain.mymac   (containerized server, via the shared Traefik)"
	@echo "Keycloak:       https://auth.bowrain.mymac  (admin/admin)"
	@echo "Mailpit:        https://mail.bowrain.mymac"
	@echo "(needs the *.bowrain.mymac host setup: dnsmasq + mkcert + 'make certs')"

stack-shared-down: ## Stop the shared full-Docker app + deps and remove volumes
	$(COMPOSE_SHARED) down -v

stack-build: ## (Re)build the local-stack server + worker images
	$(COMPOSE_FULL) build bowrain-server bowrain-worker

stack-ps: ## Show full local stack service status
	$(COMPOSE_FULL) ps

stack-logs: ## Tail logs for the full local stack
	$(COMPOSE_FULL) logs -f --tail=100

stack-down: ## Stop the full local stack and remove its volumes
	$(COMPOSE_FULL) down -v

test-e2e-bowrain: ## Run Bowrain server end-to-end tests (requires Docker)
	bash e2e/server/run.sh

test-e2e-cloud: ## Run cloud e2e tests against a live server (set BOWRAIN_URL)
	bash e2e/cloud/run.sh

# ── Connector maturity ───────────────────────────────────────────────────────
# The connector half of the content maturity report. The probes run the
# connector operation tests, and the dataset is served by the Bowrain docs
# site. See docs/internals/content-maturity.md.

CONNECTOR_MATURITY := node bowrain/scripts/connector-maturity/connector-maturity.mjs

.PHONY: test-connector-maturity check-connector-maturity refresh-connector-maturity
test-connector-maturity: ## Test the connector maturity tooling
	cd $(ROOT_DIR) && node --test bowrain/scripts/connector-maturity/*.test.mjs

check-connector-maturity: i18n-catalogs test-connector-maturity ## Probe the connectors and check the published connector report
	cd $(ROOT_DIR) && $(CONNECTOR_MATURITY) --check $${MATURITY_HISTORY_BASE:+--history-base "$$MATURITY_HISTORY_BASE"}

refresh-connector-maturity: i18n-catalogs test-connector-maturity ## Probe the connectors and record a dated observation
	cd $(ROOT_DIR) && $(CONNECTOR_MATURITY) --write $${MATURITY_DATE:+--date "$$MATURITY_DATE"}

# ── Test ─────────────────────────────────────────────────────────────────────

test: i18n-catalogs ## Run all platform tests
	cd core && $(GOTEST_BASE) ./... -count=1
	cd plugin && $(GOTEST_BASE) ./... -count=1
	$(GOTEST_BASE) ./... -count=1

test-fast: i18n-catalogs ## Run all platform tests with caching
	cd core && $(GOTEST_BASE) ./...
	cd plugin && $(GOTEST_BASE) ./...
	$(GOTEST_BASE) ./...

test-unit: i18n-catalogs ## Run platform unit tests only
	cd core && $(GOTEST_BASE) ./... -count=1 -short
	cd plugin && $(GOTEST_BASE) ./... -count=1 -short
	$(GOTEST_BASE) ./... -count=1 -short

test-race: i18n-catalogs ## Run platform tests with race detector
	cd core && $(GOTEST) -race -shuffle=on ./... -count=1
	cd plugin && $(GOTEST) -race -shuffle=on ./... -count=1
	$(GOTEST) -race -shuffle=on ./... -count=1

test-verbose: i18n-catalogs ## Run platform tests with verbose output
	cd core && $(GOTEST_BASE) ./... -count=1 -v
	cd plugin && $(GOTEST_BASE) ./... -count=1 -v
	$(GOTEST_BASE) ./... -count=1 -v

test-integration: ## Run the platform's //go:build integration lane (Postgres-backed cross-store suites)
	@bash ../scripts/test-integration.sh $(_RACE) $(_SHUFFLE)

test-platform: i18n-catalogs ## Run platform core module tests only
	@mkdir -p $(COVER_DIR)
ifdef CI
	cd core && $(GOTEST_BASE) $(call cov,$(COVER_DIR)/platform.out) $(_SHORT) -json ./... > ../test-results-platform.json
else
	cd core && $(GOTEST_BASE) ./... -count=1
endif

test-bowrain-plugin: i18n-catalogs ## Run bowrain plugin tests (bowrain/plugin, separate go.mod)
	@mkdir -p $(COVER_DIR)
ifdef CI
	cd plugin && $(GOTEST_BASE) $(call cov,$(COVER_DIR)/bowrain-plugin.out) $(_SHORT) -json ./... > ../test-results-bowrain-plugin.json
else
	cd plugin && $(GOTEST_BASE) ./... -count=1
endif

# ── Container images the suites start ────────────────────────────────────────
# testutil/testimage is the list, so a test and the fetch that warms the cache
# for it can never name different images. Fetching them under a step of their
# own means a registry that refuses the pull fails there, by name, instead of
# inside whichever test reached for its image first.
test-images: ## Print the container images the bowrain suites start
	@$(GO) run ./testutil/testimage/list

pull-test-images: ## Fetch those images so no test pulls one mid-run
	@images="$$($(GO) run ./testutil/testimage/list)" || exit $$?; \
	printf '%s\n' "$$images" | while read -r img; do \
		echo "docker pull $$img"; \
		docker pull --quiet "$$img" >/dev/null || exit 1; \
	done

# SHARD splits the CI run. The server package holds the largest share of this
# target's time and Go runs one package's tests one after another, so a pull
# request runs it as shards side by side: SHARD=i/n runs one share of the
# server package's tests (scripts/go-test-shard.sh), SHARD=rest runs every
# other package, and the default runs everything in one go, with coverage, as a
# push to main does.
SHARD ?= all
SERVER_PACKAGE := github.com/neokapi/neokapi/bowrain/server

test-bowrain: i18n-catalogs ## Run bowrain module tests only
	@mkdir -p $(COVER_DIR)
ifdef CI
ifeq ($(SHARD),all)
	packages="$$($(GO) list ./...)" && \
		packages="$$(printf '%s\n' "$$packages" | grep -v '/apps/bowrain')" && \
		$(GOTEST_BASE) $(call cov,$(COVER_DIR)/bowrain.out) $(_SHORT) -json $$packages > ../test-results-bowrain.json
else ifeq ($(SHARD),rest)
	packages="$$($(GO) list ./...)" && \
		packages="$$(printf '%s\n' "$$packages" | grep -v '/apps/bowrain' | grep -vx '$(SERVER_PACKAGE)')" && \
		$(GOTEST_BASE) $(_SHORT) -json $$packages > ../test-results-bowrain.json
else
	flags="$$(../scripts/go-test-shard.sh server $(SHARD))" && \
		$(GOTEST_BASE) $(_SHORT) -json $$flags ./server > ../test-results-bowrain.json
endif
else
	$(GOTEST_BASE) ./... -count=1
endif

# ── Coverage ─────────────────────────────────────────────────────────────────

cover: i18n-catalogs ## Run platform tests with coverage
	@mkdir -p $(COVER_DIR)
	cd core && $(GOTEST_BASE) -coverprofile=$(COVER_DIR)/platform.out $(_COVMODE) ./... -count=1
	cd plugin && $(GOTEST_BASE) -coverprofile=$(COVER_DIR)/bowrain-plugin.out $(_COVMODE) ./... -count=1
	$(GOTEST_BASE) -coverprofile=$(COVER_DIR)/bowrain.out $(_COVMODE) ./... -count=1

# ── Code Quality ─────────────────────────────────────────────────────────────

# NOTE: a FIXER, not a check — it rewrites files and exits 0, so `make check`
# below can pass while leaving the fix as an unstaged edit that never reaches
# your commit. That is how nine files in this module drifted. The check is
# `make -C .. check-gofmt` (scripts/check-gofmt.sh), which CI gates on.
fmt: ## Format Go source files
	$(GOFMT) -w -s .

# scripts/tagmatrix runs the analyzer once per build configuration, so the
# integration, e2e and other build-tagged files are analyzed too. It runs from
# the repository root, where go.work is. TAGMATRIX_CONFIG narrows it to some
# configurations; the lint-platform CI job runs the host one.
GO_LINT_BOWRAIN := bowrain/core bowrain/plugin bowrain
TAGMATRIX       := $(GO) run ./scripts/tagmatrix $(if $(TAGMATRIX_CONFIG),-config $(TAGMATRIX_CONFIG))

vet: i18n-catalogs ## Run go vet
	cd $(ROOT_DIR) && $(TAGMATRIX) -tool vet $(GO_LINT_BOWRAIN)

lint: i18n-catalogs ## Run golangci-lint
ifdef GOLANGCI_LINT
	cd $(ROOT_DIR) && PATH="$(dir $(GOLANGCI_LINT)):$$PATH" $(TAGMATRIX) -tool lint $(GO_LINT_BOWRAIN)
else
	@echo "golangci-lint not installed. Run 'make tools' to install."
endif

check: fmt vet lint ## Run all code quality checks

# ── Protobuf ─────────────────────────────────────────────────────────────────

proto: ## Generate Go code from the server protobuf definitions
ifndef PROTOC
	$(error "protoc not found. Install Protocol Buffers compiler.")
endif
ifndef PROTOC_GEN_GO
	$(error "protoc-gen-go not found. Run 'make tools' to install.")
endif
	@have="$$(protoc --version | awk '{print $$2}')"; [ "$$have" = "$(PROTOC_VERSION)" ] || { echo "protoc $$have found; the committed bindings are generated with protoc $(PROTOC_VERSION). Install that release (github.com/protocolbuffers/protobuf/releases/tag/v$(PROTOC_VERSION)), or raise the pin with scripts/check-tool-versions.py."; exit 1; }
	protoc --go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		$(SERVER_PROTO_DIR)/*.proto
	# The function runner's wire imports the framework's content and function
	# schemas, so the repository root is on the import path.
	protoc -I . -I .. --go_out=. --go_opt=paths=source_relative \
		proto/functionrunner/v1/*.proto
	# The sync wire is a framework schema (core/proto/sync/v1), generated by the
	# root Makefile's `_fw-proto` alongside the content model it embeds.

# ── Dependencies ─────────────────────────────────────────────────────────────

deps: ## Download and tidy platform dependencies
	cd core && $(GO) mod download && $(GO) mod tidy
	cd plugin && $(GO) mod download && $(GO) mod tidy
	$(GO) mod download && $(GO) mod tidy

deps-update: ## Update platform dependencies
	cd core && $(GO) get -u ./... && $(GO) mod tidy
	cd plugin && $(GO) get -u ./... && $(GO) mod tidy
	$(GO) get -u ./... && $(GO) mod tidy

# ── Clean ────────────────────────────────────────────────────────────────────

clean: ## Clean platform build artifacts
	rm -rf packages/ui/storybook-static
	rm -rf packages/ui/node_modules
	rm -rf $(FRONTEND_DIR)/dist
	rm -rf $(FRONTEND_DIR)/node_modules
	rm -rf $(WEB_DIR)/dist
	rm -rf $(WEB_DIR)/node_modules
	rm -rf $(CTRL_DIR)/dist
	rm -rf $(CTRL_DIR)/node_modules
	rm -rf $(KC_THEME_DIR)/dist_keycloak
	rm -rf $(KC_THEME_DIR)/node_modules
	$(GO) clean -cache -testcache
