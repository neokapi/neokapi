# neokapi Makefile
# ================
# Framework targets run directly from this root directory.
# Bowrain targets forward to bowrain/Makefile.
#
# Module-specific targets live in:
#   make help              (this file)
#   make -C bowrain help   (bowrain sub-Makefile)
#
# CI mode: GitHub Actions sets CI=true automatically. When CI is set,
# per-module test targets add -race, -coverprofile, -covermode=atomic,
# and -json output. Use `make ci-test-<module>` locally to reproduce.

.DEFAULT_GOAL := help

# ── Shared Variables (exported to sub-makes) ──────────────────────────────────

export ROOT_DIR    := $(shell pwd)
# --match 'v[0-9]*': release tags share the tag namespace with per-package tags
# (contract-types-v0.1.0, sat-v1.0.2, vision-models-v1). Unfiltered, git describe
# reports whichever of those is nearest to HEAD as the CLI's own version.
export VERSION     ?= $(shell git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo "dev")
export COMMIT      := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
export BUILD_DATE  := $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
export VERSION_PKG := github.com/neokapi/neokapi/core/version
# Usage data, sent only after a person says yes: a build with a PostHog project
# key can send it, and a build without one never does. release.yml sets the key
# in its own ldflags. For a make build, set KAPI_POSTHOG_KEY, and
# KAPI_POSTHOG_ENDPOINT for another address than telemetry.DefaultEndpoint, such
# as a local server in a test.
export TELEMETRY_PKG := github.com/neokapi/neokapi/host/telemetry
LDFLAGS_X := -X $(VERSION_PKG).Version=$(VERSION) -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).BuildDate=$(BUILD_DATE)
ifneq ($(strip $(KAPI_POSTHOG_KEY)),)
LDFLAGS_X += -X $(TELEMETRY_PKG).apiKey=$(KAPI_POSTHOG_KEY)
ifneq ($(strip $(KAPI_POSTHOG_ENDPOINT)),)
LDFLAGS_X += -X $(TELEMETRY_PKG).endpoint=$(KAPI_POSTHOG_ENDPOINT)
endif
endif
export LDFLAGS     := -ldflags "$(LDFLAGS_X)"

GO := go
include scripts/lib/goflags.mk
# FTS5 build tag is required by mattn/go-sqlite3 to enable FTS5 full-text
# search. Without it, content memory and terms migrations fail at runtime.
#
# ICU requirement: The FTS5 ICU tokenizer requires ICU development libraries.
#   Linux:  sudo apt-get install libicu-dev pkg-config
#   macOS:  brew bundle   (see Brewfile; this Makefile finds the keg itself)
# `make doctor` reports what is missing.
GOTAG_LIST := fts5
GOTAGS  := -tags "$(GOTAG_LIST)"

# macOS Homebrew ICU: expose the keg to pkg-config if it is not already there.
#
# Resolved, never hardcoded. icu4c is keg-only and version-pinned (icu4c@76,
# @78, …), so its path moves on every ICU major bump — a pinned icu4c@NN keeps
# working on the machine that wrote it and breaks every cgo build on the next
# one, with a bare "[build failed]" and no mention of ICU. Prefer Homebrew's
# unversioned alias, which tracks the current keg; fall back to the newest
# versioned keg installed. Both Apple Silicon and Intel prefixes are searched.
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
GOTEST  := $(GO) test $(GOTAGS) -ldflags=-w $(_ACTIONGRAPH)
GOBUILD := $(GO) build $(GOTAGS)
GOVET   := $(GO) vet $(GOTAGS)
GOFMT   := gofmt
BIN_DIR := $(ROOT_DIR)/bin
COVER_DIR := coverage

# ── Workspace layout (no absolute home paths, ever) ──────────────────────────
# Some targets reach outside this repo: sibling repos in the multi-repo
# workspace (okapi-bridge, registry, …) and unrelated reference checkouts (the
# upstream Okapi Framework Java tree, the DocLang spec). Those locations are
# per-developer, so they are named by environment variable with a
# repo-relative default — never by an absolute home path. A fresh clone in the
# conventional layout needs no environment at all; anything else sets the one
# variable it needs.
#
# Conventional layout the defaults assume:
#
#   <checkouts>/                      $(NEOKAPI_CHECKOUTS_DIR)
#   ├── neokapi/                      $(NEOKAPI_WORKSPACE_DIR)
#   │   ├── neokapi/                  this repo ($(ROOT_DIR))
#   │   ├── okapi-bridge/
#   │   └── registry/ …
#   ├── okapi/Okapi/                  $(NEOKAPI_OKAPI_DIR)
#   └── doclang-project/doclang/      $(NEOKAPI_DOCLANG_DIR)
#
# `make check-abs-paths` (part of `make lint`) keeps absolute home paths from
# creeping back in. See docs/internals/workspace-paths.md.
#
# The workspace is the parent of the MAIN checkout, not of $(CURDIR): in a
# linked git worktree (.claude/worktrees/<name>/) $(CURDIR)/.. is
# .claude/worktrees. git's common dir points at the main checkout's .git in
# both cases, so derive from that and fall back to $(CURDIR)/.. outside git
# (e.g. a source tarball).
_NEOKAPI_GIT_COMMON := $(shell git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)
ifeq ($(strip $(_NEOKAPI_GIT_COMMON)),)
NEOKAPI_WORKSPACE_DIR ?= $(abspath $(CURDIR)/..)
else
NEOKAPI_WORKSPACE_DIR ?= $(abspath $(dir $(_NEOKAPI_GIT_COMMON))..)
endif
NEOKAPI_CHECKOUTS_DIR ?= $(abspath $(NEOKAPI_WORKSPACE_DIR)/..)
NEOKAPI_OKAPI_DIR     ?= $(NEOKAPI_CHECKOUTS_DIR)/okapi/Okapi
NEOKAPI_DOCLANG_DIR   ?= $(NEOKAPI_CHECKOUTS_DIR)/doclang-project/doclang
export NEOKAPI_WORKSPACE_DIR NEOKAPI_CHECKOUTS_DIR NEOKAPI_OKAPI_DIR NEOKAPI_DOCLANG_DIR

# OKAPI_REPO remains available for CI and local overrides. Define it before
# immediately expanded variables such as TIKAL_JAR_GLOB use it.
OKAPI_REPO ?= $(NEOKAPI_OKAPI_DIR)
export OKAPI_REPO

# ── kapi dogfood isolation ────────────────────────────────────────────────
# This repo dogfoods kapi: a *.kapi recipe sits at the repo root, which kapi
# auto-discovers via a git-style upward walk from any in-repo cwd. Every
# in-repo kapi invocation that is NOT the dogfood workflow itself must opt out
# of that discovery (KAPI_NO_PROJECT) and point kapi at a throwaway
# config/data/cache home, so it can never read the developer's ~/.config/kapi,
# their user-installed plugins, or silently bind to the dogfood recipe.
# KAPI_PLUGINS_DIR_ONLY also excludes the *system* plugin roots (Homebrew,
# /usr/share) — XDG_DATA_HOME only isolates the user root — so an in-repo kapi
# discovers no globally-installed plugins at all.
# KAPI_DATA_DIR is the data root outright, and it WINS over XDG_DATA_HOME: it is
# where the workspace holding every project's terms, voice profiles, content
# memory and recorded decisions lives, so an in-repo kapi that left it alone
# would act on the developer's own context whenever they have it exported.
# KAPI_SERVER_CONFIG_DIR names the place of the server sign-in (auth.json), and
# it wins over KAPI_CONFIG_DIR, so a developer's exported value would otherwise
# stay in force. KAPI_SERVER_TOKEN and KAPI_SERVER_URL are set empty for the
# same reason: an exported token signs in before any file is read.
# KAPI_PARSE_CACHE_DIR is set empty, so the parse cache stays in each checkout's
# own state rather than in a directory a developer exported.
# KAPI_NO_PROGRESS hides progress lines, so a target that compares or keeps
# kapi's stderr does not depend on how long the command took.
# Prefix in-repo kapi calls with $(KAPI_ISO_ENV). See CLAUDE.md "Dogfooding".
KAPI_ISO_DIR := $(CURDIR)/.kapi-iso
KAPI_ISO_ENV := KAPI_NO_PROJECT=1 KAPI_NO_PROGRESS=1 KAPI_TELEMETRY=0 KAPI_PLUGINS_DIR_ONLY=1 KAPI_PARSE_CACHE_DIR= KAPI_CONFIG_DIR=$(KAPI_ISO_DIR)/config KAPI_SERVER_CONFIG_DIR=$(KAPI_ISO_DIR)/config/kapi-server KAPI_SERVER_TOKEN= KAPI_SERVER_URL= KAPI_DATA_DIR=$(KAPI_ISO_DIR)/data/kapi XDG_DATA_HOME=$(KAPI_ISO_DIR)/data XDG_CACHE_HOME=$(KAPI_ISO_DIR)/cache KAPI_PLUGINS_DIR=$(KAPI_ISO_DIR)/plugins

# The build-derived tier (l10n-pseudo) runs in a data root of its own, which
# import-dogfood-context never fills. With the imported context, the terms it
# marks do-not-translate would stay unpseudo'd in the recipe-bound passes, and
# a local `make l10n-build` would write other bytes than CI's, whose data root
# holds no context. The later assignments win over $(KAPI_ISO_ENV)'s.
KAPI_BUILD_ISO_ENV := $(KAPI_ISO_ENV) KAPI_DATA_DIR=$(KAPI_ISO_DIR)/build-data/kapi XDG_DATA_HOME=$(KAPI_ISO_DIR)/build-data

GOLANGCI_LINT := $(shell which golangci-lint 2>/dev/null || { test -x "$$(go env GOPATH)/bin/golangci-lint" && echo "$$(go env GOPATH)/bin/golangci-lint"; })
PROTOC        := $(shell which protoc 2>/dev/null)
# The protoc release every committed *.pb.go header records. The proto targets
# refuse another, so a regeneration on any machine writes the same headers.
PROTOC_VERSION := 37.1
PROTOC_GEN_GO := $(shell which protoc-gen-go 2>/dev/null)

# ── CI auto-detection ────────────────────────────────────────────────────────
# GitHub Actions sets CI=true and GITHUB_EVENT_NAME=<event>. We run two CI
# profiles, keyed off the event, to keep PR feedback fast without weakening the
# main gate:
#
#   • pull_request  → FAST: no race detector, no -shuffle, no coverage. Dropping
#     -shuffle/-coverprofile lets Go's per-package test cache serve unchanged
#     packages (both flags otherwise force a re-run), and dropping -race removes
#     a 2–3× compile+run multiplier. JUnit -json output is kept (it caches).
#   • push / schedule → FULL: -race, -shuffle, coverage — the canonical record.
#     Every commit merged to main and the nightly run still get the full gate.
#
# Locally (no CI) we keep -shuffle but no race/coverage, as before.

ifdef CI
  _COVMODE := -covermode=atomic
  ifeq ($(GITHUB_EVENT_NAME),pull_request)
    _RACE    :=
    _SHUFFLE :=
    _CI_FAST := 1
  else
    _RACE    := -race
    _SHUFFLE := -shuffle=on
    _CI_FAST :=
  endif
else
  _RACE    :=
  _SHUFFLE := -shuffle=on
  _COVMODE :=
  _CI_FAST :=
endif

# Base test command: shuffles outside fast-PR mode, adds race on push/nightly.
GOTEST_BASE := $(GOTEST) $(_RACE) $(_SHUFFLE)

# cov,<outfile>: expands to coverage flags on the full gate, and to nothing in
# fast-PR mode (a -coverprofile flag would disable Go's test result cache).
ifdef _CI_FAST
  cov =
else
  cov = -coverprofile=$(1) $(_COVMODE)
endif

# ── Forwarded targets ───────────────────────────────────────────────────────
# Targets listed here run at root (framework) then forward to bowrain/Makefile.

BOTH_TARGETS := proto deps deps-update

$(BOTH_TARGETS):
	@$(MAKE) --no-print-directory _fw-$@
	@$(MAKE) -C bowrain $@

# ── Aggregate targets (framework + bowrain) ─────────────────────────────────

test: ## Run all tests (framework + bowrain)
	@$(MAKE) --no-print-directory _fw-test
	@$(MAKE) -C bowrain test

test-fast: ## Run all tests with caching
	@$(MAKE) --no-print-directory _fw-test-fast
	@$(MAKE) -C bowrain test-fast

test-unit: ## Run unit tests only (-short)
	@$(MAKE) --no-print-directory _fw-test-unit
	@$(MAKE) -C bowrain test-unit

test-race: ## Run tests with race detector
	@$(MAKE) --no-print-directory _fw-test-race
	@$(MAKE) -C bowrain test-race

# PR CI rider: the fast PR profile drops -race (see the CI auto-detection block
# above), and main is unprotected — so a race introduced in a PR could merge
# green. This target races only the packages the PR actually changed (capped;
# see the script header for the fallback rules), keeping the signal cheap while
# push/nightly still run the full race gate. BASE_SHA/HEAD_SHA default to
# origin/main...HEAD for local use.
test-race-changed: i18n-catalogs ## Race-test only the Go packages changed vs BASE_SHA (PR CI)
	@bash scripts/test-race-changed.sh

test-verbose: ## Run tests with verbose output
	@$(MAKE) --no-print-directory _fw-test-verbose
	@$(MAKE) -C bowrain test-verbose

# The fuzz targets, each for FUZZTIME. The nightly fuzz.yml runs the same
# script, split by SHARD. The tags are $(GOTAGS)'s, spelled as the list the
# script hands to its own single -tags flag (GOTAG_LIST).
FUZZTIME ?= 30s
fuzz: i18n-catalogs ## Run every Go fuzz target (FUZZTIME=30s, PKG=core/formats/json, SHARD=1/4)
	@./scripts/go-fuzz.sh --fuzztime $(FUZZTIME) --tags $(GOTAG_LIST) $(if $(PKG),--package $(PKG)) $(if $(filter-out all,$(SHARD)),--shard $(SHARD))

test-integration: ## Run the //go:build integration lane (Postgres-backed cross-store suites; needs Docker or BOWRAIN_TEST_POSTGRES_URL)
	@$(MAKE) --no-print-directory _fw-test-integration
	@$(MAKE) -C bowrain test-integration

format-acceptance: i18n-catalogs ## Run consumer checks for format packages with acceptance tests
	NODE_OPTIONS= $(GO) test -tags acceptance -count=1 $(if $(ACCEPTANCE_EVENTS),-json) $(sort $(dir $(wildcard ./core/formats/*/acceptance_test.go))) $(if $(ACCEPTANCE_EVENTS),> "$(ACCEPTANCE_EVENTS)")

# NOTE: this is a FIXER, not a check — it rewrites files and exits 0. The
# corresponding check is `make check-gofmt`, which is what CI gates on.
fmt: ## Format Go source files
	$(GOFMT) -w -s .

vet: ## Run go vet (all modules)
	@$(MAKE) --no-print-directory _fw-vet
	@$(MAKE) --no-print-directory plugins-vet
	@$(MAKE) -C bowrain vet

include scripts/lib/guards.mk

lint: $(GUARDS_LINT) ## Run golangci-lint (all modules) + the repo guards of the lint lane (scripts/guards/)
	@$(MAKE) --no-print-directory _fw-lint
	@$(MAKE) --no-print-directory plugins-lint
	@$(MAKE) --no-print-directory kapi-desktop-lint
	@$(MAKE) --no-print-directory harness-check
	@$(MAKE) -C bowrain lint

# The checklist informs a change and never gates it: `reliability-checklist`
# prints the items whose trigger matches a diff and exits 0. What lint gates is
# the file itself: it parses, every item validates, and every trigger selects
# its fixture. See docs/internals/reliability-checklist.md.
reliability-checklist: ## Print the reliability checklist items a diff triggers (BASE=<ref>, default merge base with origin/main; HEAD=<ref>, default working tree)
	@python3 ./scripts/reliability-checklist.py $(if $(BASE),--base $(BASE)) $(if $(HEAD),--head $(HEAD))

check-ts-license-boundary: ## Guard: no Apache TypeScript imports the AGPL tree under bowrain/
	@./scripts/check-ts-license-boundary.sh

check-lockfile-idempotent: ## Guard: re-resolving pnpm-lock.yaml with the pinned pnpm is a no-op
	@./scripts/check-lockfile-idempotent.sh

workspace-paths: ## Print the resolved locations outside this repo (see docs/internals/workspace-paths.md)
	@echo "NEOKAPI_WORKSPACE_DIR = $(NEOKAPI_WORKSPACE_DIR)"
	@echo "NEOKAPI_CHECKOUTS_DIR = $(NEOKAPI_CHECKOUTS_DIR)"
	@echo "NEOKAPI_OKAPI_DIR     = $(NEOKAPI_OKAPI_DIR)"
	@echo "NEOKAPI_DOCLANG_DIR   = $(NEOKAPI_DOCLANG_DIR)"

check: fmt vet lint ## Run all code quality checks

check-framework: _fw-fmt _fw-vet _fw-lint ## Framework-only quality checks

check-bowrain: ## Bowrain-only quality checks
	@$(MAKE) -C bowrain check

# The docs playground compiles the CLI to js/wasm, so any dependency added to
# core/, host/, cli/ or kapi/ has to build for that target too — and plenty do
# not (a TTY, signals, cgo, the system clipboard). CI has always built it, but
# only in the docs workflows, so the failure arrived minutes after a push that
# `make pre-push` had passed. Compile only: no link, no gzip, ~1s warm.
check-wasm: i18n-catalogs ## Compile-check the in-browser CLI for js/wasm (the docs playground target)
	@cd kapi && GOOS=js GOARCH=wasm $(GO) build -o /dev/null ./cmd/kapi-wasm-cli
	@echo "✓ js/wasm build (kapi-wasm-cli)"

# The store suites: every package whose state is SQL behind core/storage. Each
# build's driver declares a profile (core/storage/profile.go), and the browser's
# holds a pool to one connection, so the suites run two more ways beside
# `make test`: natively with every pool held to one connection and WAL off,
# which finds without a browser the code that holds a transaction and waits for
# a second session on the same pool, or reads on one pool beside a write it
# holds on another, and under GOOS=js in Node over the browser's own driver
# (@sqlite.org/sqlite-wasm through packages/engine/src/sqlite.ts; needs
# `vp install`). A test skipped under js names its reason: a git subprocess,
# directory permissions that never reach a database held in memory, or
# preemption js/wasm does not have.
STORE_PKGS := ./core/storage/ ./core/workspace/... ./core/projector/ ./core/projectdb/ \
	./core/state/ ./core/firstseen/ ./core/history/ ./core/workhome/ ./core/blockstore/... ./memory/... ./terms/... ./voice/... ./host/storage/...

# What the `Warm the pull request build cache` job on main runs. It compiles
# and runs no test: the native test binaries of every workspace module, then
# the two other builds the store suites job makes, under js/wasm and with one
# connection per pool. `-run '^$$'` matches no test, and under js/wasm
# `-exec true` stands in for the Node runner, so each test binary is built and
# never started. See scripts/ci-warm-build-cache.sh for why main has to do
# this for pull requests.
# What the `Warm the race build cache` job on main runs: the test binaries of
# every workspace module, race-instrumented and with coverage, as the test
# jobs on main compile them.
warm-race-cache: i18n-catalogs ## Compile what the test jobs on main compile, to fill the race build cache (CI, on main)
	@./scripts/ci-warm-build-cache.sh --race

warm-build-cache: i18n-catalogs ## Compile what pull request test jobs compile, to fill the Go build cache (CI, on main)
	@./scripts/ci-warm-build-cache.sh
	GOOS=js GOARCH=wasm $(GO) test -exec true -run '^$$' $(STORE_PKGS) $(CHANGE_WASM_PKGS) ./host/ ./kapi/cmd/kapi-wasm-cli/ > /dev/null
	$(GO) test -tags "fts5,storage_oneconn" -run '^$$' $(STORE_PKGS) > /dev/null

test-stores-oneconn: i18n-catalogs ## Run the store suites natively with every pool held to one connection and WAL off
	$(GO) test -tags "fts5,storage_oneconn" -count=1 -timeout 15m $(STORE_PKGS)

# host is where commands compose stores, so a command that holds a session and
# asks the same pool for another (a lab that freezes in the browser) shows up
# here and not in the store suites. A few minutes; CI runs it on push.
test-host-oneconn: i18n-catalogs ## Run the host suite natively with every pool held to one connection and WAL off
	cd host && $(GO) test -tags "fts5,storage_oneconn" -count=1 -timeout 20m ./...

# The change contract runs in the browser too (kapiRead, kapiApply,
# kapiDescribe), so test-wasm-stores also runs the change service's suites
# under GOOS=js: core/change and its file home, with the conformance suite
# (core/change/changetest) every home passes, the lock that orders the file
# home's writers, and the host's service for a project put through the same
# conformance suite and its JSON entry points, which record each edit in the
# workspace log on the browser's SQLite, and the browser engine's own tests:
# the order its commands, change calls and resets take turns in.
CHANGE_WASM_PKGS := ./core/change/... ./core/storage/filelock/ ./core/rootpath/
CHANGE_WASM_HOST_TESTS := ^(TestChangeService_Conformance|TestChangesJSON_)

test-wasm-stores: i18n-catalogs ## Run the store suites and the change service's conformance suites under GOOS=js in Node over the browser's SQLite driver
	@test -f node_modules/@sqlite.org/sqlite-wasm/package.json || { echo "error: @sqlite.org/sqlite-wasm missing; run 'vp install'"; exit 1; }
	GOOS=js GOARCH=wasm $(GO) test -exec "$(CURDIR)/scripts/wasm-stores/go_js_wasm_exec" -count=1 -timeout 20m $(STORE_PKGS) $(CHANGE_WASM_PKGS)
	GOOS=js GOARCH=wasm $(GO) test -exec "$(CURDIR)/scripts/wasm-stores/go_js_wasm_exec" -count=1 -timeout 20m -run '$(CHANGE_WASM_HOST_TESTS)' ./host/
	GOOS=js GOARCH=wasm $(GO) test -exec "$(CURDIR)/scripts/wasm-stores/go_js_wasm_exec" -count=1 -timeout 20m ./kapi/cmd/kapi-wasm-cli/

test-parallel: ## Run all tests in parallel
	@$(MAKE) --no-print-directory _fw-test & $(MAKE) -C bowrain test & wait

# ── Generated build inputs ──────────────────────────────────────────────────

# The embedded gettext catalogs. core/i18n and host/i18n resolve
# `//go:embed catalogs/*.mo` at compile time, and the MO is build output — the
# repository carries the translated JSON it is compiled from. So every target
# that builds, tests, vets or lints either module declares this first, and a
# build that skipped it fails on the embed rather than silently shipping
# English.
#
# The compiler is pure Go in the framework module and imports neither package
# it writes for, so it builds and runs against an empty catalogs directory:
# no bootstrap cycle, and no kapi binary in the loop. It rewrites a catalog
# only when the bytes change, so a repeat run invalidates nothing.
i18n-catalogs: ## Compile the embedded MO catalogs from the committed translated JSON
	@$(GO) run ./core/i18n/gen/catalogs

# ── Framework test/quality internals ────────────────────────────────────────

_fw-fmt:
	$(GOFMT) -w -s core/ host/ cli/ kapi/ memory/ terms/ providers/

_fw-test: i18n-catalogs
	$(GOTEST_BASE) ./... -count=1
	cd host && $(GOTEST_BASE) ./... -count=1
	cd cli && $(GOTEST_BASE) ./... -count=1
	cd kapi && $(GOTEST_BASE) ./... -count=1
# The eval harnesses are their own workspace modules (they import bowrain's
# Bedrock provider), so the root ./... pattern never reaches them — without
# these lines their corpus/scoring gates would not run anywhere. The Prose probe
# is its own workspace module too, and its tests include the canary run.
	cd scripts/batcheval && $(GOTEST_BASE) ./... -count=1
	cd scripts/contexteval && $(GOTEST_BASE) ./... -count=1
	cd scripts/proseprobe && $(GOTEST_BASE) ./... -count=1

_fw-test-fast: i18n-catalogs
	$(GOTEST_BASE) ./...
	cd host && $(GOTEST_BASE) ./...
	cd cli && $(GOTEST_BASE) ./...
	cd kapi && $(GOTEST_BASE) ./...

_fw-test-unit: i18n-catalogs
	$(GOTEST_BASE) ./... -count=1 -short
	cd host && $(GOTEST_BASE) ./... -count=1 -short
	cd cli && $(GOTEST_BASE) ./... -count=1 -short
	cd kapi && $(GOTEST_BASE) ./... -count=1 -short

_fw-test-race: i18n-catalogs
	$(GOTEST) -race -shuffle=on ./... -count=1
	cd host && $(GOTEST) -race -shuffle=on ./... -count=1
	cd cli && $(GOTEST) -race -shuffle=on ./... -count=1
	cd kapi && $(GOTEST) -race -shuffle=on ./... -count=1

_fw-test-verbose: i18n-catalogs
	$(GOTEST_BASE) ./... -count=1 -v
	cd host && $(GOTEST_BASE) ./... -count=1 -v
	cd cli && $(GOTEST_BASE) ./... -count=1 -v
	cd kapi && $(GOTEST_BASE) ./... -count=1 -v

_fw-test-integration: i18n-catalogs
	@bash scripts/test-integration.sh $(_RACE) $(_SHUFFLE)

# The Go modules `make lint` and the CI lint jobs analyze, by the job that
# lints them under the host configuration. host/ carries the runtime and every
# service the CLI dispatches to, so it is linted beside the modules that import
# it. Each scripts/ module is listed because `./...` at the root stops at a
# nested go.mod. The plugin modules and bench/pseudobench sit outside go.work;
# scripts/tagmatrix runs them with GOWORK=off.
GO_LINT_FRAMEWORK := . host cli kapi
GO_LINT_SCRIPTS   := scripts/gen-refs scripts/gen-contract-types scripts/proseprobe scripts/batcheval scripts/commentcoverage scripts/contexteval scripts/contract-audit scripts/editguard scripts/emdashcheck scripts/fieldguard scripts/keyguard scripts/mkappcast scripts/projectionguard bench/pseudobench
GO_LINT_PLATFORM  := bowrain/core bowrain/plugin bowrain
GO_LINT_DESKTOP   := apps/kapi-desktop
GO_LINT_PLUGINS   := plugins/asr plugins/av plugins/check plugins/pdfium plugins/sat plugins/sourcecode plugins/vision
GO_LINT_ALL       := $(GO_LINT_FRAMEWORK) $(GO_LINT_SCRIPTS) $(GO_LINT_PLATFORM) $(GO_LINT_DESKTOP) $(GO_LINT_PLUGINS)

# scripts/tagmatrix runs the analyzer once per build configuration in
# scripts/internal/buildconfigs (host, model, js-wasm, windows, linux-nocgo,
# darwin-nocgo), so every build-tagged file is analyzed, and it fails on a Go
# file that no configuration compiles. TAGMATRIX_CONFIG narrows a run to some
# configurations; CI runs one per job. Every plugins/pdfium package needs PDFium
# on pkg-config, so the targets that reach it fetch it the way fieldguard does.
TAGMATRIX        := $(GO) run ./scripts/tagmatrix $(if $(TAGMATRIX_CONFIG),-config $(TAGMATRIX_CONFIG))
# tagmatrix runs the golangci-lint it finds on PATH.
TAGMATRIX_LINT   := PATH="$(dir $(GOLANGCI_LINT)):$$PATH" $(TAGMATRIX) -tool lint
WITH_PDFIUM       = pc="$$(./scripts/pdfium-pkgconfig.sh "$(PDFIUM_CACHE_DIR)")" && PKG_CONFIG_PATH="$$pc$${PKG_CONFIG_PATH:+:$$PKG_CONFIG_PATH}"
# Only the model configuration compiles plugins/pdfium in a lint-tags leg.
LINT_PDFIUM       = $(if $(filter model,$(LINT_CONFIG)),$(WITH_PDFIUM),true &&)

_fw-vet: i18n-catalogs
	$(TAGMATRIX) -tool vet $(GO_LINT_FRAMEWORK) $(GO_LINT_SCRIPTS)

plugins-vet: ## Run go vet over the plugin modules under every build configuration
	@$(WITH_PDFIUM) $(TAGMATRIX) -tool vet $(GO_LINT_PLUGINS)

_fw-lint: i18n-catalogs
ifdef GOLANGCI_LINT
	$(TAGMATRIX_LINT) $(GO_LINT_FRAMEWORK) $(GO_LINT_SCRIPTS)
else
	@echo "golangci-lint not installed. Run 'make tools' to install."
endif

plugins-lint: ## Run golangci-lint over the plugin modules under every build configuration
ifdef GOLANGCI_LINT
	@$(WITH_PDFIUM) $(TAGMATRIX_LINT) $(GO_LINT_PLUGINS)
else
	@echo "golangci-lint not installed. Run 'make tools' to install."
endif

_fw-proto: ## Generate framework Go bindings from proto definitions
ifndef PROTOC
	$(error "protoc not found. Install Protocol Buffers compiler.")
endif
ifndef PROTOC_GEN_GO
	$(error "protoc-gen-go not found. Run 'make tools' to install.")
endif
	@have="$$(protoc --version | awk '{print $$2}')"; [ "$$have" = "$(PROTOC_VERSION)" ] || { echo "protoc $$have found; the committed bindings are generated with protoc $(PROTOC_VERSION). Install that release (github.com/protocolbuffers/protobuf/releases/tag/v$(PROTOC_VERSION)), or raise the pin with scripts/check-tool-versions.py."; exit 1; }
	protoc --go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		core/proto/content/v1/*.proto \
		core/proto/sync/v1/*.proto \
		core/proto/function/v1/*.proto \
		core/plugin/proto/v1/*.proto core/plugin/proto/v2/*.proto

_fw-deps:
	$(GO) mod download && $(GO) mod tidy
	cd cli && $(GO) mod download && $(GO) mod tidy
	cd kapi && $(GO) mod download && $(GO) mod tidy

_fw-deps-update:
	$(GO) get -u ./... && $(GO) mod tidy
	cd cli && $(GO) get -u ./... && $(GO) mod tidy
	cd kapi && $(GO) get -u ./... && $(GO) mod tidy

# ── Per-Module Test ─────────────────────────────────────────────────────────
# These targets are CI-aware: when CI=true, they add -race, coverage, and
# JSON output. Locally they run fast with -count=1 only.
# Use `make ci-test-<module>` to reproduce CI behavior locally.

test-framework: i18n-catalogs ## Run framework module tests only (incl. the eval-harness modules)
	@mkdir -p $(COVER_DIR)
ifdef CI
# The eval harnesses (scripts/batcheval, scripts/contexteval), the reference
# generator (scripts/gen-refs), the contract-types generator
# (scripts/gen-contract-types) and the Prose probe (scripts/proseprobe) are
# separate workspace modules, so the root ./... pattern never reaches them.
# Their tests gate the corpora, the scoring, the price-table sync, the reference
# dataset's shape, the rendering of the TypeScript contract types and the
# probe's canary, keyless and fast.
# One shell, `|| rc=$$?` per suite: a root-suite failure must not stop the eval
# suites from running (and from appearing in the JSON the reporters read) —
# the single-run form completed every package even when some failed.
	rc=0; \
	$(GOTEST_BASE) $(call cov,$(COVER_DIR)/framework.out) -json ./... > test-results-framework.json || rc=$$?; \
	( cd scripts/batcheval && $(GOTEST_BASE) -json ./... >> ../../test-results-framework.json ) || rc=$$?; \
	( cd scripts/contexteval && $(GOTEST_BASE) -json ./... >> ../../test-results-framework.json ) || rc=$$?; \
	( cd scripts/gen-refs && $(GOTEST_BASE) -json ./... >> ../../test-results-framework.json ) || rc=$$?; \
	( cd scripts/gen-contract-types && $(GOTEST_BASE) -json ./... >> ../../test-results-framework.json ) || rc=$$?; \
	( cd scripts/proseprobe && $(GOTEST_BASE) -json ./... >> ../../test-results-framework.json ) || rc=$$?; \
	exit $$rc
else
	$(GOTEST_BASE) ./... -count=1
	cd scripts/batcheval && $(GOTEST_BASE) ./... -count=1
	cd scripts/contexteval && $(GOTEST_BASE) ./... -count=1
	cd scripts/gen-refs && $(GOTEST_BASE) ./... -count=1
	cd scripts/gen-contract-types && $(GOTEST_BASE) ./... -count=1
	cd scripts/proseprobe && $(GOTEST_BASE) ./... -count=1
endif

# SHARD splits the CI run. The host package holds most of this target's time
# and Go runs one package's tests one after another, so CI runs it as shards
# side by side: SHARD=i/n runs one share of the host package's tests
# (scripts/go-test-shard.sh), and SHARD=rest runs every other host package and
# the cli module. A package's tests share Go's 10-minute limit, and a push to
# main runs them under -race, so a push shards as a pull request does; each
# shard then writes its own coverage file. The default runs everything in one
# go, as a local run does.
SHARD ?= all
SHARD_NAME = $(subst /,-of-,$(SHARD))
HOST_PACKAGE := github.com/neokapi/neokapi/host

test-cli: i18n-catalogs ## Run host + cli module tests only
	@mkdir -p $(COVER_DIR)
ifdef CI
ifeq ($(SHARD),all)
	cd host && $(GOTEST_BASE) $(call cov,../$(COVER_DIR)/host.out) -json ./... > ../test-results-cli.json
	cd cli && $(GOTEST_BASE) $(call cov,../$(COVER_DIR)/cli.out) -json ./... >> ../test-results-cli.json
else ifeq ($(SHARD),rest)
	cd host && packages="$$($(GO) list ./...)" && \
		packages="$$(printf '%s\n' "$$packages" | grep -vx '$(HOST_PACKAGE)')" && \
		$(GOTEST_BASE) $(call cov,../$(COVER_DIR)/host-rest.out) -json $$packages > ../test-results-cli.json
	cd cli && $(GOTEST_BASE) $(call cov,../$(COVER_DIR)/cli.out) -json ./... >> ../test-results-cli.json
else
	cd host && flags="$$(../scripts/go-test-shard.sh . $(SHARD))" && \
		$(GOTEST_BASE) $(call cov,../$(COVER_DIR)/host-$(SHARD_NAME).out) -json $$flags . > ../test-results-cli.json
endif
else
	cd host && $(GOTEST_BASE) ./... -count=1
	cd cli && $(GOTEST_BASE) ./... -count=1
endif

test-kapi: i18n-catalogs ## Run kapi CLI tests only
	@mkdir -p $(COVER_DIR)
ifdef CI
	cd kapi && $(GOTEST_BASE) $(call cov,../$(COVER_DIR)/kapi.out) -json ./... > ../test-results-kapi.json
else
	cd kapi && $(GOTEST_BASE) ./... -count=1
endif

test-platform test-bowrain-plugin test-bowrain: i18n-catalogs ## Run individual bowrain module tests
	$(MAKE) -C bowrain $@

# Bowrain Desktop backend tests run on their own (the bowrain module's
# `test-bowrain` excludes apps/bowrain under CI) because the Wails app backend
# needs the GTK/WebKit toolchain on Linux — mirrors `kapi-desktop-test`. Driven
# by the `bowrain-desktop` CI job.
#
# No fts5 tag: the shell talks to bowrain-server over HTTP and links no SQLite,
# so `$(GO) test` spells its flags here rather than taking $(GOTEST_BASE)'s tags.
bowrain-desktop-test: i18n-catalogs ## Run Bowrain Desktop Go backend tests
	cd bowrain/apps/bowrain && $(GO) test -ldflags=-w $(_ACTIONGRAPH) $(_RACE) $(_SHUFFLE) ./backend/... -count=1 -timeout 120s

# ── CI-equivalent targets (for local reproduction) ──────────────────────────

ci-test-framework: ## Run framework tests with full CI flags locally
	$(MAKE) CI=true test-framework

ci-test-cli: ## Run cli tests with full CI flags locally
	$(MAKE) CI=true test-cli

ci-test-kapi: ## Run kapi tests with full CI flags locally
	$(MAKE) CI=true test-kapi

ci-test-platform: ## Run platform tests with full CI flags locally
	$(MAKE) -C bowrain CI=true test-platform

ci-test-bowrain: go-embed-placeholders ## Run Bowrain tests with the CI profile for the current event
	@: > test-results-bowrain.json
	$(MAKE) -C bowrain CI=true test-bowrain || { \
		status=$$?; ./scripts/print-go-test-failures.sh test-results-bowrain.json; exit $$status; \
	}

ci-test-kapi-desktop: ## Run Kapi Desktop tests with full CI flags locally
	$(MAKE) CI=true kapi-desktop-test

ci-test-bowrain-desktop: ## Run Bowrain Desktop tests with full CI flags locally
	$(MAKE) CI=true bowrain-desktop-test

ci-test-all: ## Run all module tests with full CI flags locally
	$(MAKE) CI=true test-framework test-cli test-kapi kapi-desktop-test bowrain-desktop-test
	$(MAKE) -C bowrain CI=true test-platform test-bowrain-plugin test-bowrain

# ── CI job bodies (thin-CI) ─────────────────────────────────────────────────
#
# Each ci.yml job whose steps were bespoke inline shell now delegates to one of
# these targets (`run: make ci-<job>`), so the Makefile is the single source of
# truth a maintainer can run locally to reproduce a red CI job. The non-`run:`
# steps (checkout, setup actions, artifact upload, test-reporter) stay in the
# workflow; only the shell bodies live here. Commands mirror the YAML verbatim
# (e.g. bare `go build`, no fts5 tag) so local == CI.
#
# The Go lint jobs install golangci-lint with .github/actions/golangci and run
# the ci-lint-* targets below, which `make lint` runs too. The cgo files need
# libicu-dev on PKG_CONFIG_PATH, which the lint CI jobs install. A ci-lint-*
# target fails when golangci-lint is missing; `make lint` only says so.
REQUIRE_GOLANGCI_LINT = $(if $(GOLANGCI_LINT),,$(error golangci-lint is not on PATH. Run 'make tools' to install it))

ci-lint-framework: ## Mirror the CI `lint-framework` job: the host configuration of the framework modules
	$(REQUIRE_GOLANGCI_LINT)
	$(TAGMATRIX_LINT) -config host $(GO_LINT_FRAMEWORK)

ci-lint-scripts: i18n-catalogs ## Mirror the CI `lint-scripts` job: the host configuration of the scripts modules
	$(REQUIRE_GOLANGCI_LINT)
	$(TAGMATRIX_LINT) -config host $(GO_LINT_SCRIPTS)

ci-lint-platform: ## Mirror the CI `lint-platform` job: the host configuration of the bowrain modules
	$(REQUIRE_GOLANGCI_LINT)
	@$(MAKE) -C bowrain lint TAGMATRIX_CONFIG=host

ci-lint-plugins: ## Mirror the CI `lint-plugins` job: the host configuration of the plugin modules
	$(REQUIRE_GOLANGCI_LINT)
	@$(WITH_PDFIUM) $(TAGMATRIX_LINT) -config host $(GO_LINT_PLUGINS)

ci-lint-kapi-desktop: kapi-desktop-lint-deps ## Mirror the lint step of the CI `kapi-desktop-backend` job
	$(REQUIRE_GOLANGCI_LINT)
	$(TAGMATRIX_LINT) -config host $(GO_LINT_DESKTOP)

# One leg of the CI `lint-tags` matrix: the packages that hold a file the host
# configuration leaves out, linted under configuration LINT_CONFIG, and the
# edit, projection and delimiter-key guards under the same configuration.
ci-lint-tags: i18n-catalogs go-embed-placeholders ## Mirror one CI `lint-tags` leg (LINT_CONFIG=model|js-wasm|windows|linux-nocgo|darwin-nocgo)
	$(REQUIRE_GOLANGCI_LINT)
	$(if $(LINT_CONFIG),,$(error LINT_CONFIG names the configuration))
	@$(LINT_PDFIUM) $(TAGMATRIX_LINT) -config $(LINT_CONFIG) $(GO_LINT_ALL)
	$(GO) run ./scripts/editguard -config $(LINT_CONFIG)
	$(GO) run ./scripts/projectionguard -config $(LINT_CONFIG)
	$(GO) run ./scripts/keyguard -config $(LINT_CONFIG)

# Functions are built for GOOS=wasip1 GOARCH=wasm, a configuration
# scripts/tagmatrix does not run: its js-wasm run compiles core/function/sdk's
# wasm files under GOOS=js. This target lints and vets the function runtime and
# the example functions under wasip1, then builds each example as a function
# author does. Every step runs, and the target fails if any of them failed.
FUNCTION_WASIP1_ENV  := GOOS=wasip1 GOARCH=wasm
FUNCTION_WASIP1_TAGS := fts5,integration,acceptance,e2e
FUNCTION_WASIP1_PKGS := ./core/function/... ./examples/functions/...
ci-function-wasip1: ## Mirror the CI `function-wasip1` job: lint, vet and build the function runtime and examples for wasip1
	$(REQUIRE_GOLANGCI_LINT)
	@rc=0; out="$$(mktemp -d)"; trap 'rm -rf "$$out"' EXIT; \
	echo "lint (wasip1): $(FUNCTION_WASIP1_PKGS)"; \
	$(FUNCTION_WASIP1_ENV) $(GOLANGCI_LINT) run --build-tags "$(FUNCTION_WASIP1_TAGS)" --max-issues-per-linter=0 --max-same-issues=0 $(FUNCTION_WASIP1_PKGS) || rc=1; \
	echo "vet (wasip1): $(FUNCTION_WASIP1_PKGS)"; \
	$(FUNCTION_WASIP1_ENV) $(GO) vet -tags "$(FUNCTION_WASIP1_TAGS)" $(FUNCTION_WASIP1_PKGS) || rc=1; \
	for dir in examples/functions/*/; do \
	  name="$$(basename "$$dir")"; \
	  echo "build (wasip1, c-shared): examples/functions/$$name"; \
	  $(FUNCTION_WASIP1_ENV) $(GO) build -buildmode=c-shared -o "$$out/$$name.wasm" "./$$dir" || rc=1; \
	done; \
	exit $$rc

# Prints true when a change since LINT_BASE reaches a package the wasip1 build
# compiles (the function packages and every repository package they import,
# tests included) or a file that defines the job, and false otherwise.
FUNCTION_WASIP1_ALWAYS := ^(go\.(mod|sum)|go\.work(\.sum)?|\.golangci\.yml|Makefile|\.github/workflows/ci\.yml|\.github/actions/)
ci-function-wasip1-affected: ## Print whether a change since LINT_BASE affects the wasip1 function build
	$(if $(LINT_BASE),,$(error LINT_BASE names the git ref to compare with))
	@set -e; \
	dirs="$$($(FUNCTION_WASIP1_ENV) $(GO) list -deps -test -tags "$(FUNCTION_WASIP1_TAGS)" -f '{{if not .Standard}}{{.Dir}}{{end}}' $(FUNCTION_WASIP1_PKGS) | sed -n 's#^$(CURDIR)/##p' | sort -u)"; \
	changed="$$(git diff --name-only "$(LINT_BASE)" HEAD)"; \
	if printf '%s\n' "$$changed" | grep -qE '$(FUNCTION_WASIP1_ALWAYS)'; then echo true; exit 0; fi; \
	for f in $$changed; do \
	  if printf '%s\n' "$$dirs" | grep -qxF "$$(dirname "$$f")"; then echo true; exit 0; fi; \
	done; \
	echo false

# Prints true when a change since LINT_BASE reaches a package a `lint-tags` leg
# compiles, and false otherwise. A leg that prints false skips its lint.
ci-lint-affected: ## Print whether a change since LINT_BASE affects the LINT_CONFIG leg
	@$(GO) run ./scripts/tagmatrix -config $(LINT_CONFIG) -affected-since $(LINT_BASE) $(GO_LINT_ALL)

# Fills the Go build cache with the export data one `lint-tags` leg reads, for
# the main-only job that saves that leg's cache flavor.
warm-lint-cache: i18n-catalogs go-embed-placeholders ## Compile the export data the LINT_CONFIG leg reads (CI, on main)
	$(if $(LINT_CONFIG),,$(error LINT_CONFIG names the configuration))
	@$(LINT_PDFIUM) $(GO) run ./scripts/tagmatrix -config $(LINT_CONFIG) -warm $(GO_LINT_ALL)

ci-frontend: ## Mirror the CI `frontend` job: check/test/build the bowrain web frontends
	# The vocabulary packs are also gated in reference-data-drift.yml, but that
	# workflow's paths filter lists Go and reference-data sources — not the TS
	# copies. A pull request that adds a second TS copy touches neither, so the
	# gate would not run for the one change it exists to catch. This job has no
	# path gate on pull requests, so the guard runs here too.
	node scripts/format-ops/check-vocab-packs.mjs
	# Guard against vite-plus / vite-alias version drift before any vp check runs,
	# so the failure is an actionable one-liner rather than a puzzling TS2321.
	bash scripts/audit-vite-alias.sh --installed
	# The tree must already be formatted the way `vp check --fix` formats it —
	# see check-fmt-fixed-point. ~0.4s over the whole workspace.
	$(MAKE) --no-print-directory check-fmt-fixed-point
	# bowrain/packages/ui and bowrain/apps/web consume @neokapi/{ui,flow-editor},
	# which import `@neokapi/i18n-react/runtime` (a built ./dist subpath export).
	# Build neokapi-i18n first so that subpath resolves (mirrors ci-kapi-desktop-frontend).
	cd packages/i18n-react && vp run build
	# Lint and type-check the whole vp surface from the root. The per-package
	# runs below cover a fixed list, and a directory missing from it had no
	# type-check at all: the Storybook configs carried 8 errors on main (#2692).
	# Formatting is covered by check-fmt-fixed-point above.
	vp check --no-fmt
	# vp check reads the workspace ignore set, which skips *.gen.ts, so it
	# reports nothing inside the generated contract types. tsc over the
	# package tsconfig compiles them with the type-level tests that use them.
	cd packages/contract-types && vp run typecheck:generated
	cd bowrain/packages/ui && vp check
	# `vp check` reads the workspace lint ignore set, which skips stories — so
	# nothing compiled a *.stories.tsx or the Storybook mock adapter, and the
	# mock drifted 62 members behind ApiAdapter without a job noticing (#1801).
	# tsc over the package tsconfig is what covers them.
	cd bowrain/packages/ui && vp run typecheck:stories
	cd bowrain/packages/ui && vp test
	# packages/app holds the routing every surface depends on. Without its
	# suite here, a broken pageFromPath leaves the shell with no open place
	# and no job notices.
	cd bowrain/packages/app && vp check
	cd bowrain/packages/app && vp test
	cd bowrain/apps/web && vp check
	cd bowrain/apps/web && vp test
	cd bowrain/apps/web && vp build
	cd bowrain/apps/bowrain/frontend && vp check
	cd bowrain/apps/ctrl && vp check
	# ctrl sits on a subdomain of the domain the landing and docs sites
	# publish as cookieless, and starts PostHog from its own module, so it
	# carries its own gate, and a job has to run it (#1940).
	cd bowrain/apps/ctrl && vp test
	cd bowrain/apps/keycloak-theme && vp check
	# The sign-up passkey page runs Keycloak's script against markup of our own;
	# this test holds the two to the same element ids (#2858 broke sign-up).
	cd bowrain/apps/keycloak-theme && vp test
	cd bowrain/emails && vp check
	# Non-blocking Storybook coverage report (informational; does not fail the job).
	node scripts/story-coverage.mjs || true

ci-kapi-desktop-frontend: ## Mirror the CI `kapi-desktop` job's frontend half (Go backend test is a separate step)
	# Bindings wrapper/id pairing + call-name reachability. Runs before the
	# typecheck because `tsc` cannot catch either: the dispatch layer types the
	# bindings as Record<string, …>, so a wrong method name is invisible to the
	# compiler and silently returns null at runtime.
	$(MAKE) check-wails-bindings
	cd packages/i18n-react && vp run build
	cd packages/ui && vp check
	cd packages/flow-editor && vp check
	cd apps/kapi-desktop/frontend && vp run check
	cd packages/flow-editor && vp test
	cd apps/kapi-desktop/frontend && vp test
	# The production bundle, which nothing above evaluates.
	cd apps/kapi-desktop/frontend && vp build
	$(MAKE) check-kapi-desktop-bundle
	cd storybook && vpx storybook build -o storybook-static

ci-bowrain-desktop-frontend: ## Mirror the CI `bowrain-desktop` job's frontend half (Go backend test is a separate step)
	# Wrapper/id pairing + id-map freshness (both apps). Repeated here rather
	# than only in ci-kapi-desktop-frontend because the two desktop jobs are
	# independently path-gated: a bowrain-only change never runs that job.
	$(MAKE) check-wails-bindings
	# Build neokapi-i18n first so its `/runtime` subpath export resolves for the
	# @neokapi/{ui,flow-editor} components the desktop frontend pulls in.
	cd packages/i18n-react && vp run build
	cd bowrain/apps/bowrain/frontend && vp test
	# The production bundle, which nothing above evaluates.
	cd bowrain/apps/bowrain/frontend && vp build
	$(MAKE) check-bowrain-desktop-bundle

ci-i18n-react: ## Mirror the CI `neokapi-i18n` job: typecheck/validate/test/build kapi-format + neokapi-i18n
	cd packages/kapi-format && vp run typecheck
	cd packages/kapi-format && vp run validate
	cd packages/kapi-format && vp run test
	cd packages/i18n-react && vp run typecheck
	cd packages/i18n-react && vp run test
	cd packages/i18n-react && vp run build
	# The lint rules say what the extractor skips, so they belong to the same
	# job: a rule that outlives the gap it names sends the author to rewrite
	# working code.
	cd packages/i18n-react-lint && vp run typecheck
	cd packages/i18n-react-lint && vp run test
	cd packages/i18n-react-lint && vp run build

# The unit suites of the shared workspace packages, the docs site, the
# landing page and the mobile app. This target is their one pull request
# home: the ci.yml `frontend_packages` filter covers what they import, so an
# edit to packages/ui that breaks the docs site runs the docs site's suite.
# scripts/check-test-scripts.py fails when a package `test` script runs in no
# pull request job or in more than one, and a new suite belongs here.
ci-frontend-packages: ## Mirror the CI `frontend-packages` job: unit-test the shared packages, docs site, landing page and mobile app
	# packages/ui imports `@neokapi/i18n-react/runtime`, a built ./dist subpath.
	cd packages/i18n-react && vp run build
	cd packages/ui && vp test run
	cd packages/bowrain-client && vp test run
	cd packages/concept-ui && vp test run
	cd packages/context-atlas && vp test run
	cd packages/context-explorer && vp test run
	cd packages/docs-palette && vp test run
	cd packages/docs-shared && vp test run
	cd packages/editor && vp test run
	cd packages/editor-grid && vp test run
	cd packages/engine && vp test run
	cd packages/kapi-lab && vp test run
	cd packages/kapi-learn && vp test run
	cd packages/kapi-playground && vp test run
	cd packages/project-screens && vp test run
	cd packages/status-views && vp test run
	cd web && vp test run
	cd bowrain/web/landing && vp test run
	# jest-expo, not vitest.
	cd bowrain/mobile && vpr test

ci-build: i18n-catalogs go-embed-placeholders check-go-module-boundaries ## Mirror the CI `build` job: build all three binaries (no fts5) + assert module isolation
	@# Deliberately no fts5 — this target proves the packages compile and the
	@# module boundaries hold, and nothing here is ever executed. The binaries
	@# go to a scratch directory rather than $(BIN_DIR) precisely because they
	@# lack FTS5: a non-fts5 kapi left at bin/kapi still runs, and dies only on
	@# its first memory or terms query.
	@mkdir -p $(BIN_DIR)/ci-build
	cd kapi && go build -o $(BIN_DIR)/ci-build/kapi ./cmd/kapi
	cd bowrain/plugin && go build -o $(BIN_DIR)/ci-build/kapi-bowrain ./cmd/kapi-bowrain
	cd bowrain && go build -o $(BIN_DIR)/ci-build/bowrain-server ./cmd/bowrain-server
	GOWORK=off bash -c "go build ./..."
	GOWORK=off bash -c "cd host && go build ./..."
	GOWORK=off bash -c "cd cli && go build ./..."
	GOWORK=off bash -c "cd bowrain/core && go build ./..."
	GOWORK=off bash -c "cd kapi && go build ./..."
	GOWORK=off bash -c "cd bowrain/plugin && go build ./..."

AUDIT_MODULES := . host cli bowrain/core kapi apps/kapi-desktop bowrain/plugin bowrain
TIDY_MODULES := $(AUDIT_MODULES) $(patsubst %/go.mod,%,$(wildcard plugins/*/go.mod))
GO_EMBED_PAGES := apps/kapi-desktop/frontend/dist/index.html bowrain/apps/bowrain/frontend/dist/index.html bowrain/apps/web/dist/index.html

.PHONY: go-embed-placeholders check-go-module-boundaries

go-embed-placeholders: $(GO_EMBED_PAGES)

$(GO_EMBED_PAGES):
	@mkdir -p $(@D)
	@touch $@

# The download comes first and retries, so a request the module proxy drops is
# not reported as a manifest that is out of date.
ci-tidy: ## Check isolated module manifests and sums for drift
	@GO="$(GO)" ./scripts/go-mod-download.sh $(TIDY_MODULES)
	@set -e; for dir in $(TIDY_MODULES); do \
	  echo "Checking $$dir..."; \
	  (cd "$$dir" && GOWORK=off $(GO) mod tidy -diff); \
	done

audit-modules: check-module-boundaries ## Build each application module in isolation and check its dependencies
	@set -e; for dir in $(AUDIT_MODULES); do \
	  echo "Checking $$dir..."; \
	  GOWORK=off $(GO) -C "$$dir" build -mod=readonly ./...; \
	  GOWORK=off $(GO) -C "$$dir" mod tidy -diff; \
	done

# The edit, projection and delimiter-key guards (scripts/guards/
# check-edit-writes.mk, check-projection-writes.mk and check-delimiter-keys.mk)
# run under every build configuration by default.
# The module-boundaries CI job runs the host one; each lint-tags leg runs its
# own.
GUARD_CONFIGS ?= host model js-wasm windows linux-nocgo darwin-nocgo

# PDFium is fetched once, pinned and checksummed, into PDFIUM_CACHE_DIR (shared
# by every worktree).
PDFIUM_CACHE_DIR ?= $(or $(XDG_CACHE_HOME),$(HOME)/.cache)/neokapi/pdfium

check-go-module-boundaries: i18n-catalogs go-embed-placeholders
	@GO="$(GO)" ./scripts/check-go-module-boundaries.test.sh
	@GO="$(GO)" ./scripts/check-go-module-boundaries.sh $(AUDIT_MODULES)

check-module-boundaries: check-go-module-boundaries check-ts-license-boundary ## Check import boundaries and isolated dependency versions
	@GO="$(GO)" ./scripts/check-workspace-versions.sh $(AUDIT_MODULES)

# ── SRX parity golden (Okapi tikal, no bridge involved) ─────────────────────
regen-srx-parity-golden: ## Regenerate SRX parity golden from the real Okapi (okapi-apps tikal jars)
	@bash scripts/srx-parity/gen-golden.sh
	@echo "[regen] review 'git diff core/segment/srx/testdata/parity/golden.jsonl'"

# ── Contract audit (Okapi @Test methods → 4-state coverage view) ────────────
#
# `make contract-audit` treats the upstream Okapi Java filter tests
# as the canonical contract list, runs `mvn test` (or reuses cached
# Surefire XMLs) plus `go test -json` on the matching native packages,
# scans for `// okapi: ClassName#methodName` annotations next to Go
# tests, and emits the JSON the /contract-audit dashboard renders.
#
# Set NEOKAPI_OKAPI_DIR (or OKAPI_REPO) if your Okapi clone is not at the
# conventional $(NEOKAPI_CHECKOUTS_DIR)/okapi/Okapi.
# Set CONTRACT_FILTER to scope to a single filter (default: html).
#
# The canonical Okapi clone is the `Okapi` repository, cleanly tagged v1.48.0.
# A sibling `okapi-java` clone is stuck on a stale `v1.4.8` tag and mislabels
# the dashboard version — do not use it for the contract audit (#611).
#
# BRIDGE_SCHEMAS is opt-in: point it at an okapi-bridge `schemas/` checkout to
# also check spec.config keys against the bridge's JSON schemas. Nothing in
# this repo's CI sets it, so the audit never depends on the bridge.

CONTRACT_DIR             := $(ROOT_DIR)/.contract-audit
CONTRACT_REPORT          := $(ROOT_DIR)/bench/results/contract-audit.json
CONTRACT_FILTER          ?= html
BRIDGE_SCHEMAS           ?=
# Maven Failsafe reports for Okapi's *IT integration tests (roundtrip /
# xliff-compare per filter), generated by `mvn verify` in the
# integration-tests/okapi module. When present, these join each filter's
# contract rows so the dashboard reflects Okapi's integration-test
# coverage too (#611). Generate with `make okapi-failsafe-reports`.
CONTRACT_FAILSAFE        ?= $(OKAPI_REPO)/integration-tests/okapi/target/failsafe-reports
# Set CONTRACT_FAIL_ON_DRIFT=1 to fail the audit when any // okapi:
# annotation references a Java class/method not present in the pinned
# Okapi Surefire output. CI sets this; locally it is opt-in.
CONTRACT_FAIL_ON_DRIFT   ?=

# CONTRACT_FILTER=all reads the Surefire reports of every Okapi filter module
# that has run its tests. Every native format's tests and annotations are read
# either way; the audit checks a format's references only when its Okapi unit
# tests ran, and names the rest as not checked.
CONTRACT_SUREFIRE = $(if $(filter all,$(CONTRACT_FILTER)),$(OKAPI_REPO)/okapi/filters,$(OKAPI_REPO)/okapi/filters/$(CONTRACT_FILTER)/target/surefire-reports)
# The committed count of references each filter and format checked. A full run
# (CONTRACT_FILTER=all) fails when one checks fewer, and writes this run's
# counts to $(CONTRACT_DIR)/baseline.json for review; commit that file here to
# accept a change.
CONTRACT_BASELINE := $(ROOT_DIR)/scripts/contract-audit/baseline.json

contract-audit: ## Generate the contract-audit dashboard JSON for $(CONTRACT_FILTER) (an Okapi filter module, or all)
	@mkdir -p $(CONTRACT_DIR)
	@if [ "$(CONTRACT_FILTER)" != all ] && [ ! -d $(CONTRACT_SUREFIRE) ]; then \
	    echo "[contract-audit] no Surefire output for $(CONTRACT_FILTER); running mvn test..."; \
	    cd $(OKAPI_REPO)/okapi/filters/$(CONTRACT_FILTER) && mvn -B test; \
	fi
	@echo "[contract-audit] running native go test for every format..."
	@cd $(ROOT_DIR) && go test -json ./core/formats/... > $(CONTRACT_DIR)/native.json 2>/dev/null || true
	@cd $(ROOT_DIR) && go run ./scripts/contract-audit \
	    -okapi-surefire $(CONTRACT_SUREFIRE) \
	    -expect-modules $(CONTRACT_FILTER) -okapi-filters-dir $(OKAPI_REPO)/okapi/filters \
	    $(if $(filter all,$(CONTRACT_FILTER)),-baseline $(CONTRACT_BASELINE) -write-baseline $(CONTRACT_DIR)/baseline.json,) \
	    -native-gotest $(CONTRACT_DIR)/native.json \
	    -native-src core/formats \
	    $(if $(wildcard $(BRIDGE_SCHEMAS)),-bridge-schemas $(BRIDGE_SCHEMAS),) \
	    $(if $(wildcard $(CONTRACT_FAILSAFE)),-okapi-failsafe $(CONTRACT_FAILSAFE),) \
	    $(if $(CONTRACT_FAIL_ON_DRIFT),-fail-on-drift,) \
	    -okapi-version $$(cd $(OKAPI_REPO) && git describe --tags --abbrev=0 2>/dev/null || echo dev) \
	    -okapi-tag $$(cd $(OKAPI_REPO) && git describe --tags --abbrev=0 2>/dev/null || echo HEAD) \
	    -go-commit $$(git rev-parse --short HEAD) \
	    -out $(CONTRACT_REPORT)
	@echo "Contract audit: $(CONTRACT_REPORT)"

# Filters whose Surefire output exists and whose neokapi side has at
# least a config.go OR surviving // okapi: annotations. The script
# handles missing pieces gracefully (a filter with Okapi tests but no
# native package shows 0% / all-unmapped).
CONTRACT_FILTERS_ALL := archive doxygen dtd epub html icml idml json markdown messageformat mif mosestext openxml \
                        pdf plaintext po properties regex rtf tex tmx ts ttx txml transtable vignette vtt wiki xliff \
                        xliff2 yaml php xmlstream

contract-audit-all: ## Generate the dashboard for every filter with cached Surefire output
	@mkdir -p $(CONTRACT_DIR)
	@echo "[contract-audit] running native go test across all core/formats packages..."
	@# Run (and scan annotations for) every native format package, not a
	@# curated subset — otherwise formats absent from the list undercount as
	@# unmapped even when they carry // okapi: annotations (#611). go test
	@# parallelises package compilation/execution on its own.
	@cd $(ROOT_DIR) && go test -json ./core/formats/... > $(CONTRACT_DIR)/native-all.json 2>/dev/null || true
	@echo "[contract-audit] joining surefire + native + annotations..."
	@cd $(ROOT_DIR) && go run ./scripts/contract-audit \
	    -okapi-surefire $(OKAPI_REPO)/okapi/filters \
	    $(if $(wildcard $(CONTRACT_FAILSAFE)),-okapi-failsafe $(CONTRACT_FAILSAFE),) \
	    -native-gotest $(CONTRACT_DIR)/native-all.json \
	    -native-src core/formats \
	    $(if $(wildcard $(BRIDGE_SCHEMAS)),-bridge-schemas $(BRIDGE_SCHEMAS),) \
	    $(if $(wildcard $(CONTRACT_FAILSAFE)),-okapi-failsafe $(CONTRACT_FAILSAFE),) \
	    $(if $(CONTRACT_FAIL_ON_DRIFT),-fail-on-drift,) \
	    -okapi-version $$(cd $(OKAPI_REPO) && git describe --tags --abbrev=0 2>/dev/null || echo dev) \
	    -okapi-tag $$(cd $(OKAPI_REPO) && git describe --tags --abbrev=0 2>/dev/null || echo HEAD) \
	    -go-commit $$(git rev-parse --short HEAD) \
	    -out $(CONTRACT_REPORT)
	@echo "Contract audit: $(CONTRACT_REPORT)"

okapi-failsafe-reports: ## Generate Okapi *IT integration-test (Failsafe) reports for the contract audit
	@echo "[contract-audit] generating Okapi Failsafe IT reports (integration-tests/okapi)..."
	cd $(OKAPI_REPO) && mvn -q -pl integration-tests/okapi -am \
	    -DfailIfNoTests=false -Dmaven.test.failure.ignore=true \
	    -Dfailsafe.failIfNoSpecifiedTests=false \
	    test-compile failsafe:integration-test
	@echo "Failsafe reports: $(CONTRACT_FAILSAFE)"

contract-audit-clean: ## Remove the contract-audit working directory
	rm -rf $(CONTRACT_DIR)

# ── Build ────────────────────────────────────────────────────────────────────

# Busybox multi-call links: kgrep / ksed / kcat / kconv / kdiff dispatch to the
# kapi binary by argv[0] (see cli BusyboxRoot). The Homebrew formula creates
# these symlinks on install; mirror that locally so `make build` yields the short
# commands too.
LINK_KAPI_BUSYBOX = for n in kgrep ksed kcat kconv kdiff; do ln -sf kapi $(BIN_DIR)/$$n; done

build: i18n-catalogs ## Build the kapi CLI (Apache-2.0; manifest-driven plugins discovered at runtime)
	@mkdir -p $(BIN_DIR)
	cd kapi && $(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/kapi ./cmd/kapi
	@$(LINK_KAPI_BUSYBOX)

# File-path alias so targets can declare a `bin/kapi` prerequisite (e.g. the
# l10n-* and *-pseudo-translate dogfood targets). `build` is phony, so this
# always reruns it — that's intended: callers want a CLI built from current
# source. Without this rule a clean checkout fails with
# "No rule to make target 'bin/kapi'".
bin/kapi: build

build-bowrain-plugin: i18n-catalogs ## Build the kapi-bowrain plugin binary (manifest-driven)
	@mkdir -p $(BIN_DIR)
	cd bowrain/plugin && $(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/kapi-bowrain ./cmd/kapi-bowrain

PLUGIN_DIR := packages/kapi-claude-plugin
PLUGIN_SKILLS_DIR := $(PLUGIN_DIR)/plugins/kapi/skills
SKILLS_SRC := host/skills/data
plugin-bundle: ## Assemble the Claude Code plugin skills/ from the source tree (gitignored; built for release)
	@rm -rf $(PLUGIN_SKILLS_DIR)
	@mkdir -p $(PLUGIN_SKILLS_DIR)
	@cp -R $(SKILLS_SRC)/kapi $(PLUGIN_SKILLS_DIR)/kapi
	@echo "Assembled $(PLUGIN_SKILLS_DIR) from $(SKILLS_SRC)"

# publish-plugin syncs the assembled marketplace bundle to the neokapi-plugins
# marketplace repo. PLUGIN_MARKETPLACE_REPO defaults to the public repo; override
# for testing. Requires push access (a PAT/deploy key in CI).
PLUGIN_MARKETPLACE_REPO ?= neokapi/claude-plugins
publish-plugin: plugin-bundle ## Sync the assembled plugin bundle → the neokapi-plugins marketplace repo
	scripts/publish-plugin.sh "$(PLUGIN_DIR)" "$(PLUGIN_MARKETPLACE_REPO)"

# publish-skill mirrors the portable Agent Skill into the neokapi/agent-skills
# collection (under agent-skills/kapi/) so `npx skills add neokapi/agent-skills`
# installs it into any SKILL.md-aware tool (Copilot, Cursor, Windsurf, …).
# Requires push access.
SKILL_REPO ?= neokapi/agent-skills
publish-skill: ## Sync the portable skill → the neokapi/agent-skills collection (npx skills add)
	scripts/publish-skill.sh "$(SKILLS_SRC)/kapi" "$(SKILL_REPO)"

publish-integrations: publish-plugin publish-skill ## Publish both the Claude plugin and the portable skill

dev-skills: ## Copy the kapi skill (SKILL.md, as kapi init writes it) into ./.claude/skills for in-repo dogfooding (gitignored)
	@mkdir -p .claude/skills
	@rm -rf .claude/skills/kapi
	@mkdir -p .claude/skills/kapi
	@cp $(SKILLS_SRC)/kapi/SKILL.md .claude/skills/kapi/SKILL.md
	@echo "Copied the kapi skill into .claude/skills (gitignored; canonical source is $(SKILLS_SRC); kapi help serves the references)"

build-all: i18n-catalogs ## Build all Go binaries
	@mkdir -p $(BIN_DIR)
	cd kapi && $(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/kapi ./cmd/kapi
	@$(LINK_KAPI_BUSYBOX)
	cd bowrain/plugin && $(GOBUILD) $(LDFLAGS) -o $(BIN_DIR)/kapi-bowrain ./cmd/kapi-bowrain
	$(MAKE) -C bowrain build-server build-worker build-kapi-bowrain-plugin

# Forward bowrain build targets
build-server build-worker build-kapi-bowrain-plugin build-bowrain build-headless install-kapi-bowrain-plugin:
	$(MAKE) -C bowrain $@

# ── SaT ML segmenter plugin (plugins/sat) ────────────────────────────────────
# Builds the kapi-sat plugin binary. The default target builds WITHOUT the ONNX
# backend (no cgo, no native deps) — useful for CI and for shipping a binary
# whose protocol/manifest are exercisable; segment requests then report that
# the binary lacks ONNX support.
#
# `build-sat-plugin-onnx` builds the real in-process segmenter and requires the
# native deps (CGO):
#   - onnxruntime shared library (scripts/fetch-onnxruntime.sh fetches the
#     pinned build; point the binary at it at RUNTIME via KAPI_SAT_ORT_LIB)
#   - the daulet/tokenizers static library (libtokenizers.a) on the linker path
#     (download from the daulet/tokenizers GitHub releases or `make build` it)
# Set SAT_TOKENIZERS_LIB to the directory containing libtokenizers.a.
# See plugins/sat/README.md for full install instructions.
build-sat-plugin: ## Build the kapi-sat plugin (no ONNX backend; pure Go)
	@mkdir -p $(BIN_DIR)
	cd plugins/sat && GOWORK=off $(GO) build $(LDFLAGS) -o $(BIN_DIR)/kapi-sat ./cmd/kapi-sat

build-sat-plugin-onnx: ## Build kapi-sat WITH the ONNX backend (requires onnxruntime + libtokenizers; CGO)
	@mkdir -p $(BIN_DIR)
	cd plugins/sat && GOWORK=off CGO_ENABLED=1 \
		CGO_LDFLAGS="-L$(SAT_TOKENIZERS_LIB)" \
		$(GO) build $(LDFLAGS) -tags onnx -o $(BIN_DIR)/kapi-sat ./cmd/kapi-sat

# ── kapi-pdfium PDF reader plugin ────────────────────────────────────────────
# A Mode-C (daemon/gRPC) plugin that reads PDFs via Google's PDFium (cgo,
# go-pdfium). Isolated in a subprocess so a malformed PDF can't crash kapi, and
# the heavy dependency stays out of the core binary. For DISTRIBUTION the
# PDFium SHARED library is bundled beside the binary and found via rpath
# (scripts/package-pdfium-plugin.sh) — the kapi-sat pattern; no static archive,
# no ICU-coexistence concern. For local dev, point PKG_CONFIG_PATH at a libpdfium
# .pc and run with the lib on the loader path. See plugins/pdfium/README.md.
# The pdfium_experimental tag wires go-pdfium's experimental marked-content APIs,
# which the tagged-PDF structure path (internal/pdfreader/structtree.go) needs to
# bridge struct elements to text. The bundled bblanchon libpdfium exports them;
# without the tag the plugin still builds and falls back to geometric structure.
build-pdfium-plugin: ## Build the kapi-pdfium plugin (CGO; needs libpdfium on PKG_CONFIG_PATH)
	@mkdir -p $(BIN_DIR)
	cd plugins/pdfium && GOWORK=off CGO_ENABLED=1 \
		$(GO) build -tags pdfium_experimental $(LDFLAGS) -o $(BIN_DIR)/kapi-pdfium ./cmd/kapi-pdfium

package-pdfium-plugin: ## Package a kapi-pdfium tarball for the host platform (CGO; needs PDFIUM_DIR = extracted bblanchon pdfium)
	@test -n "$(PDFIUM_DIR)" || { echo "set PDFIUM_DIR to an extracted bblanchon pdfium dir (include/ + lib/)"; exit 1; }
	scripts/package-pdfium-plugin.sh --version "$(VERSION)" --pdfium-dir "$(PDFIUM_DIR)" --out-dir "$(BIN_DIR)/pdfium-dist"

test-pdfium-plugin: ## Run kapi-pdfium tests (CGO; needs libpdfium on PKG_CONFIG_PATH + loader path)
	cd plugins/pdfium && GOWORK=off CGO_ENABLED=1 $(GO) test -tags pdfium_experimental ./...

# ── kapi-vision document-vision (OCR) plugin ─────────────────────────────────
# Mirrors kapi-sat: a cgo, -tags onnx sidecar that loads the onnxruntime SHARED
# library at runtime. The default build (no tag) is pure Go (stub engine) and
# CI-safe; -tags onnx links the real RapidOCR/PP-OCRv5 pipeline. For DISTRIBUTION
# the release tarball is self-contained — it bundles the onnxruntime shared lib
# (lib/) AND the PP-OCRv5 model assets (models/) beside the binary
# (scripts/package-vision-plugin.sh). onnxruntime is pinned to 1.31.1 to match
# yalue/onnxruntime_go (ORT_API_VERSION 31). See plugins/vision/README.md.
build-vision-plugin: ## Build the kapi-vision plugin (no ONNX backend; pure Go)
	@mkdir -p $(BIN_DIR)
	cd plugins/vision && GOWORK=off $(GO) build $(LDFLAGS) -o $(BIN_DIR)/kapi-vision ./cmd/kapi-vision

build-vision-plugin-onnx: ## Build kapi-vision WITH the ONNX backend (CGO; loads onnxruntime at runtime)
	@mkdir -p $(BIN_DIR)
	cd plugins/vision && GOWORK=off CGO_ENABLED=1 \
		$(GO) build $(LDFLAGS) -tags onnx -o $(BIN_DIR)/kapi-vision ./cmd/kapi-vision

# Package a self-contained distribution tarball for the HOST platform: builds
# kapi-vision -tags onnx, bundles the onnxruntime shared lib + PP-OCRv5 models.
#   VISION_ORT_DIR     onnxruntime dir written by scripts/fetch-onnxruntime.sh
#   VISION_MODELS_DIR  dir with ppocrv5_det.onnx / ppocrv5_rec.onnx / ppocrv5_dict.txt
package-vision-plugin: ## Package a kapi-vision tarball for the host platform (CGO; needs VISION_ORT_DIR + VISION_MODELS_DIR)
	@test -n "$(VISION_ORT_DIR)" || { echo "set VISION_ORT_DIR to the extracted onnxruntime release dir"; exit 1; }
	@test -n "$(VISION_MODELS_DIR)" || { echo "set VISION_MODELS_DIR to the dir with ppocrv5_* assets"; exit 1; }
	scripts/package-vision-plugin.sh \
		--version "$(VERSION)" \
		--ort-dir "$(VISION_ORT_DIR)" \
		--models-dir "$(VISION_MODELS_DIR)" \
		--out-dir "$(BIN_DIR)/vision-dist"

test-vision-plugin: ## Run kapi-vision pure-Go tests (protocol + algorithms + models cache)
	cd plugins/vision && GOWORK=off $(GO) test ./...

test-sat-plugin: ## Run kapi-sat pure-Go tests (protocol + algorithm + cache)
	cd plugins/sat && GOWORK=off $(GO) test ./...

test-asr-plugin: ## Run kapi-asr pure-Go tests (protocol + whisper model plumbing)
	cd plugins/asr && GOWORK=off $(GO) test ./...

# The plugin modules that need nothing but a Go toolchain, aggregated so CI has
# one target to call. Deliberately NOT here:
#   • pdfium — links libpdfium; see test-pdfium-plugin, which needs the library
#     on PKG_CONFIG_PATH and the loader path.
#   • av — ships no test files (only cmd/kapi-av).
# The -tags onnx suites for vision and sat need a real onnxruntime and stay in
# the nightly vision-onnx job. Each module is its own go.mod outside go.work,
# hence GOWORK=off in each recipe.
PURE_GO_PLUGINS := sat check vision asr sourcecode

test-plugins: ## Run the plugin modules whose tests need no system library (sat, check, vision, asr, sourcecode)
	@# Every module runs, so one failing module does not hide the next.
	@failed=""; for p in $(PURE_GO_PLUGINS); do \
		$(MAKE) --no-print-directory test-$$p-plugin || failed="$$failed $$p"; \
	done; \
	if [ -n "$$failed" ]; then echo "test-plugins: failed:$$failed"; exit 1; fi

# ── kapi-sourcecode reader plugin ────────────────────────────────────────────
# Reads the prose out of source files with tree-sitter grammars, so a string
# that is a path, a flag or an identifier is never graded as a sentence.
#
# cgo, but no system dependency: the grammars are vendored C compiled by the Go
# build, so unlike kapi-pdfium this needs nothing on PKG_CONFIG_PATH and its
# tests belong on the PR gate. Isolated in a subprocess anyway — a parser fault
# on a malformed file stays in the plugin.
#
# READ-ONLY by design: the manifest declares capabilities ["read"] and there is
# no writer. See plugins/sourcecode/internal/proseread for why.
build-sourcecode-plugin: ## Build the kapi-sourcecode reader plugin → bin/kapi-sourcecode
	cd plugins/sourcecode && GOWORK=off CGO_ENABLED=1 $(GO) build -o $(BIN_DIR)/kapi-sourcecode ./cmd/kapi-sourcecode

test-sourcecode-plugin: ## Run kapi-sourcecode tests (grammar-driven prose extraction)
	cd plugins/sourcecode && GOWORK=off CGO_ENABLED=1 $(GO) test ./...

# The comment tests hold the plugin to comment spans @babel/parser reads, written
# beside each fixture. Needs node and the parser from the pnpm store (vp install).
sourcecode-comment-goldens: ## Regenerate the goldens the kapi-sourcecode comment tests compare with (needs node, python3, ruby, cargo, a JDK, the .NET SDK and libclang)
	node plugins/sourcecode/internal/comments/testdata/babel-goldens.mjs
	python3 plugins/sourcecode/internal/comments/testdata/python-goldens.py
	python3 plugins/sourcecode/internal/comments/testdata/rust-goldens.py
	python3 plugins/sourcecode/internal/comments/testdata/java-goldens.py
	python3 plugins/sourcecode/internal/comments/testdata/csharp-goldens.py
	python3 plugins/sourcecode/internal/comments/testdata/clang-goldens.py
	ruby plugins/sourcecode/internal/comments/testdata/ruby-goldens.rb

# Package a signed-ready distribution tarball for the HOST platform: builds
# kapi-sat -tags onnx, bundles the onnxruntime shared lib at lib/<name> beside
# the binary (so an installed plugin needs no KAPI_SAT_ORT_LIB), and emits
# kapi-sat_<version>_<os>_<arch>.tar.gz under $(BIN_DIR)/sat-dist.
#
# Requires the same two native deps as build-sat-plugin-onnx:
#   SAT_TOKENIZERS_LIB  dir containing libtokenizers.a (linked at build time)
#   SAT_ORT_DIR         onnxruntime dir written by scripts/fetch-onnxruntime.sh
#                       (its shared lib is copied into the tarball)
# The release matrix (.github/workflows/release.yml: build-sat-plugin) runs the
# underlying script per platform; this target is the local equivalent.
package-sat-plugin: ## Package a kapi-sat distribution tarball for the host platform (CGO; needs SAT_TOKENIZERS_LIB + SAT_ORT_DIR)
	@test -n "$(SAT_TOKENIZERS_LIB)" || { echo "set SAT_TOKENIZERS_LIB to the dir containing libtokenizers.a"; exit 1; }
	@test -n "$(SAT_ORT_DIR)" || { echo "set SAT_ORT_DIR to the extracted onnxruntime release dir"; exit 1; }
	scripts/package-sat-plugin.sh \
		--version "$(VERSION)" \
		--ort-dir "$(SAT_ORT_DIR)" \
		--tokenizers-lib "$(SAT_TOKENIZERS_LIB)" \
		--out-dir "$(BIN_DIR)/sat-dist"

# ── kapi-check ML checker plugin ─────────────────────────────────────────────
# Mirrors the kapi-sat plugin: a cgo, -tags onnx sidecar that links
# daulet/tokenizers (static) at build time and loads the onnxruntime SHARED
# library at runtime (point the binary at it via KAPI_CHECK_ORT_LIB, or let the
# packaged tarball's lib/<name> satisfy it). The e5-small int8 model is NOT
# built in — it is acquired explicitly with `kapi-check pull` (downloads from
# HuggingFace into the XDG cache), matching common practice (vale sync / spacy
# download / ollama pull). Set CHECK_TOKENIZERS_LIB to the dir with
# libtokenizers.a. See plugins/check/README.md for full install instructions.
build-check-plugin: ## Build the kapi-check plugin (no ONNX backend; pure Go)
	@mkdir -p $(BIN_DIR)
	cd plugins/check && GOWORK=off $(GO) build $(LDFLAGS) -o $(BIN_DIR)/kapi-check ./cmd/kapi-check

build-check-plugin-onnx: ## Build kapi-check WITH the ONNX backend (requires onnxruntime + libtokenizers; CGO)
	@mkdir -p $(BIN_DIR)
	cd plugins/check && GOWORK=off CGO_ENABLED=1 \
		CGO_LDFLAGS="-L$(CHECK_TOKENIZERS_LIB)" \
		$(GO) build $(LDFLAGS) -tags onnx -o $(BIN_DIR)/kapi-check ./cmd/kapi-check

test-check-plugin: ## Run kapi-check pure-Go tests (protocol + vec + model cache)
	cd plugins/check && GOWORK=off $(GO) test ./...

# Package a signed-ready kapi-check distribution tarball for the HOST platform:
# builds kapi-check -tags onnx, bundles the onnxruntime shared lib at lib/<name>
# beside the binary (so an installed plugin needs no KAPI_CHECK_ORT_LIB), and
# emits kapi-check_<version>_<os>_<arch>.tar.gz under $(BIN_DIR)/check-dist.
# Needs the same two native deps as build-check-plugin-onnx:
#   CHECK_TOKENIZERS_LIB  dir containing libtokenizers.a (linked at build time)
#   CHECK_ORT_DIR         onnxruntime dir written by scripts/fetch-onnxruntime.sh
#                         (its shared lib is bundled into the tarball)
# The release matrix (.github/workflows/release-check.yml) runs the underlying
# script per platform; this target is the local equivalent.
package-check-plugin: ## Package a kapi-check distribution tarball for the host platform (CGO; needs CHECK_TOKENIZERS_LIB + CHECK_ORT_DIR)
	@test -n "$(CHECK_TOKENIZERS_LIB)" || { echo "set CHECK_TOKENIZERS_LIB to the dir containing libtokenizers.a"; exit 1; }
	@test -n "$(CHECK_ORT_DIR)" || { echo "set CHECK_ORT_DIR to the extracted onnxruntime release dir"; exit 1; }
	scripts/package-check-plugin.sh \
		--version "$(VERSION)" \
		--ort-dir "$(CHECK_ORT_DIR)" \
		--tokenizers-lib "$(CHECK_TOKENIZERS_LIB)" \
		--out-dir "$(BIN_DIR)/check-dist"

# ── Kapi Desktop ────────────────────────────────────────────────────────────

# Node 22 requires --experimental-strip-types to load vite.config.ts natively.
export NODE_OPTIONS := --experimental-strip-types

KAPI_DESKTOP_DIR := apps/kapi-desktop

build-kapi-desktop: kapi-desktop-frontend-build ## Build the Kapi Desktop app
	cd $(KAPI_DESKTOP_DIR) && wails3 build

# Only the plugin set is pinned — KAPI_NO_PROJECT stays unset, so dev mode
# still opens real projects (and the sample projects) under your real config
# and keychain, the way a real user would. Without this, the app picks up
# whatever plugins happen to be installed on this machine (Homebrew, a stray
# $KAPI_PLUGINS_DIR left over from something else, …), so what dev mode can
# exercise varies by developer and by day. .dev-plugins/ starts empty
# (gitignored); place a plugin's install directory in it to test against.
#
# The workspace is one of its own too, in .dev-data/ (gitignored), because a
# development build does not open yours. Export KAPI_DATA_DIR to use another
# directory, or KAPI_ALLOW_DEV_BUILD=1 to work in your own workspace.
KAPI_DESKTOP_DEV_ENV := KAPI_PLUGINS_DIR_ONLY=1 KAPI_PLUGINS_DIR=$(CURDIR)/$(KAPI_DESKTOP_DIR)/.dev-plugins \
	$(if $(KAPI_DATA_DIR)$(KAPI_ALLOW_DEV_BUILD),,KAPI_DATA_DIR=$(CURDIR)/$(KAPI_DESKTOP_DIR)/.dev-data)

kapi-desktop-dev: kapi-desktop-frontend-deps ## Run Kapi Desktop in dev mode (hot reload), with a workspace of its own
	@mkdir -p $(KAPI_DESKTOP_DIR)/.dev-plugins
	cd $(KAPI_DESKTOP_DIR) && $(KAPI_DESKTOP_DEV_ENV) wails3 dev

regen-kapimart-sample: build ## Regenerate the KapiMart sample's history (targets, content memory, unit-state ledger)
	@./apps/kapi-desktop/backend/sample/gen/regenerate.sh

regen-compass-sample: build ## Regenerate the Compass sample's decision record so each decision carries its source basis
	@./scripts/regen-compass-state.sh

# The timeout covers the KapiMart tests under -race: each one syncs the sample's
# store, and a sync runs a recycle pass (a convergence pass over every file and
# target language) before the checks run over the targets it wrote. That pass
# is goroutine- and SQLite-heavy, which the race detector slows several times
# over, so the package needs well over two minutes on a CI runner.
kapi-desktop-test: i18n-catalogs ## Run Kapi Desktop Go backend tests
	cd $(KAPI_DESKTOP_DIR) && $(GOTEST_BASE) ./backend/... -count=1 -timeout 300s

# `go test ./backend/...` compiles only the backend, but golangci-lint compiles
# the whole module — including main.go, whose `//go:embed all:frontend/dist`
# resolves against a Vite build that no lint run performs. A fresh clone has no
# such directory, so the module fails at typecheck and every linter is skipped
# before it reads a line. The linter never reads the embedded bytes, so a
# placeholder file satisfies it; an existing real build is left alone.
#
# The gettext MO catalogs core/i18n embeds are the same shape of build output,
# which is what the i18n-catalogs prerequisite covers. Both are prerequisites
# rather than a note in a runbook, so `make kapi-desktop-lint` works from a
# clean checkout and the CI job below reuses the same definition.
kapi-desktop-lint-deps: i18n-catalogs $(KAPI_DESKTOP_DIR)/frontend/dist/index.html ## Materialize the desktop backend's embedded files

kapi-desktop-lint: kapi-desktop-lint-deps ## Run golangci-lint over the Kapi Desktop Go backend
ifdef GOLANGCI_LINT
	$(TAGMATRIX_LINT) $(GO_LINT_DESKTOP)
else
	@echo "golangci-lint not installed. Run 'make tools' to install."
endif

# ── Wails bindings (committed AND regenerated at release) ───────────────────
# Both desktop apps commit their generated bindings (.gitignore re-includes them
# with `!`) *and* regenerate them during release.yml / release-bowrain.yml. Two
# copies of one generated artifact drift, and nothing in the ordinary build
# notices: the shipped app gets fresh bindings while local dev, `wails3 dev` and
# the CI typecheck all build against the committed copy.
#
# Bindings are a static analysis of the service API, so the output is invariant
# to the -ldflags content, to CGO_ENABLED, and to the wails3 CLI version — all
# three verified byte-identical on both apps. That is what makes a byte gate
# honest, and it is also why the release steps' cgo-on generation and this
# cgo-off generation agree despite differing.
#
# Hence no version stamp is threaded here, and cgo is off: with it on, the ICU
# cgo packages compile during the analysis, which is what got the kapi-desktop
# generator SIGTERM'd on a CI runner (852 packages, ~46s cold vs ~6s).
# release.yml already ran bindings cgo-off on Windows for the same reason, noting
# the surface is cgo-independent.
#
# Unlike the release steps this deliberately does NOT run `go mod tidy`, which
# would mutate go.mod/go.sum and collide with the `tidy-check` gate.
#
# The release workflows carry their own copy of this invocation, because their
# desktop matrix includes Windows runners where `make` is not reliably on PATH.
# They install the CLI through the same script as `make wails3-cli`.
#
# With cgo off the generator cannot see the symbols Wails defines in its own
# cgo files and warns about each one. scripts/wails-generate.sh counts those
# and fails on a warning about any other package, which would mean a bound type
# of ours did not resolve.
WAILS_BINDINGS_ENV   := CGO_ENABLED=0
WAILS_BINDINGS_FLAGS := -f "-tags production,fts5 -trimpath -buildvcs=false -ldflags=\"\"" -clean=true
BOWRAIN_DESKTOP_DIR  := bowrain/apps/bowrain

# Install the wails3 CLI at the exact Wails version the apps build against, so
# the generator can never disagree with the library. scripts/install-wails3.sh
# reads the version from the two go.mod files that require Wails and refuses to
# go on when they disagree: one CLI on PATH serves both desktop apps. It reads
# the files and does not ask `go list -m`, which inside the workspace reports
# the version go.work unified, so the two would always look identical.
wails3-cli: ## Install the wails3 CLI pinned to the wails version both desktop apps require
	@GO="$(GO)" ./scripts/install-wails3.sh

kapi-desktop-bindings: i18n-catalogs ## Regenerate the committed Kapi Desktop Wails bindings + wbridge id map
	cd $(KAPI_DESKTOP_DIR) && $(WAILS_BINDINGS_ENV) $(CURDIR)/scripts/wails-generate.sh wails3 generate bindings $(WAILS_BINDINGS_FLAGS)
	cd $(KAPI_DESKTOP_DIR)/frontend && node scripts/gen-wails-id-map.mjs

bowrain-desktop-bindings: i18n-catalogs ## Regenerate the committed Bowrain Desktop Wails bindings + wbridge id map
	cd $(BOWRAIN_DESKTOP_DIR) && $(WAILS_BINDINGS_ENV) $(CURDIR)/scripts/wails-generate.sh wails3 generate bindings $(WAILS_BINDINGS_FLAGS)
	cd $(BOWRAIN_DESKTOP_DIR)/frontend && node scripts/gen-wails-id-map.mjs

wails-bindings: kapi-desktop-bindings bowrain-desktop-bindings ## Regenerate both desktop apps' committed Wails bindings

# Node-only semantic gate: proves each JS wrapper name and the id it passes to
# $Call.ByID are a consistent pair (recomputing Wails' own fnv32a(FQN)), that the
# wbridge id maps are app.js's projection, and that every name kapi-desktop
# dispatches through `call("Name")` is actually exported. No Go toolchain, ~0.1s
# — so it rides along in the cheap frontend job for both apps.
check-wails-bindings: ## Gate: Wails wrapper/id pairing, id maps, and call-name reachability (both desktop apps)
	node scripts/check-wails-bindings.mjs

# Byte-drift gates: regenerate and fail if the committed copy differs. These need
# the Go toolchain and the wails3 CLI (see wails3-cli), so they run in the
# path-gated desktop jobs that already set Go up — no C toolchain or libicu-dev,
# since generation is cgo-off. `git diff` alone misses a *new* generated file, so
# untracked output under bindings/ fails too — that is exactly how the memory/ +
# terms/ package rename slipped through in the first place.
check-kapi-desktop-bindings: kapi-desktop-bindings ## Drift gate: committed Kapi Desktop bindings regenerate identically
	git diff --exit-code $(KAPI_DESKTOP_DIR)/frontend/bindings \
		$(KAPI_DESKTOP_DIR)/frontend/src/demo/wails-id-map.generated.json
	@untracked="$$(git ls-files --others --exclude-standard $(KAPI_DESKTOP_DIR)/frontend/bindings)"; \
	if [ -n "$$untracked" ]; then \
		echo "check-kapi-desktop-bindings: regeneration produced untracked files (commit them):"; \
		echo "$$untracked" | sed 's/^/  /'; \
		exit 1; \
	fi
	@echo "check-kapi-desktop-bindings: committed bindings match the Go backend"

check-bowrain-desktop-bindings: bowrain-desktop-bindings ## Drift gate: committed Bowrain Desktop bindings regenerate identically
	git diff --exit-code $(BOWRAIN_DESKTOP_DIR)/frontend/bindings \
		$(BOWRAIN_DESKTOP_DIR)/frontend/src/demo/wails-id-map.generated.json
	@untracked="$$(git ls-files --others --exclude-standard $(BOWRAIN_DESKTOP_DIR)/frontend/bindings)"; \
	if [ -n "$$untracked" ]; then \
		echo "check-bowrain-desktop-bindings: regeneration produced untracked files (commit them):"; \
		echo "$$untracked" | sed 's/^/  /'; \
		exit 1; \
	fi
	@echo "check-bowrain-desktop-bindings: committed bindings match the Go backend"

kapi-desktop-frontend-deps: ## Install Kapi Desktop frontend dependencies
	cd $(KAPI_DESKTOP_DIR)/frontend && vp install

kapi-desktop-frontend-dev: kapi-desktop-frontend-deps ## Start Kapi Desktop frontend dev server
	cd $(KAPI_DESKTOP_DIR)/frontend && vp dev --port 5174 --strictPort

kapi-desktop-frontend-build: kapi-desktop-frontend-deps ## Build Kapi Desktop frontend for production
	cd $(KAPI_DESKTOP_DIR)/frontend && vp build
	$(MAKE) check-kapi-desktop-bundle

# The production bundle is the only place a chunk cycle shows: a typecheck and
# a jsdom test never evaluate the chunks the build emits, and the desktop's
# lazy bindings import turns a chunk that fails to load into null from every
# backend call, so the app renders with empty lists and no error.
check-kapi-desktop-bundle: ## Guard: the Kapi Desktop production bundle loads its Wails bindings (build the frontend first)
	node scripts/check-desktop-bundle.mjs $(KAPI_DESKTOP_DIR)/frontend/dist ListWorkspaceProjects

check-bowrain-desktop-bundle: ## Guard: the Bowrain Desktop production bundle loads its Wails bindings (build the frontend first)
	node scripts/check-desktop-bundle.mjs bowrain/apps/bowrain/frontend/dist ProxyRequest \
		bowrain/apps/bowrain/frontend/bindings/github.com/neokapi/neokapi/bowrain/apps/bowrain/backend/app.js

kapi-desktop-frontend-test: kapi-desktop-frontend-deps ## Run Kapi Desktop frontend tests
	cd $(KAPI_DESKTOP_DIR)/frontend && vp test

kapi-desktop-frontend-check: kapi-desktop-frontend-deps ## Lint + format + typecheck Kapi Desktop frontend
	cd $(KAPI_DESKTOP_DIR)/frontend && vp run check

# Invoke the neokapi-i18n CLI by its built entrypoint rather than `vpx neokapi-i18n`,
# which resolves the bin via the workspace and falls back to an npm fetch (404)
# in a fresh CI checkout where the bin isn't linked. node-on-dist is environment
# independent — it only needs the package built (the i18n-react-build prereq).
NEOKAPI_I18N_CLI := node $(CURDIR)/packages/i18n-react/dist/cli.js

i18n-react-build: ## Build @neokapi/i18n-react (runtime + vite plugin + CLI) into dist/
	cd packages/i18n-react && vp run build

# ── Multilingual surfaces (the dogfood loop) ─────────────────────────────────
#
# The repo dogfoods kapi through the root kapi.yaml recipe, which declares
# every surface as a content collection with a `target:` template. Bringing all
# of them up to date is one kapi verb between two build stages:
#
#   l10n-extract    source strings out of React and Go source    — kapi cannot
#   l10n-converge   the whole recipe, one `kapi up`              — the loop
#   l10n-compile    catalogs into shippable runtime dictionaries — kapi cannot
#
# The extractors and the catalog compilers stay outside the recipe, because a
# recipe may not name a subprocess (AD-038: "a recipe is trusted" is the
# assumption execution trust exists to disprove). Everything between them is
# one `kapi up`, over the context `l10n-context-import` put in the workspace
# store: it re-extracts the block store from the working tree, runs the
# recipe's flow over every collection and locale, and writes the targets. The
# import is a prerequisite of every stage that reads that context, so a clone
# converges from what git carries. There are no per-surface
# targets, because a per-surface target would be a hand-rolled subset of what
# the recipe already declares; `kapi up --plan` reports the pending work per
# (collection, locale) without running anything, and `kapi up --passes 1` is a
# single pass for a quick iteration.
#
# `make l10n` runs all three. `make l10n-build` runs the two build stages with no
# loop between them, and `make l10n-verify` runs that and fails if a
# BUILD-DERIVED artifact moved — a generated-vs-source gate over the tier that
# is a function of committed source alone. The target-language tier is the
# loop's: reported by `make l10n-report`, gated by nothing, because pending
# target work is normal and must never fail a build (CLAUDE.md, "Target-language
# drift").
#
# The `l10n-*` names are retained spellings on a developer-facing internal
# surface; the concept is the repo's own multilingual content.

L10N_LANGS := qpa

# Languages the recipe lists under frozen_languages (kapi.yaml). Nothing is
# drafted for them, but a pull still rewrites their committed files so they
# follow the source, so their loop output is owned like a drafted language's.
# Keep this in step with kapi.yaml.
L10N_FROZEN_LANGS := nb

# Every language whose committed files the loop writes: the gate's owned set,
# its content checks and the collapse check read this list.
L10N_OWNED_LANGS := $(L10N_LANGS) $(L10N_FROZEN_LANGS)

# The convergence stage binds the dogfood project deliberately — it is the one
# workflow the isolation contract in CLAUDE.md carves out — so it does NOT set
# KAPI_NO_PROJECT. It does pin the venue: in an install that carries
# kapi-bowrain, `kapi up` dispatches the loop to the server, and `make l10n`
# would stop being the local, credential-free pass over the committed context
# that a developer, a fresh clone and the derived-artifact gate all depend on.
# Discovering no plugins is what keeps the venue local; the nightly
# (converge-content.yml) is where the server venue runs, deliberately.
#
# bin/kapi is a development build, which does not open your workspace, so the
# loop has a data root of its own. l10n-context-import fills it from Bowrain.
KAPI_LOOP_DATA_DIR ?= $(or $(KAPI_DATA_DIR),$(KAPI_ISO_DIR)/loop-data/kapi)
KAPI_LOOP_ENV := KAPI_PLUGINS_DIR_ONLY=1 KAPI_DATA_DIR=$(KAPI_LOOP_DATA_DIR)

KAPI_DESKTOP_FRONTEND := $(KAPI_DESKTOP_DIR)/frontend
BOWRAIN_APP_DIR       := bowrain/packages/app
EMAILS_DIR            := bowrain/emails
LANDING_DIR           := bowrain/web/landing

# These flags and each package's own `extract` script are one definition in two
# places, so `check-extract-fixtures` compares them: a surface with a package
# script must be invoked with the same flag set from either side.
#
# An --ignore is a glob `fs/promises.glob` matches against the path it yields —
# `../` prefix and all — and `**` does not match a leading `..` segment. A bare
# `**/…` ignore therefore fires only for --src roots that are themselves
# unprefixed, and is dead for every `../`-prefixed root. So the exclude set is
# spelled once per distinct prefix among a surface's roots: $(call
# src-ignores,<prefix>) is one rooted copy, and a surface passes every prefix
# its --src flags use.
#
# What the set excludes is fixtures — tests and stories. Their strings are not
# product copy: extracted, they ship in the runtime catalogs and reach the
# translate stage as if a human had written them for users.
src-ignores = --ignore "$(1)**/*.stories.tsx" --ignore "$(1)**/*.test.tsx" --ignore "$(1)**/*.test.ts" --ignore "$(1)**/*.d.ts" --ignore "$(1)**/__tests__/**" --ignore "$(1)**/stories/**"
# The bowrain surfaces also keep their `demo/` fixture trees out.
bowrain-ui-ignores = $(call src-ignores,$(1)) --ignore "$(1)**/demo/**"

# One variable per surface, and the extract targets below run exactly these —
# so `l10n-extract-globs` can hand the whole set to the fixture guard and be
# checking what the pipeline actually scans.
KAPI_DESKTOP_EXTRACT_SRC := --src "src/**/*.{ts,tsx,jsx}" --src "../../../packages/ui/src/**/*.{ts,tsx}" --src "../../../packages/flow-editor/src/**/*.{ts,tsx}" --src "../../../packages/status-views/src/**/*.{ts,tsx}" --src "../../../packages/context-explorer/src/**/*.{ts,tsx}" --src "../../../packages/context-atlas/src/**/*.{ts,tsx}" --src "../../../packages/concept-ui/src/**/*.{ts,tsx}" --src "../../../packages/project-screens/src/**/*.{ts,tsx}" --src "../../../packages/editor/src/**/*.{ts,tsx}" $(call src-ignores,) $(call src-ignores,../../../)
BOWRAIN_UI_IGNORES        := $(call bowrain-ui-ignores,)
BOWRAIN_APP_EXTRACT_SRC   := --src "src/**/*.{ts,tsx,jsx}" --src "../ui/src/**/*.{ts,tsx}" --src "../../apps/web/src/**/*.{ts,tsx}" --src "../../apps/bowrain/frontend/src/**/*.{ts,tsx}" --src "../../../packages/ui/src/**/*.{ts,tsx}" --src "../../../packages/context-explorer/src/**/*.{ts,tsx}" --src "../../../packages/concept-ui/src/**/*.{ts,tsx}" --src "../../../packages/project-screens/src/**/*.{ts,tsx}" --src "../../../packages/editor/src/**/*.{ts,tsx}" $(BOWRAIN_UI_IGNORES) $(call bowrain-ui-ignores,../) $(call bowrain-ui-ignores,../../) $(call src-ignores,../../../)
# ctrl scans only its own src/, so the unprefixed set is whole.
BOWRAIN_SHELL_EXTRACT_SRC := --src "src/**/*.{ts,tsx,jsx}" $(BOWRAIN_UI_IGNORES)
EMAILS_EXTRACT_SRC        := --src "src/*.tsx" --ignore "src/*.stories.tsx" --ignore "src/storybook-decorator.tsx"
LANDING_EXTRACT_SRC       := --src "src/**/*.{ts,tsx,jsx}" $(call src-ignores,)
# The mobile app's files that hold UI text, so the catalog holds the strings
# the Metro transform looks up. Each entry is a glob: an Expo Router segment
# such as [ws] is spelled [[]ws[]], since a bare [ws] is a character class and
# matches no file.
BOWRAIN_MOBILE_EXTRACT_SRC := \
	--src "src/app/(tabs)/(context)/_layout.tsx" \
	--src "src/app/(tabs)/(context)/context.tsx" \
	--src "src/app/(tabs)/(context)/explore/[[]ws[]]/[[]project[]]/node.tsx" \
	--src "src/app/(tabs)/(context)/explore/[[]ws[]]/[[]project[]]/period.tsx" \
	--src "src/app/(tabs)/(context)/pinned/[[]ws[]]/[[]project[]]/[[]cid[]].tsx" \
	--src "src/app/(tabs)/(context)/pinned/[[]ws[]]/[[]project[]]/preview.tsx" \
	--src "src/app/(tabs)/(home)/[[]ws[]]/[[]project[]]/index.tsx" \
	--src "src/app/(tabs)/(home)/[[]ws[]]/index.tsx" \
	--src "src/app/(tabs)/(home)/_layout.tsx" \
	--src "src/app/(tabs)/(home)/activity/[[]ws[]]/[[]project[]]/[[]entry[]].tsx" \
	--src "src/app/(tabs)/(home)/activity/[[]ws[]]/[[]project[]]/touched.tsx" \
	--src "src/app/(tabs)/(home)/workspaces.tsx" \
	--src "src/app/(tabs)/_layout.tsx" \
	--src "src/app/(tabs)/content/_layout.tsx" \
	--src "src/app/(tabs)/content/index.tsx" \
	--src "src/app/(tabs)/review/_layout.tsx" \
	--src "src/app/(tabs)/review/index.tsx" \
	--src "src/app/(tabs)/settings/_layout.tsx" \
	--src "src/app/(tabs)/settings/index.tsx" \
	--src "src/app/(tabs)/settings/name.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/[[]locale[]].tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/context.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/coordinates.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/languages.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/pin.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/plan.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/reviewed.tsx" \
	--src "src/app/[[]ws[]]/[[]project[]]/why.tsx" \
	--src "src/app/_layout.tsx" \
	--src "src/app/review-languages.tsx" \
	--src "src/app/server.tsx" \
	--src "src/app/sign-in.tsx" \
	--src "src/components/ActionBar.tsx" \
	--src "src/components/CoAuthoredToggle.tsx" \
	--src "src/components/CodeChip.tsx" \
	--src "src/components/ContextCard.tsx" \
	--src "src/components/ContextSession.tsx" \
	--src "src/components/ContextSheet.tsx" \
	--src "src/components/CoordinatesTreemap.tsx" \
	--src "src/components/DecisionNotices.tsx" \
	--src "src/components/DecisionRow.tsx" \
	--src "src/components/DecisionStorage.tsx" \
	--src "src/components/FixSheet.tsx" \
	--src "src/components/Grouped.tsx" \
	--src "src/components/InContextView.tsx" \
	--src "src/components/KeptCorrection.tsx" \
	--src "src/components/List.tsx" \
	--src "src/components/LivePreview.tsx" \
	--src "src/components/OfflineLine.tsx" \
	--src "src/components/OnlineOnly.tsx" \
	--src "src/components/OriginSheet.tsx" \
	--src "src/components/PageSections.tsx" \
	--src "src/components/PagesList.tsx" \
	--src "src/components/ProjectPicker.tsx" \
	--src "src/components/ReadOnly.tsx" \
	--src "src/components/ReadingToggle.tsx" \
	--src "src/components/RetryButton.tsx" \
	--src "src/components/ReviewCard.tsx" \
	--src "src/components/ReviewRuns.tsx" \
	--src "src/components/RuleExamples.tsx" \
	--src "src/components/RunEditor.tsx" \
	--src "src/components/Skeleton.tsx" \
	--src "src/components/Spinner.tsx" \
	--src "src/components/SplitLayout.tsx" \
	--src "src/components/SwipeCard.tsx" \
	--src "src/components/RunText.tsx" \
	--src "src/components/TermSheet.tsx" \
	--src "src/components/UndoSnackbar.tsx" \
	--src "src/components/UpdateBanner.tsx" \
	--src "src/components/WordingFields.tsx" \
	--src "src/components/content/DocumentList.tsx" \
	--src "src/components/content/LanguageList.tsx" \
	--src "src/components/content/OpeningDocument.tsx" \
	--src "src/components/explore/BlockPage.tsx" \
	--src "src/components/explore/DecisionPage.tsx" \
	--src "src/components/explore/DocumentScreen.tsx" \
	--src "src/components/explore/DocumentView.tsx" \
	--src "src/components/explore/ExploreMap.tsx" \
	--src "src/components/explore/LensView.tsx" \
	--src "src/components/explore/NodeShelves.tsx" \
	--src "src/components/explore/PinButton.tsx" \
	--src "src/components/explore/PinnedCollections.tsx" \
	--src "src/components/explore/ProjectMap.tsx" \
	--src "src/components/explore/ShareActions.tsx" \
	--src "src/components/explore/SliceViews.tsx" \
	--src "src/components/explore/TermPage.tsx" \
	--src "src/components/explore/VoicePage.tsx" \
	--src "src/components/explore/WhyRows.tsx" \
	--src "src/components/explore/parts.tsx" \
	--src "src/components/passage/MarkSheet.tsx" \
	--src "src/components/passage/UnitText.tsx" \
	--src "src/components/feed/FeedCard.tsx" \
	--src "src/components/feed/FeedList.tsx" \
	--src "src/components/feed/Preview.tsx" \
	--src "src/components/feed/ReviewDecisions.tsx" \
	--src "src/components/feed/TouchedLink.tsx" \
	--src "src/components/home/ActivityStrip.tsx" \
	--src "src/components/home/HomeCards.tsx" \
	--src "src/components/home/NextUpCard.tsx" \
	--src "src/components/home/Overview.tsx" \
	--src "src/components/home/PlanCard.tsx" \
	--src "src/components/home/ReviewMix.tsx" \
	--src "src/components/home/parts.tsx" \
	--src "src/components/review/CardTexts.tsx" \
	--src "src/components/review/ContextChangeCard.tsx" \
	--src "src/components/review/ContextChanges.tsx" \
	--src "src/components/review/LanguageCollections.tsx" \
	--src "src/lib/contextOrigin.ts" \
	--src "src/lib/feed.ts" \
	--src "src/lib/labels.ts" \
	--src "src/lib/languages.ts" \
	--src "src/lib/passageWords.ts" \
	--src "src/lib/readOnly.ts" \
	--src "src/lib/serverError.ts" \
	--src "src/lib/signOut.ts" \
	--src "src/lib/where.ts"

# A surface whose own wrapper components render translatable text carries a
# componentMap in a neokapi-i18n.config.json, and *both* halves of the pipeline
# have to read it: the vite transform imports the file unconditionally, while
# the extract CLI only sees it when handed --config. A key is a hash over the
# resolved JSX path, so a map present on one side only produces catalog keys the
# running app never asks for — the string is extracted, translated, compiled and
# then silently unresolvable. Surfaces with no such config pass no flag.
KAPI_DESKTOP_EXTRACT_CONFIG  := --config neokapi-i18n.config.json
BOWRAIN_APP_EXTRACT_CONFIG   := --config neokapi-i18n.config.json
# ctrl has its own config, which holds the app's componentMap (ctrl's config
# test checks that) and none of the app's render-location settings.
BOWRAIN_CTRL_EXTRACT_CONFIG  := --config neokapi-i18n.config.json
EMAILS_EXTRACT_CONFIG        := --config neokapi-i18n.config.json
LANDING_EXTRACT_CONFIG       :=

# The directory every recorded source path is relative to, for the two surfaces
# whose --src roots reach outside their own package.
#
# Left to the working directory, a catalog records its source as
# `../../apps/bowrain/frontend/src/App.tsx` — a path that names a real file only
# to someone who knows which directory the extract ran in. bowrain, holding the
# catalog and not the checkout, does not: it showed a reviewer a row reading
# `apps/bowrain/frontend/src/App.kbf.json`, which looks like a repository path
# and is not one. Declared at the repository root the same file records as
# `bowrain/apps/bowrain/frontend/src/App.tsx`, which means the same thing read
# from anywhere.
#
# This is the document's IDENTITY as well as what a reviewer reads — it spells
# every block id under it — so moving a root re-keys that surface's catalogs and
# its stored blocks. Declare it once and leave it: see
# docs/internals/l10n-ci.md.
#
# ctrl, emails and landing scan only their own `src/`, where the working
# directory is already the root, so they declare nothing and record what they
# always did.
KAPI_DESKTOP_SOURCE_ROOT := ../../..
BOWRAIN_APP_SOURCE_ROOT  := ../../..

# Where each extract target records its warnings, one JSON file per surface, for
# the baseline ratchet in scripts/check-extract-warnings.mjs. Gitignored.
L10N_WARNINGS_DIR := $(CURDIR)/.extract-warnings

# The whole argv each extract target runs, so `l10n-extract-globs` prints the
# real invocation and the guard checks what the pipeline actually does.
KAPI_DESKTOP_EXTRACT_FLAGS  := $(KAPI_DESKTOP_EXTRACT_CONFIG) --out i18n/ --source-root $(KAPI_DESKTOP_SOURCE_ROOT) --target-locale qps $(KAPI_DESKTOP_EXTRACT_SRC)
BOWRAIN_APP_EXTRACT_FLAGS   := $(BOWRAIN_APP_EXTRACT_CONFIG) --out i18n/ --source-root $(BOWRAIN_APP_SOURCE_ROOT) --target-locale qps $(BOWRAIN_APP_EXTRACT_SRC)
BOWRAIN_CTRL_EXTRACT_FLAGS  := $(BOWRAIN_CTRL_EXTRACT_CONFIG) --out i18n/ --target-locale qps $(BOWRAIN_SHELL_EXTRACT_SRC)
EMAILS_EXTRACT_FLAGS        := $(EMAILS_EXTRACT_CONFIG) --out i18n/ --target-locale qps $(EMAILS_EXTRACT_SRC)
LANDING_EXTRACT_FLAGS       := $(LANDING_EXTRACT_CONFIG) --out i18n/ --target-locale qps $(LANDING_EXTRACT_SRC)
BOWRAIN_MOBILE_EXTRACT_FLAGS := --config neokapi-i18n.config.json --out i18n/ --target-locale qps $(BOWRAIN_MOBILE_EXTRACT_SRC)

# Every surface whose source catalogs are per-file .kbf.json under <dir>/i18n
# and whose targets land in <dir>/i18n-<lang>. The pseudo-translation pass and
# the recipe's collections both key off this shape, so it is one list.
BOWRAIN_MOBILE_DIR := bowrain/mobile
L10N_KBF_DIRS := $(KAPI_DESKTOP_FRONTEND) $(BOWRAIN_APP_DIR) bowrain/apps/ctrl $(EMAILS_DIR) $(LANDING_DIR) $(BOWRAIN_MOBILE_DIR)

# The landing page is the one entry in that list whose qps build is PUBLISHED
# (bowrain.cloud/qps/) rather than read locally by a developer. It takes its
# marker setting from the recipe, the way the docs sites do; every other surface
# keeps the ▒ brackets, because there they are how an untranslated string is
# spotted at a glance.
L10N_KBF_PROBE_DIRS := $(filter-out $(LANDING_DIR) $(BOWRAIN_MOBILE_DIR),$(L10N_KBF_DIRS))

# The mobile app keeps its react-i18next catalogs (en.json, nb.json) in i18n/
# while its screens move (#4364), and a directory walk over i18n/ reads those
# instead of the extracted catalogs below them. Its probe reads the extracted
# tree alone.
BOWRAIN_MOBILE_KBF := $(BOWRAIN_MOBILE_DIR)/i18n/src

# <surface dir>:<compile output, relative to it>. The bowrain app compiles the
# one catalog tree into both shells that render it.
L10N_COMPILE_TARGETS := \
	$(KAPI_DESKTOP_FRONTEND):public/translations \
	$(BOWRAIN_APP_DIR):../../apps/web/public/translations \
	$(BOWRAIN_APP_DIR):../../apps/bowrain/frontend/public/translations \
	bowrain/apps/ctrl:public/translations \
	$(EMAILS_DIR):translations \
	$(LANDING_DIR):translations \
	bowrain/mobile:translations

# The committed artifacts this pipeline owns, in two tiers told apart by what
# each is a function of.
#
# BUILD-DERIVED (L10N_DERIVED) — committed source alone. The two generated
# inventories the extract stage writes out of the Go registries and the cobra
# command tree; the English email renders; and the committed `qps` probe tier,
# which is a mechanical expansion of the extracted source catalogs and is then
# compiled like any other locale. Nothing here passes through the project store,
# so regenerating it must reproduce it byte for byte, and l10n-verify checks it.
# The app surfaces' qps dictionaries are in neither tier: they are build output
# that each app regenerates (`make app-qps`), so git carries none of them.
#
# LOOP-OWNED (L10N_LOOP_OWNED) — the target-language tier `kapi up` writes out
# of the project store, which holds the union of what git carries and what a
# venue pull brought home. A byte gate over it would require a checkout with no
# server to reproduce wording a reviewer approved on one, and would overwrite
# that wording the moment it could not. So this tier carries no byte gate.
#
# It is not ungated. What cannot be asserted about it is that it reproduces;
# what can be asserted is that what was written in it is sound — it parses, it
# carries its source's placeholders, and it did not translate a machine
# identifier the recipe never declared translatable. `make l10n-content-check`
# reads the committed tier, `scripts/check-loop-output.sh` refuses a run whose
# output fails, and l10n-collapse-check still asserts existence. Coverage stays
# reported and never gated (`make l10n-report`), because a string the target
# does not carry falls back to its source, which is pending work.
#
# The compiled runtime dictionaries split the same way, and by the same rule:
# `translations/qps.json` is compiled from the pseudo expansion of the source
# catalogs, `translations/<lang>.json` from what the loop materialized. The
# landing page's qps dictionary keeps the compiler under the byte gate, so a
# compiler change still surfaces as drift.
#
# Two entries are git magic pathspecs, and they are kept OUT of the plain lists
# because the two contexts that consume them need opposite quoting. A Make
# recipe is a /bin/sh command string, where bare parentheses are a syntax error
# — there the pathspec must be single-quoted (the *_SH variants). The
# path-printing targets feed scripts that build an argv array, where quote
# characters would reach git literally — they get the bare form. Every consumer
# therefore appends the spec it needs to the plain list.
L10N_SIDECAR_SPEC       := :(glob)harness/demos/*/demo.*.yaml
L10N_SIDECAR_SPEC_SH    := ':(glob)harness/demos/*/demo.*.yaml'
# `*` in a git glob pathspec does not cross a `/`, so this is the English
# renders at the top of the directory and none of the per-locale trees below it.
L10N_MAIL_RENDER_SPEC    := :(glob)bowrain/mailer/templates/*.html
L10N_MAIL_RENDER_SPEC_SH := ':(glob)bowrain/mailer/templates/*.html'

L10N_DERIVED := \
	core/i18n/builtins/metadata.json \
	host/telemetry/names.json \
	host/i18n/commands.json \
	core/i18n/catalogs/qps.json \
	host/i18n/catalogs/qps.json \
	scripts/gen-refs/nativedocs/qps \
	packages/reference-data/data/qps \
	bowrain/mailer/subjects/qps.json \
	$(LANDING_DIR)/translations/qps.json \
	$(LANDING_DIR)/head/qps.json \
	bowrain/mailer/templates/qps

# One locale's committed loop output. The Go catalog directories contribute
# their <lang>.json — the compiled <lang>.mo beside them is gitignored build
# output, which every untracked scan here skips because it honours .gitignore.
L10N_LOOP_LOCALE = core/i18n/catalogs/$(1).json host/i18n/catalogs/$(1).json \
	bowrain/mailer/subjects/$(1).json \
	$(KAPI_DESKTOP_FRONTEND)/public/translations/$(1).json \
	bowrain/apps/web/public/translations/$(1).json \
	bowrain/apps/bowrain/frontend/public/translations/$(1).json \
	bowrain/apps/ctrl/public/translations/$(1).json \
	$(LANDING_DIR)/translations/$(1).json \
	bowrain/mobile/translations/$(1).json \
	bowrain/mailer/templates/$(1) \
	scripts/gen-refs/nativedocs/$(1) \
	packages/reference-data/data/$(1)

L10N_LOOP_CATALOGS := $(foreach lang,$(L10N_OWNED_LANGS),$(call L10N_LOOP_LOCALE,$(lang)))

# Stage 1: extract.
# The source side only. Deliberately never the target side: a push and a build
# both need the source catalogs, and target drift must never gate either.

kapi-desktop-extract: kapi-desktop-frontend-deps i18n-react-build ## Extract Kapi Desktop UI strings → i18n/ (per-file .kbf.json)
	cd $(KAPI_DESKTOP_FRONTEND) && $(NEOKAPI_I18N_CLI) extract $(KAPI_DESKTOP_EXTRACT_FLAGS) --warnings-json $(L10N_WARNINGS_DIR)/kapi-desktop.json

bowrain-app-extract: i18n-react-build ## Extract bowrain app+ui+shell strings → bowrain/packages/app/i18n/
	cd $(BOWRAIN_APP_DIR) && $(NEOKAPI_I18N_CLI) extract $(BOWRAIN_APP_EXTRACT_FLAGS) --warnings-json $(L10N_WARNINGS_DIR)/bowrain-app.json

bowrain-web-render-locations: i18n-react-build ## Record where the bowrain web app's strings render (needs the local stack) → the map renderLocations names
	cd bowrain/apps/web && vpx playwright test --config playwright.locations.config.ts

bowrain-ctrl-extract: i18n-react-build ## Extract ctrl admin-app strings → bowrain/apps/ctrl/i18n/
	cd bowrain/apps/ctrl && $(NEOKAPI_I18N_CLI) extract $(BOWRAIN_CTRL_EXTRACT_FLAGS) --warnings-json $(L10N_WARNINGS_DIR)/bowrain-ctrl.json

emails-frontend-deps: ## Install transactional-email template dependencies
	cd $(EMAILS_DIR) && vp install

emails-extract: emails-frontend-deps i18n-react-build ## Extract transactional-email strings → bowrain/emails/i18n/
	cd $(EMAILS_DIR) && $(NEOKAPI_I18N_CLI) extract $(EMAILS_EXTRACT_FLAGS) --warnings-json $(L10N_WARNINGS_DIR)/bowrain-emails.json

landing-frontend-deps: ## Install landing page dependencies
	cd $(LANDING_DIR) && vp install

landing-extract: landing-frontend-deps i18n-react-build ## Extract landing page strings → bowrain/web/landing/i18n/
	cd $(LANDING_DIR) && $(NEOKAPI_I18N_CLI) extract $(LANDING_EXTRACT_FLAGS) --warnings-json $(L10N_WARNINGS_DIR)/bowrain-landing.json

bowrain-mobile-extract: i18n-react-build ## Extract the mobile app's moved screens → bowrain/mobile/i18n/ (per-file .kbf.json)
	cd bowrain/mobile && $(NEOKAPI_I18N_CLI) extract $(BOWRAIN_MOBILE_EXTRACT_FLAGS) --warnings-json $(L10N_WARNINGS_DIR)/bowrain-mobile.json

kapi-i18n-generate: i18n-catalogs ## Regenerate core/i18n/builtins/metadata.json from the Go registries
	go generate ./core/i18n/...

kapi-cli-i18n-generate: i18n-catalogs telemetry-names ## Regenerate host/i18n/commands.json from the cobra command tree
	cd cli && go generate ./i18ngen/...

telemetry-names: i18n-catalogs ## Regenerate host/telemetry/names.json, the names that usage data may contain
	cd kapi && go generate ./usagenames

l10n-extract: kapi-desktop-extract bowrain-app-extract bowrain-ctrl-extract emails-extract landing-extract bowrain-mobile-extract kapi-i18n-generate kapi-cli-i18n-generate ## Stage 1: every SOURCE catalog kapi.yaml declares (no target languages)
	@echo "✓ source catalogs extracted — every collection kapi.yaml declares now has content"

# The extractor warnings the last `make l10n-extract` recorded, held to the
# committed baseline: a warning beyond it fails, the recorded ones do not.
l10n-extract-warnings-check: ## Fail on an extractor warning beyond scripts/extract-warnings-baseline.json (after l10n-extract)
	@node scripts/check-extract-warnings.mjs --dir $(L10N_WARNINGS_DIR)

l10n-extract-warnings-baseline: l10n-extract ## Rewrite the extractor warning baseline from a fresh extraction
	@node scripts/check-extract-warnings.mjs --dir $(L10N_WARNINGS_DIR) --update

# check-docs-prose checks the documentation with the project's voice. This checks
# the texts of the apps and pages, for plain wording alone: it runs where the
# catalogs are on disk, in a job that has no sign-in to pull the voice with.
check-app-wording: bin/kapi ## Gate: app texts, command help and the sites' own pages pass the plain-wording check (after l10n-extract)
	@$(KAPI_BUILD_ISO_ENV) node scripts/check-app-wording.mjs --kapi $(BIN_DIR)/kapi --dir $(KAPI_ISO_DIR)/app-wording \
		--surface $(KAPI_DESKTOP_FRONTEND) --surface $(BOWRAIN_APP_DIR) --surface bowrain/apps/ctrl \
		--surface $(EMAILS_DIR) --surface $(LANDING_DIR) --surface bowrain/mobile

check-docs-wording: bin/kapi ## Gate: the documentation and the READMEs do not use the verbs this repository avoids for a thing
	@$(KAPI_BUILD_ISO_ENV) node scripts/check-app-wording.mjs --kapi $(BIN_DIR)/kapi --dir $(KAPI_ISO_DIR)/docs-wording --docs

# Not a gate: the sweep reports verbs that nobody has judged yet, for a person to
# judge before a release (RELEASE.md). It needs uv, which downloads the parser.
verb-sweep: ## List verbs with a thing as their subject that scripts/verb-sweep/verbs.yaml does not list (after l10n-extract; ARGS="--show VERB")
	@uv run --quiet --script scripts/verb-sweep/sweep.py $(ARGS)

# Every extract surface as "<dir><TAB><flags>", one per line: the fixture guard
# reads this rather than re-deriving globs, so the thing it checks is the thing
# stage 1 runs. Single-quoted because the flag strings carry double quotes.
l10n-extract-globs: ## Print each extract surface as "<dir><TAB><extract flags>"
	@printf '%s\t%s\n' '$(KAPI_DESKTOP_FRONTEND)' '$(KAPI_DESKTOP_EXTRACT_FLAGS)'
	@printf '%s\t%s\n' '$(BOWRAIN_APP_DIR)' '$(BOWRAIN_APP_EXTRACT_FLAGS)'
	@printf '%s\t%s\n' 'bowrain/apps/ctrl' '$(BOWRAIN_CTRL_EXTRACT_FLAGS)'
	@printf '%s\t%s\n' '$(EMAILS_DIR)' '$(EMAILS_EXTRACT_FLAGS)'
	@printf '%s\t%s\n' '$(LANDING_DIR)' '$(LANDING_EXTRACT_FLAGS)'
	@printf '%s\t%s\n' 'bowrain/mobile' '$(BOWRAIN_MOBILE_EXTRACT_FLAGS)'

# The app surfaces' qps dictionaries (public/translations/qps.json) are build
# output, not committed. Each one is a function of the app's source, so the app
# regenerates it where it is built: the vite build and dev server through
# scripts/vite-qps-catalog.mjs, and every workflow that ships an app through
# .github/actions/app-pseudo-locale. One target per surface, run from the
# repository root: extract the surface's source catalogs, pseudo-translate them
# into a scratch directory, and compile that into each shell's dictionary.
#
# The scratch directory keeps two concurrent runs apart (the web and desktop
# shells compile from the same bowrain app catalogs), and keeps this target out
# of the i18n-qps trees l10n-pseudo owns.
#
# The extractor's warnings are the l10n workflow's to ratchet, so this target
# prints its log only when the extract fails.
#
# QPS_KAPI is any kapi that can pseudo-translate: the one `make build` wrote,
# else the one on PATH. CI installs a pinned release. The extractor and compiler
# are @neokapi/i18n-react's CLI, which this target does not rebuild: a vite
# build that calls it has already loaded that package's dist/.
QPS_KAPI ?= $(if $(wildcard bin/kapi),$(CURDIR)/bin/kapi,kapi)

# $(1) surface dir, $(2) extract flags, $(3) compile outputs relative to $(1),
# $(4) the extracted catalogs to probe when they are not all of $(1)/i18n.
define app-qps-recipe
	@test -f packages/i18n-react/dist/cli.js || { echo "app-qps: @neokapi/i18n-react is not built; run 'make i18n-react-build'" >&2; exit 1; }
	@command -v $(QPS_KAPI) >/dev/null 2>&1 || { echo "app-qps: no kapi at '$(QPS_KAPI)'; run 'make build' or put kapi on PATH" >&2; exit 1; }
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
		{ (cd $(1) && $(NEOKAPI_I18N_CLI) extract $(2)) > "$$tmp/extract.log" 2>&1 || { cat "$$tmp/extract.log" >&2; exit 1; }; } && \
		$(KAPI_ISO_ENV) $(QPS_KAPI) pseudo-translate $(or $(4),$(1)/i18n) --target-lang qps -o "$$tmp/qps" -q && \
		for out in $(3); do (cd $(1) && $(NEOKAPI_I18N_CLI) compile "$$tmp/qps" --out $$out >/dev/null) || exit 1; done
endef

kapi-desktop-qps: ## Regenerate the Kapi Desktop qps dictionary (build output, not committed)
	$(call app-qps-recipe,$(KAPI_DESKTOP_FRONTEND),$(KAPI_DESKTOP_EXTRACT_FLAGS),public/translations)

bowrain-app-qps: ## Regenerate the qps dictionary of both shells of the bowrain app (web, desktop)
	$(call app-qps-recipe,$(BOWRAIN_APP_DIR),$(BOWRAIN_APP_EXTRACT_FLAGS),../../apps/web/public/translations ../../apps/bowrain/frontend/public/translations)

bowrain-ctrl-qps: ## Regenerate the ctrl qps dictionary
	$(call app-qps-recipe,bowrain/apps/ctrl,$(BOWRAIN_CTRL_EXTRACT_FLAGS),public/translations)

bowrain-mobile-qps: ## Regenerate the mobile app's qps dictionary
	$(call app-qps-recipe,$(BOWRAIN_MOBILE_DIR),$(BOWRAIN_MOBILE_EXTRACT_FLAGS),translations,$(BOWRAIN_MOBILE_KBF))

app-qps: kapi-desktop-qps bowrain-app-qps bowrain-ctrl-qps bowrain-mobile-qps ## Regenerate every app's qps dictionary

# The stages below read the project's context from the workspace store. The
# recipe keeps it on the Bowrain project its server: block names, and this
# pulls what that project holds that the store does not, which is what lets a fresh clone
# converge, check and export. A second run pulls nothing, so every stage may
# declare it.
l10n-context-import: bin/kapi ## Pull the repository's context from Bowrain into the workspace store of the loop
	$(KAPI_LOOP_ENV) ./bin/kapi context sync --no-push

l10n-context-push: bin/kapi ## Sync the context the loop recorded with the Bowrain project
	$(KAPI_LOOP_ENV) ./bin/kapi context sync

l10n-review-export: bin/kapi l10n-context-import ## Emit disposable TMX/CSV review views of the project store → l10n/review/
	@mkdir -p l10n/review
	$(KAPI_LOOP_ENV) ./bin/kapi memory export --format tmx -o l10n/review/tm-all.tmx
	$(KAPI_LOOP_ENV) ./bin/kapi terms export --format csv -s en -t nb -o l10n/review/terms-en-nb.csv
	@echo "Review views written to l10n/review/ (gitignored, read-only: wording is decided in the ledger, not in an exported view)"

# Stage 2: converge.
# One `kapi up` over the WHOLE recipe. The loop resolves the project's content
# patterns and writes each item's output from its own `target:` template, so
# every collection is covered by construction — add a collection to kapi.yaml
# and it is converged with no Makefile change.
#
# The recipe binds `flow: memory-recycle`: exact-match content-memory leverage and
# nothing else, with no AI, no provider credentials and no network. So this
# stage runs on what the import above put in the store plus whatever a venue
# pull brought home, and a fresh clone converges from git alone. AI convergence
# is the server venue's (the nightly), or a deliberate local
# `kapi run translate-ai`.
#
# The store is never wiped. An import upserts by the identity each file
# carries, so a second read costs a digest comparison; and wording a venue pull
# brought home lives in the store beside what git carries. A wipe would delete
# exactly the half git does not hold.

l10n-converge: l10n-extract l10n-context-import bin/kapi ## Stage 2: the whole project, one `kapi up`
	$(KAPI_LOOP_ENV) ./bin/kapi up
	@# A narration sidecar byte-identical to its source carries nothing — the
	@# harness already falls back to English. Dropping it keeps the committed
	@# set equal to the demos that actually have reviewed narration, with no
	@# allowlist for a human to remember to extend.
	@for f in harness/demos/*/demo.*.yaml; do \
		[ -e "$$f" ] || continue; \
		if cmp -s "$$f" "$${f%/*}/demo.yaml"; then rm -f "$$f"; fi; \
	done

# The qps pseudo-locale is a separate, isolated pass: it is a runtime-correctness
# probe (does the UI survive expanded, marked-up text?), not project content, so
# it is not a target language in the recipe and does not bind the project. It
# expands the extracted source catalogs mechanically, which is why its output is
# byte-gated where the loop's is not.

# Every i18n-qps tree is cleared before it is written. kapi writes one target
# per catalog it reads and knows nothing of a file already there, so a tree
# left by an earlier pass still holds the target of a catalog the extract has
# since removed, and l10n-compile would ship it: a checkout that has run this
# walk for weeks then regenerates different bytes from a clean one. The tree
# is this target's output and nothing else writes it.
l10n-pseudo: bin/kapi ## Pseudo-translate every surface into the qps probe locale
	@for dir in $(L10N_KBF_PROBE_DIRS); do \
		rm -rf $$dir/i18n-qps; \
		$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate $$dir/i18n --target-lang qps -o $$dir/i18n-qps -q || exit 1; \
	done
	@# -p binds the recipe, where `defaults.locales.qps` turns the markers off
	@# for the published pseudo builds. An explicit -p outranks the
	@# KAPI_NO_PROJECT in $(KAPI_ISO_ENV), so config, plugins and caches stay
	@# isolated while the recipe still supplies the tool settings.
	rm -rf $(LANDING_DIR)/i18n-qps
	$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate $(LANDING_DIR)/i18n --target-lang qps -p $(CURDIR)/kapi.yaml -o $(LANDING_DIR)/i18n-qps -q
	rm -rf $(BOWRAIN_MOBILE_DIR)/i18n-qps
	$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate $(BOWRAIN_MOBILE_KBF) --target-lang qps -o $(BOWRAIN_MOBILE_DIR)/i18n-qps -q
	@# The shell's <head> is prose too: the browser tab and the social card.
	@# It stayed English in every locale because locale-meta.json only carried
	@# head strings if a person typed them, and typing a translation by hand is
	@# what this loop exists to avoid. kapi reads index.html like any other
	@# content, so the head comes from the same pass as the body.
	$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate $(LANDING_DIR)/index.html --target-lang qps -p $(CURDIR)/kapi.yaml -o $(LANDING_DIR)/.head-qps.html -q
	@node scripts/landing-head.mjs $(LANDING_DIR)/.head-qps.html $(LANDING_DIR)/head/qps.json
	@rm -f $(LANDING_DIR)/.head-qps.html
	$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate core/i18n/builtins/metadata.json --target-lang qps -f json -o core/i18n/catalogs/qps.json -q
	$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate host/i18n/commands.json --target-lang qps -f json -o host/i18n/catalogs/qps.json -q
	@# The reference dossiers: the prose behind each tool's and format's card
	@# and page. Probed file by file under the recipe's yaml reader config,
	@# into the <lang>/<kind>/<id>.yaml layout the loop writes its targets to,
	@# and cleared first for the same reason the i18n-qps trees are.
	rm -rf scripts/gen-refs/nativedocs/qps
	@for f in scripts/gen-refs/nativedocs/*/*.yaml; do \
		rel=$${f#scripts/gen-refs/nativedocs/}; \
		mkdir -p scripts/gen-refs/nativedocs/qps/$$(dirname $$rel); \
		$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate $$f --target-lang qps -p $(CURDIR)/kapi.yaml -f yaml -o scripts/gen-refs/nativedocs/qps/$$rel -q || exit 1; \
	done
	$(KAPI_BUILD_ISO_ENV) ./bin/kapi pseudo-translate bowrain/mailer/subjects/en.json --target-lang qps -f json -o bowrain/mailer/subjects/qps.json -q
	@# The Docusaurus sites, for a LOCAL preview only. Their qps trees are
	@# gitignored and regenerated by .github/actions/pseudo-locale immediately
	@# before each site build, so nothing here is committed and there is no byte
	@# gate over it. Content tier only: --with-theme needs `docusaurus
	@# write-translations`, which needs each site's own node_modules.
	@./scripts/pseudo-docs-i18n.sh bowrain/web/docs
	@./scripts/pseudo-docs-i18n.sh web

# Stage 3: compile.
# A catalog is not what a product loads. The SPAs and the landing page load
# compiled runtime dictionaries and the transactional emails are rendered to
# per-locale HTML the server embeds — neokapi-i18n's job; the Go binaries load
# gettext MO compiled from the committed catalog JSON — the i18n-catalogs
# target's job. Both read a catalog this pipeline wrote and neither is the
# catalog itself.

# Which target locales this stage compiles. `make l10n` compiles what the loop
# has just materialized; `make l10n-build` compiles none, because a walk that
# regenerates the build tier must not rewrite an artifact the loop owns — a
# developer's tree still carries the previous run's `i18n-<lang>/`, and
# compiling from it would put loop output in the diff of a gate that has nothing
# to say about it. A frozen language is compiled too: the pull rewrites its
# catalogs to follow the source, and its reference dataset and dictionaries
# follow its catalogs.
L10N_COMPILE_LANGS ?= $(L10N_OWNED_LANGS)

# Each locale is compiled where its catalogs are on disk, and skipped where they
# are not: a fresh checkout has no target-locale catalogs at all, and the probe
# exists only after l10n-pseudo has run. A target locale skipped on a surface is
# named at the end, so a surface whose catalogs never arrived does not pass
# unnoticed. The skip still succeeds: target-language drift never fails a build.
# A catalog that fails to compile fails the target, after every surface has run,
# so one failure does not hide another.
l10n-compile: i18n-react-build ## Stage 3: catalogs → runtime dictionaries, embedded MO, rendered email templates
	@missing=""; failed=""; \
	for spec in $(L10N_COMPILE_TARGETS); do \
		dir=$${spec%%:*}; out=$${spec#*:}; \
		if [ -d "$$dir/i18n-qps" ]; then \
			(cd $$dir && $(NEOKAPI_I18N_CLI) compile i18n-qps/ --out $$out) || failed="$$failed $$dir/i18n-qps"; \
		fi; \
		for lang in $(L10N_COMPILE_LANGS); do \
			if [ -d "$$dir/i18n-$$lang" ]; then \
				(cd $$dir && $(NEOKAPI_I18N_CLI) compile i18n-$$lang/ --out $$out --locale $$lang) || failed="$$failed $$dir/i18n-$$lang"; \
			else \
				case " $$missing " in *" $$dir/i18n-$$lang "*) ;; *) missing="$$missing $$dir/i18n-$$lang";; esac; \
			fi; \
		done; \
	done; \
	if [ -n "$$missing" ]; then \
		echo "l10n-compile: no catalogs, nothing compiled for:" >&2; \
		for m in $$missing; do echo "  $$m" >&2; done; \
	fi; \
	if [ -n "$$failed" ]; then \
		echo "l10n-compile: compiling failed for:" >&2; \
		for f in $$failed; do echo "  $$f" >&2; done; \
		exit 1; \
	fi
	cd $(EMAILS_DIR) && vp run build
	@# The reference dataset in each locale: the docs site's reference pages
	@# read packages/reference-data/data/<lang>/, derived here from the
	@# committed English dataset, the Go-surface catalogs and the translated
	@# dossiers this stage has on disk. The qps variant is build-derived; a
	@# target locale's is loop output and follows its catalog.
	$(GO) run $(GOTAGS) ./scripts/gen-refs -locales-only -locales "qps $(L10N_COMPILE_LANGS)"
	@# Recursive rather than a prerequisite: the Go catalogs must compile from
	@# the JSON on disk now, and a sibling prerequisite carries no ordering
	@# under `make -j`.
	@$(MAKE) --no-print-directory i18n-catalogs

landing-build-nb:## Build the nb landing variant → bowrain/web/landing/dist/nb (inline mode from the committed catalogs)
	cd $(LANDING_DIR) && vp run build:nb

# The two walks, the gate, and the reports.

# The stages are recursive submake calls rather than a prerequisite chain,
# because the order is the point and a prerequisite carries none under
# `make -j`.
#
# The collapse guard closes the loop on itself. Everything downstream treats
# what the walk wrote as the truth — the nightly delivers it, a human commits it
# — so a convergence that produced no target catalogs at all writes `{}`
# everywhere and every check agrees. Asserting it here, in the walk that
# produced the files, is the one place that can tell the difference.
l10n: l10n-converge ## Bring every multilingual surface up to date (extract → kapi up → compile)
	@$(MAKE) --no-print-directory l10n-pseudo
	@$(MAKE) --no-print-directory l10n-compile
	@$(MAKE) --no-print-directory l10n-collapse-check

# The build tier on its own — no loop, so it cannot rewrite a target-language
# artifact. This is what l10n-verify regenerates and what the l10n workflow
# rebuilds on a pull request: extraction, the qps probe, and the compilations
# that read neither the project store nor a target locale's catalogs.
l10n-build: l10n-extract ## Regenerate the build-derived tier only (no convergence)
	@$(MAKE) --no-print-directory l10n-pseudo
	@$(MAKE) --no-print-directory l10n-compile L10N_COMPILE_LANGS=

# Not a coverage bar: a catalog with fewer entries than yesterday passes. Only a
# catalog that carried entries at HEAD and regenerated to none fails, and only
# while the committed content memory still holds pairs for its locale. It reads
# the loop-owned set, because that is where a target-locale catalog is.
l10n-collapse-check: ## Guard: no committed target-locale catalog regenerated to empty
	@node scripts/check-catalog-collapse.mjs $(L10N_OWNED_LANGS) -- $(L10N_LOOP_CATALOGS)

# Three path sets, one definition each, so no consumer re-derives a list.
#
#   l10n-derived-paths     the byte gate — l10n-verify and scripts/l10n-autofix.sh.
#                          Source-deterministic artifacts only.
#   l10n-loop-owned-paths  the target tier on its own: the answer to "what may
#                          this run change with no source change behind it",
#                          which is what a reviewer reading a convergence diff
#                          needs and what the gate below classifies as derived.
#   l10n-owned-paths       both — scripts/check-loop-output.sh (which classifies
#                          a convergence run's tree) and the nightly's delivery
#                          step. A convergence run may legitimately leave either
#                          tier behind; anything else it touched is foreign.

l10n-derived-paths: ## Print the git pathspecs l10n-verify byte-gates
	@echo "$(L10N_DERIVED) $(L10N_MAIL_RENDER_SPEC)"

l10n-loop-owned-paths: ## Print the git pathspecs the loop owns (target tier, gated on content rather than bytes)
	@echo "$(L10N_LOOP_CATALOGS) $(L10N_SIDECAR_SPEC)"

l10n-owned-paths: ## Print every committed artifact this pipeline owns (both tiers)
	@echo "$(L10N_DERIVED) $(L10N_MAIL_RENDER_SPEC) $(L10N_LOOP_CATALOGS) $(L10N_SIDECAR_SPEC)"

# One target language's share of the loop-owned tier, one line per language:
# the language, then its committed artifacts and the glob for its narration
# sidecars. scripts/check-loop-output.sh reads it to hold back one language's
# output when only that language's output is unsound, so the other languages
# are still delivered.
l10n-loop-locale-paths: ## Print each target language and the loop-owned paths that belong to it
	@$(foreach lang,$(L10N_OWNED_LANGS),echo "$(lang) $(call L10N_LOOP_LOCALE,$(lang)) :(glob)harness/demos/*/demo.$(lang).yaml";)

# The byte gate. It asserts generated-vs-source consistency over the tier that is
# a function of committed source alone: the generated inventories, the English
# email renders, and the qps probe. It says nothing about translation coverage,
# and cannot — the target tier is not in its set.
#
# A new untracked file under the gated paths counts as drift too: `git diff`
# alone would miss an artifact for a surface that did not exist before.
l10n-verify: l10n-build ## CI gate: every build-derived artifact regenerates byte-identically
	@# A magic pathspec may match zero tracked files; git treats an unmatched
	@# pathspec as fatal, so diff only what exists.
	@tracked="$$(git ls-files -- $(L10N_DERIVED) $(L10N_MAIL_RENDER_SPEC_SH))"; \
	if [ -n "$$tracked" ]; then git diff --exit-code -- $$tracked; fi
	@untracked="$$(git ls-files --others --exclude-standard -- $(L10N_DERIVED) $(L10N_MAIL_RENDER_SPEC_SH))"; \
	if [ -n "$$untracked" ]; then \
		echo "l10n-verify: regeneration produced untracked files (commit them):"; \
		echo "$$untracked" | sed 's/^/  /'; \
		exit 1; \
	fi
	@echo "l10n-verify: every build-derived artifact matches its source"

# What replaced the byte gate on the target tier: coverage and placeholder
# parity per locale, reported and never gated. Coverage below a bar is pending
# work; a placeholder mismatch is a defect a human reads, not a build break the
# next source edit inherits.
#
# <target artifact>:<the document it is measured against>. The reference is the
# qps probe where a surface has one — it expands every source string and keeps
# its placeholders — and the source document otherwise.
L10N_REPORT_PAIRS = \
	core/i18n/catalogs/$(1).json:core/i18n/builtins/metadata.json \
	host/i18n/catalogs/$(1).json:host/i18n/catalogs/qps.json \
	bowrain/mailer/subjects/$(1).json:bowrain/mailer/subjects/en.json \
	$(KAPI_DESKTOP_FRONTEND)/public/translations/$(1).json:$(KAPI_DESKTOP_FRONTEND)/public/translations/qps.json \
	bowrain/apps/web/public/translations/$(1).json:bowrain/apps/web/public/translations/qps.json \
	bowrain/apps/bowrain/frontend/public/translations/$(1).json:bowrain/apps/bowrain/frontend/public/translations/qps.json \
	bowrain/apps/ctrl/public/translations/$(1).json:bowrain/apps/ctrl/public/translations/qps.json \
	$(LANDING_DIR)/translations/$(1).json:$(LANDING_DIR)/translations/qps.json \
	bowrain/mobile/translations/$(1).json:bowrain/mobile/translations/qps.json

l10n-report: app-qps ## Report per-locale coverage and placeholder parity over the loop-owned tier (never gates)
	@$(foreach lang,$(L10N_LANGS),node scripts/l10n-loop-report.mjs $(lang) $(call L10N_REPORT_PAIRS,$(lang));)

# What a derived artifact derives from, printed one locale per line, so the
# return-leg gate and this walk cannot disagree about it. The same pairs the
# report is measured against: a coverage number and a soundness verdict are two
# readings of one relation.
l10n-content-pairs: ## Print <artifact>:<reference> for every derived artifact whose content can be read
	@$(foreach lang,$(L10N_OWNED_LANGS),echo "$(lang) $(call L10N_REPORT_PAIRS,$(lang))";)

# The content question over the whole committed tier — the standing burndown of
# what is already in git. `scripts/check-loop-output.sh` asks it of what a run
# wrote, which is where it gates; here it is a reading, run when someone wants
# the list. Not in `make l10n`: content soundness gates the return leg, never an
# ordinary build.
l10n-content-check: app-qps ## Read every committed derived artifact for parse, placeholder parity and machine identifiers
	@$(foreach lang,$(L10N_OWNED_LANGS),node scripts/check-derived-content.mjs $(lang) $(call L10N_REPORT_PAIRS,$(lang));)

# Everything the loop materializes for one locale — the corpus the orphan report
# asks "did this seed entry produce anything?" against. Not the same set as
# L10N_LOOP_CATALOGS: that one names what is *committed*, and the docs pages and
# per-surface catalogs here are generated build artifacts on purpose.
L10N_TARGETS = $(foreach d,$(L10N_KBF_DIRS),$(d)/i18n-$(1)) \
	core/i18n/catalogs/$(1).json host/i18n/catalogs/$(1).json \
	bowrain/mailer/subjects/$(1).json bowrain/mailer/templates/$(1) \
	web/i18n/$(1) bowrain/web/docs/i18n/$(1) \
	$(wildcard harness/demos/*/demo.$(1).yaml)

# Standing, never gating — the committed seeds are read-only accelerants, and an
# entry whose source string is gone is kept rather than deleted. Content memory
# matches on text, though, so a kept entry is wording any surface can pick up
# again; the point of the report is that a reviewer sees which ones those are.
l10n-orphans: l10n l10n-orphans-report l10n-stale-report ## Run the loop, then report entries the source has moved away from

# The report over already-materialized targets. Split out because CI has just
# run the stages and re-running them to read their output would double the job.
l10n-orphans-report: ## Report seed entries that produced no target artifact (never gates)
	@$(foreach lang,$(L10N_LANGS),node scripts/l10n-orphan-report.mjs $(lang) $(call L10N_TARGETS,$(lang));)

# The mirror image of the orphan report, and the reason both exist. A KBF
# catalog keys on the source text, so a rewrite orphans the entry and the locale
# falls back — visible above. A scope-addressed catalog keys on the key path, so
# a rewrite leaves the old translation attached to the new sentence and nothing
# falls back. That is a wrong translation rather than a missing one, and the
# wording it was produced from lives in git.
l10n-stale-report: ## Report target entries whose source string changed under them (never gates)
	@$(foreach lang,$(L10N_LANGS),node scripts/l10n-stale-target-report.mjs $(lang) $(call L10N_REPORT_PAIRS,$(lang));)

# ── Frontend packages ────────────────────────────────────────────────────────

flow-editor-deps: ## Install flow-editor dependencies
	cd packages/flow-editor && vp install

flow-editor-check: flow-editor-deps ## Lint + format + typecheck flow-editor package
	cd packages/flow-editor && vp check

flow-editor-test: flow-editor-deps ## Run flow-editor tests
	cd packages/flow-editor && vp test

kapi-storybook: ## Run Kapi Storybook (port 6007)
	cd storybook && vpx storybook dev -p 6007

kapi-storybook-build: ## Build Kapi Storybook
	cd storybook && vpx storybook build -o storybook-static

bowrain-storybook: ## Run Bowrain Storybook (port 6006)
	$(MAKE) -C bowrain storybook

bowrain-storybook-build: ## Build Bowrain Storybook
	$(MAKE) -C bowrain storybook-build

install: i18n-catalogs ## Install kapi CLI to GOPATH/bin
	cd kapi && $(GO) install $(LDFLAGS) ./cmd/kapi

# ── Coverage ─────────────────────────────────────────────────────────────────

cover: i18n-catalogs ## Run tests with coverage (merged report)
	@mkdir -p $(COVER_DIR)
	$(GOTEST_BASE) -coverprofile=$(COVER_DIR)/framework.out $(_COVMODE) ./... -count=1
	cd host && $(GOTEST_BASE) -coverprofile=../$(COVER_DIR)/host.out $(_COVMODE) ./... -count=1
	cd cli && $(GOTEST_BASE) -coverprofile=../$(COVER_DIR)/cli.out $(_COVMODE) ./... -count=1
	cd kapi && $(GOTEST_BASE) -coverprofile=../$(COVER_DIR)/kapi.out $(_COVMODE) ./... -count=1
	@$(MAKE) -C bowrain cover
	cat $(COVER_DIR)/framework.out > $(COVER_DIR)/coverage.out
	tail -n +2 $(COVER_DIR)/host.out >> $(COVER_DIR)/coverage.out
	tail -n +2 $(COVER_DIR)/cli.out >> $(COVER_DIR)/coverage.out
	tail -n +2 $(COVER_DIR)/kapi.out >> $(COVER_DIR)/coverage.out
	tail -n +2 $(COVER_DIR)/platform.out >> $(COVER_DIR)/coverage.out
	tail -n +2 $(COVER_DIR)/bowrain-plugin.out >> $(COVER_DIR)/coverage.out
	tail -n +2 $(COVER_DIR)/bowrain.out >> $(COVER_DIR)/coverage.out
	$(GO) tool cover -html=$(COVER_DIR)/coverage.out -o $(COVER_DIR)/coverage.html
	@echo "Coverage report: $(COVER_DIR)/coverage.html"

# ── E2E Tests ────────────────────────────────────────────────────────────────

# The kapi suite is tagged `e2e` and lives in ./kapi/e2e — both are load-bearing.
# These targets named ./e2e/... (a path that has not existed since the module
# reorg) and dropped the tag, so they selected nothing; `test-e2e` additionally
# swallowed the error, which is why `make test-e2e` "passed" while the nightly
# was red. Keep the tag and the path together.
test-e2e: ## Run all end-to-end tests
	$(MAKE) test-e2e-kapi
	$(MAKE) -C bowrain test-e2e-bowrain

# Not $(GOTEST): that bakes in $(GOTAGS), and a second -tags would silently
# shadow it rather than add to it.
test-e2e-kapi: i18n-catalogs ## Run kapi e2e tests
	$(GO) test -tags "fts5,e2e" ./kapi/e2e/... -count=1 -v

# The gate conformance suite is TestGateConformance in the kapi e2e package
# (fixtures under kapi/e2e/gate/testdata), so it runs against the binary and
# the isolation env that package's TestMain sets up. The matrix is written to a
# file and printed here, because go test prints nothing of a passing test.
GATE_MATRIX ?= $(CURDIR)/bin/gate-conformance.txt
gate-conformance: i18n-catalogs ## Run the gate conformance suite against the built kapi and print its matrix
	@mkdir -p $(dir $(GATE_MATRIX)) && rm -f $(GATE_MATRIX)
	@KAPI_GATE_MATRIX=$(GATE_MATRIX) $(GO) test -tags "fts5,e2e" ./kapi/e2e/ -run '^TestGateConformance$$' -count=1; \
	status=$$?; cat $(GATE_MATRIX) 2>/dev/null; exit $$status

test-e2e-bowrain: ; $(MAKE) -C bowrain $@
test-e2e-cloud: ; $(MAKE) -C bowrain $@ ## Run cloud e2e tests against a live server

# ── Face parity ─────────────────────────────────────────────────────────────
#
# One question, three faces: the CLI verb, the MCP tool or resource, and the
# desktop's backend method. The suites cannot share a binary — the desktop is
# its own module and links Wails — so they meet at a committed record of
# answers (host/facetest). Each leg builds the same fixture, asks its own face,
# and compares.
#
# Not $(GOTEST) with a second -tags: `go` takes the last -tags flag rather than
# unioning them, so every tag is spelled once, here.
face-parity: i18n-catalogs ## Run the CLI/MCP/desktop face parity suite
	$(GO) test -tags "fts5" ./host/ ./cli/ -run TestFaceParity -count=1
	cd $(KAPI_DESKTOP_DIR) && $(GO) test -tags "fts5" ./backend/ -run TestFaceParity -count=1

face-parity-update: i18n-catalogs ## Rewrite the face parity record from the host layer
	$(GO) test -tags "fts5" ./host/ -run TestFaceParity -count=1 -update-face-golden
	@echo "re-run 'make face-parity' and review host/facetest/fixture/testdata/answers.json before committing"

# ── Bridge Tests ────────────────────────────────────────────────────────────

# ── Bench (composite target at root) ───────────────────────────────────────
#
# `make bench` is the canonical regen path used to publish PseudoBench
# results to the docs site. It runs the kapi built from this tree over the
# okapi-testdata corpus (scripts/fetch-okapi-testdata.sh); without the corpus
# the discovery has nothing to walk. The bridge-comparison engines live with
# the parity suite in the okapi-bridge repository.

PSEUDOBENCH_BIN     ?= bench/pseudobench/pseudobench
PSEUDOBENCH_RESULTS ?= bench/pseudobench/results
PSEUDOBENCH_TRACES  ?= bench/pseudobench/traces
PSEUDOBENCH_SAMPLE  ?= 0.10
PSEUDOBENCH_ITERS   ?= 3
PSEUDOBENCH_WARMUP  ?= 1
OKAPI_TESTDATA_VERSION ?= 1.48.0-v4
OKAPI_TESTDATA_DIR  := $(ROOT_DIR)/okapi-testdata/$(OKAPI_TESTDATA_VERSION)

fetch-okapi-testdata: ## Download the upstream Okapi test corpus to okapi-testdata/<version>/
	@TESTDATA_VERSION=$(OKAPI_TESTDATA_VERSION) $(ROOT_DIR)/scripts/fetch-okapi-testdata.sh

bench-build: ## Build pseudobench binary
	cd bench/pseudobench && GOWORK=off $(GOBUILD) -o pseudobench .

bench-run: bench-build build fetch-okapi-testdata ## Run pseudobench over the Okapi corpus (writes JSON + HTML + traces)
	@rm -rf $(PSEUDOBENCH_RESULTS) $(PSEUDOBENCH_TRACES)
	$(PSEUDOBENCH_BIN) run \
	    -kapi $(BIN_DIR)/kapi \
	    -okapi-testdata $(OKAPI_TESTDATA_DIR) \
	    -sample $(PSEUDOBENCH_SAMPLE) \
	    -iterations $(PSEUDOBENCH_ITERS) \
	    -warmup $(PSEUDOBENCH_WARMUP) \
	    -results $(PSEUDOBENCH_RESULTS) \
	    -output $(PSEUDOBENCH_RESULTS)/output \
	    -html $(PSEUDOBENCH_RESULTS)/pseudobench.html \
	    -trace-dir $(PSEUDOBENCH_TRACES)

bench-run-full: PSEUDOBENCH_SAMPLE := 1.0
bench-run-full: bench-run ## Run pseudobench across the full corpus (slow)

bench: bench-run ## Regenerate pseudobench data and record it in bench/results
	cp $(PSEUDOBENCH_RESULTS)/pseudobench.json bench/results/pseudobench.json
	@echo "Published $(PSEUDOBENCH_RESULTS)/pseudobench.json → bench/results/pseudobench.json"

# `make bench-stress` is the publish-grade run: the full corpus, 3
# measurement iterations + 1 warmup, mostly spent in the per-file trace
# pass. Use this when refreshing the committed result; use plain `make bench`
# (10% sample) for quick local iteration.
bench-stress: PSEUDOBENCH_SAMPLE := 1.0
bench-stress: PSEUDOBENCH_ITERS  := 3
bench-stress: PSEUDOBENCH_WARMUP := 1
bench-stress: bench-run ## Stress-run full corpus and record it in bench/results (slow, ~30-40 min)
	cp $(PSEUDOBENCH_RESULTS)/pseudobench.json bench/results/pseudobench.json
	@echo "Published $(PSEUDOBENCH_RESULTS)/pseudobench.json → bench/results/pseudobench.json"

# ── Content-check quality eval ───────────────────────────────────────────────
# Scores the content checks (do-not-translate, placeholder, …) against a
# labeled corpus and regenerates the committed result. The companion
# test (go test ./scripts/checkeval) gates the build on any regression — a new
# false positive or a missed finding. The corpus grows from real corrections (issue #759).
check-eval: ## Run the content-check quality eval → bench/results/check-eval.json
	$(GO) run $(GOTAGS) ./scripts/checkeval
	@echo "Published check-eval report → bench/results/check-eval.json"

# ── Conversion eval ──────────────────────────────────────────────────────────
# Compares document converters on how much of a document's text each one keeps.
#
# Ground truth comes from the documents rather than from any converter: OOXML
# designates which elements carry text, so each file states its own contents.
# The corpus is the okapi-testdata tree (`make fetch-okapi-testdata`): real
# documents collected by another project for another purpose.
#
# Free and offline. It needs whichever converters are installed; each one that
# is absent is left out of the report rather than scored zero.
CONVERSIONEVAL_LIMIT ?= 0

conversion-eval: build fetch-okapi-testdata ## Compare converters on text-extraction completeness → bench/results/conversion-eval.json
	$(GO) run ./scripts/conversioneval -limit $(CONVERSIONEVAL_LIMIT) -jobs 6
	@echo "Published conversion-eval report → bench/results/conversion-eval.json"

# ── Authoring eval ───────────────────────────────────────────────────────────
# Measures the authoring side: the voice checks, voice-infer, and whether
# `kapi voice show` steers writing toward its profile rather than just
# improving it.
#
# The corpus is synthesized and says so in the data. Two of the three questions
# need ground truth no repository carries — a profile a person wrote from a
# known corpus, and prose whose every violation is marked — and labelling real
# material to that standard is the eval rather than preparation for it.
#
# The checks leg is free and offline. The steering leg writes six documents
# twice with a real model, so it costs calls.
AUTHORINGEVAL_PROVIDER ?= claude-code
AUTHORINGEVAL_MODEL    ?= sonnet

# One provider across all three legs. Each leg writes its own section of the same
# dataset, so mixing providers records rows that were measured under different
# conditions and says so nowhere.
authoring-eval: build ## Score the voice checks and the voice guide → bench/results/authoring-eval.json (costs calls)
	$(GO) run ./scripts/authoringeval -only checks \
	    -provider $(AUTHORINGEVAL_PROVIDER) -model $(AUTHORINGEVAL_MODEL)
	$(GO) run ./scripts/authoringeval -only infer \
	    -provider $(AUTHORINGEVAL_PROVIDER) -model $(AUTHORINGEVAL_MODEL)
	$(GO) run ./scripts/authoringeval -only steer \
	    -provider $(AUTHORINGEVAL_PROVIDER) -model $(AUTHORINGEVAL_MODEL)
	@echo "Published authoring-eval report → bench/results/authoring-eval.json"

# The read-it-yourself half. Writes the same document three ways at two
# coordinates, across four models, and records the prose rather than a score:
# 24 Markdown documents under bench/results/authoring-lab, one per arm, for a
# person to read side by side.
#
# The three arms differ only in how the governance arrives. Bare has none.
# Pushed has the guide in its system prompt. Pulled has the kapi skill and a
# project that binds the voice, nothing in its prompt, and has to go and ask —
# which is the arm that says whether the loop closes, and needs bin/kapi, hence
# the build prerequisite.
#
# It scores nothing on purpose. Nobody has yet said what a good user guide is,
# and a rubric invented here would be measuring the rubric.
AUTHORINGLAB_ARGS ?=
authoring-lab: build ## Write the same document three ways at two coordinates, across four models (spends)
	$(GO) run ./scripts/authoringlab $(AUTHORINGLAB_ARGS)

authoring-eval-checks: build ## Score the offline voice check only (free, no model)
	$(GO) run ./scripts/authoringeval -only checks -provider none -model ""

# ── Batch-size eval (issue #1227) ────────────────────────────────────────────
# Measures what batching costs, by sweeping blocks-per-call and scoring each N on
# structural integrity: does every segment come back, under the id it was sent,
# with its placeholders and inline tags intact? That is the failure batching is
# documented to produce, and it needs no reference translations.
#
# tools.MaxBlocksPerCall was set from evidence about *adjacent* tasks — nobody had
# published a quality-versus-N curve for segment translation. This is the harness
# that measured our own, and it is re-run when the models move: a ceiling checked
# once decays into folklore.
#
# The default target runs the demo stub: it proves the harness and measures
# NOTHING about batching, and says so. A real curve costs real calls:
#
#   make batch-eval BATCHEVAL_ARGS="-provider anthropic -repeat 3"
# The coordinate report: what governs each point, which prior answers the
# gate offers, and the prompt each produces — side by side.
#
# Unlike its eval siblings this costs nothing and measures nothing stochastic.
# Resolution, the version chain and the governance gate are deterministic, so
# the report states facts rather than samples, and the companion test fails when
# the committed data stops matching the code.
gardening-due: ## Print the local upkeep that is due (docs/internals/gardening.yaml), with the command to run
	@python3 ./scripts/gardening-due.py

coordinate-report: ## Regenerate bench/results/coordinate.json (no model calls)
	$(GO) run $(GOTAGS) ./scripts/coordinatereport
	@echo "Published coordinate report → bench/results/coordinate.json"

# ── The eval index ───────────────────────────────────────────────────────────
# The registry of every eval and the question it answers, including the ones
# nothing answers yet. A registry rather than a runner: each eval keeps its own
# harness and its own cadence, and the cheap ones would run rarely (or the
# expensive ones constantly) if they shared a command. The companion test fails
# when the committed index stops matching the cards, and when a card names a
# command or dataset that does not exist.
eval-index: ## Rebuild docs/internals/eval-index.md, the index of every eval and its results
	$(GO) run ./scripts/evalindex

# ── Agent-skill eval ─────────────────────────────────────────────────────────
# Measures the shipped Agent Skill by driving a real agent through `claude -p`
# in a throwaway workspace per scenario.
#
# NEVER runs in CI. It needs the claude CLI, local credentials and real money,
# so the committed dataset is the only thing a build ever sees — which makes the
# date on that dataset the real currency of the numbers, and the dashboard shows
# its age for exactly that reason.
#
# Triggering is stochastic: a single pass tells you almost nothing, so the
# default is three and a scenario that fires twice in three is reported as
# `flaky` rather than rounded to a pass.
SKILLEVAL_ARGS ?=
skill-eval: build ## Measure whether the Agent Skill fires on the right tasks (spends, local only)
	$(GO) run $(GOTAGS) ./scripts/skilleval -mode trigger $(SKILLEVAL_ARGS)

# The expensive half: drives each positive to a green gate rather than stopping
# at activation. Needs a built kapi, and takes far longer per scenario.
skill-eval-completion: build ## Drive each positive scenario to a green gate (slow, spends, local only)
	$(GO) run $(GOTAGS) ./scripts/skilleval -mode completion -repeat 1 -concurrency 3 -timeout 90m $(SKILLEVAL_ARGS)

# The other door. An MCP client holds kapi's nineteen tools in context already,
# so it cannot fail to notice kapi; it fails by picking the wrong tool. Scored
# on which tool the agent reached for, not on whether it reached kapi at all.
# Needs a built kapi, because the agent is pointed at this checkout's binary.
mcp-eval: build ## Measure whether an agent picks the right kapi MCP tool (spends, local only)
	$(GO) run $(GOTAGS) ./scripts/skilleval -mode trigger -surface mcp -repeat 3 $(SKILLEVAL_ARGS)

# Paired studies keep the same task across the baseline, CLI skill, MCP and
# project-free arms. Live runs use the signed-in subscriptions and a persistent
# attempt ceiling; the pilot phase is the manifest's whole grid. Concurrency is
# spread evenly over the hosts, so 2 runs one session per subscription at a time.
# PAIRED_EVAL_RETRY=1 runs again the attempts a rate limit or an interrupt cut short.
# The cells live in PAIRED_EVAL_DIR, so it must sit outside any checkout: an
# agent in a cell finds whatever instruction files and skills lie above it.
PAIRED_EVAL_MANIFEST ?= scripts/skilleval/testdata/paired-study.json
PAIRED_EVAL_DIR ?= $(patsubst %/,%,$(or $(TMPDIR),/tmp))/kapi-paired-eval
PAIRED_EVAL_MAX_ATTEMPTS ?= 6
PAIRED_EVAL_CONCURRENCY ?= 2
PAIRED_EVAL_RETRY ?=
PAIRED_EVAL_ARGS ?=
PAIRED_EVAL_FLAGS = -paired-manifest "$(PAIRED_EVAL_MANIFEST)" -paired-dir "$(PAIRED_EVAL_DIR)" $(PAIRED_EVAL_ARGS)
PAIRED_EVAL_LIVE = -paired-live -paired-max-attempts $(PAIRED_EVAL_MAX_ATTEMPTS) -paired-concurrency $(PAIRED_EVAL_CONCURRENCY) $(if $(PAIRED_EVAL_RETRY),-paired-retry)
.PHONY: paired-eval-preflight paired-eval-smoke paired-eval-diagnostic paired-eval-pilot paired-eval-score

paired-eval-preflight: ## Prepare the paired agent study and probe every arm's surface without model calls (build kapi first)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(PAIRED_EVAL_FLAGS) -paired-phase preflight

paired-eval-smoke: ## Run a bounded subscription-backed smoke batch (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(PAIRED_EVAL_FLAGS) -paired-phase smoke $(PAIRED_EVAL_LIVE)

paired-eval-diagnostic: ## Test explicitly instructed integration use within the shared subscription ceiling
	$(GO) run $(GOTAGS) ./scripts/skilleval $(PAIRED_EVAL_FLAGS) -paired-phase diagnostic $(PAIRED_EVAL_LIVE)

paired-eval-pilot: ## Run the manifest's whole grid within the persistent attempt ceiling (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(PAIRED_EVAL_FLAGS) -paired-phase pilot $(PAIRED_EVAL_LIVE)

paired-eval-score: ## Summarize saved paired attempts without model calls
	$(GO) run $(GOTAGS) ./scripts/skilleval $(PAIRED_EVAL_FLAGS) -paired-phase score

# The agent evaluation: whether coding agents find, apply and grow a project's
# context through kapi. It runs over a generated documentation repository whose
# conventions are written down as an answer key, in cells generated outside this
# repository, one host and one task per cell. The live phases share one
# persistent attempt ceiling with no automatic retries. The binary under test
# is this checkout's bin/kapi: run `make build` once before the preflight, and
# not again until the report, because every build stamps a new binary and a new
# binary starts a new study.
# Runbook: docs/internals/agent-evaluation.md.
EVAL_MANIFEST ?= scripts/skilleval/testdata/eval-study.json
EVAL_DIR ?= harness/out/eval
# Two smoke runs and three runs per host on each measure.
EVAL_MAX_ATTEMPTS ?= 14
# The whole invocation's deadline: a phase runs its sessions one after another.
EVAL_TIMEOUT ?= 4h
# Where the cells are generated. Empty puts them under the system temporary
# directory, which macOS sweeps after a few days; name a directory that outlives
# that when a person's review comes later. It has to sit outside this checkout,
# and nothing discoverable may sit above it.
EVAL_CELLS_DIR ?=
EVAL_ARGS ?=
EVAL_FLAGS = -eval-manifest "$(EVAL_MANIFEST)" -eval-dir "$(EVAL_DIR)" -timeout $(EVAL_TIMEOUT) \
	$(if $(EVAL_CELLS_DIR),-eval-cells-dir "$(EVAL_CELLS_DIR)") $(EVAL_ARGS)
.PHONY: eval-preflight eval-smoke eval-apply eval-grow eval-report

eval-preflight: ## Build the evaluation fixture and every cell, and verify the wiring (no model calls; make build first)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(EVAL_FLAGS) -eval-phase preflight

eval-smoke: ## Run one agent-evaluation grow session per host (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(EVAL_FLAGS) -eval-phase smoke -eval-live -eval-max-attempts $(EVAL_MAX_ATTEMPTS)

eval-apply: ## Run Measure 1: do agents apply the rules a project holds (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(EVAL_FLAGS) -eval-phase apply -eval-live -eval-max-attempts $(EVAL_MAX_ATTEMPTS)

eval-grow: ## Run Measure 2: do agents record a project's conventions (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(EVAL_FLAGS) -eval-phase grow -eval-live -eval-max-attempts $(EVAL_MAX_ATTEMPTS)

eval-report: ## Render the agent-evaluation report and review sheet from saved attempts (no model calls)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(EVAL_FLAGS) -eval-phase report

# The comparison: the same writing tasks done by agents with kapi, with the same
# rules in CLAUDE.md and AGENTS.md, and with neither, on Claude Code and Codex.
# Live phases bill the signed-in subscriptions; build kapi first and keep the
# build until the report. Runbook: docs/internals/agent-comparison.md.
COMPARE_MANIFEST ?= scripts/skilleval/testdata/compare-study.json
COMPARE_DIR ?= harness/out/compare
COMPARE_CELLS_DIR ?=
COMPARE_CONCURRENCY ?= 4
COMPARE_ARGS ?=
COMPARE_FLAGS = -compare-manifest "$(COMPARE_MANIFEST)" -compare-dir "$(COMPARE_DIR)" \
	$(if $(COMPARE_CELLS_DIR),-compare-cells-dir "$(COMPARE_CELLS_DIR)") -compare-concurrency $(COMPARE_CONCURRENCY) $(COMPARE_ARGS)
.PHONY: compare-preflight compare-pilot compare-run compare-grade compare-judge compare-report

compare-preflight: ## Build every comparison cell, probe the gate and the wiring (no model calls; make build first)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(COMPARE_FLAGS) -compare-phase preflight

compare-pilot: ## Run the comparison pilot (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(COMPARE_FLAGS) -compare-phase pilot -compare-live

compare-run: ## Run the full comparison (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(COMPARE_FLAGS) -compare-phase run -compare-live

compare-grade: ## Grade saved comparison attempts and run kapi check over them (no model calls)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(COMPARE_FLAGS) -compare-phase grade

compare-judge: ## Ask both judges about every graded attempt (consumes plan allowance)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(COMPARE_FLAGS) -compare-phase judge -compare-live

compare-report: ## Render the comparison report (COMPARE_SCOPE=pilot|run|all; no model calls)
	$(GO) run $(GOTAGS) ./scripts/skilleval $(COMPARE_FLAGS) -compare-phase report -compare-attempts $(or $(COMPARE_SCOPE),run)

PRIORAB_ARGS ?=
# Costs model calls. Two halves: a deterministic consistency check (does the
# approved wording survive) and a judged quality score. Only the first should be
# read as evidence until the judge's agreement with a person is measured.
prior-ab-eval: ## Measure whether a block's prior version changes what the model writes (spends)
	$(GO) run $(GOTAGS) ./scripts/priorabeval $(PRIORAB_ARGS)

BATCHEVAL_ARGS ?=
batch-eval: ## Sweep batch size and score structural integrity (demo stub unless -models given)
	$(GO) run $(GOTAGS) ./scripts/batcheval $(BATCHEVAL_ARGS)

# The sweep behind bench/results/batch-eval.json. Re-run it when the models
# move: an alias like `sonnet` or `gemini-3.5-flash` points at different weights
# over time, so a ceiling measured once and never re-checked decays into folklore.
# Same-day re-runs correct their entry rather than appending a second point.
#
# claude-code runs on the local Claude subscription (no API key); gemini needs
# GEMINI_API_KEY.
BATCHEVAL_DATA   ?= bench/results/batch-eval.json
# The corpus has to be bigger than the largest batch swept, or the sweep saturates
# and reports the *corpus's* ceiling as the models'. A 30-block corpus swept to N=32
# is not testing a batch of 32; it is testing the whole document in one call, which
# is why the first curve came out flat at 100%.
BATCHEVAL_BLOCKS ?= 600
BATCHEVAL_N      ?= 8,16,32,64,128,256,600
# Current models only. Tracking a model that is being retired measures a curve
# nobody can act on, and the retirement itself is the noisiest kind of false
# finding — gemini-3-pro-preview already answers 404 ("no longer available").
BATCHEVAL_GEMINI ?= gemini:gemini-3.5-flash,gemini:gemini-3.1-flash-lite,gemini:gemini-3.1-pro-preview
BATCHEVAL_CLAUDE ?= claude-code:opus,claude-code:sonnet,claude-code:haiku
# The route the Bowrain platform actually runs on, so the one whose numbers describe
# production rather than an alternative. Needs credentials for the account that can
# call the inference profile: `aws sso login --profile bowrain-prod`.
BATCHEVAL_BEDROCK ?= bedrock:eu.anthropic.claude-sonnet-4-6
# The model catalog (providers/ai/models.json) carries lifecycle facts the vendors'
# APIs do not — introduced, superseded, retired — so it is curated, and curation
# rots. check-models is the alarm: it lists what each provider serves today and
# reports any catalogued model that is gone (should be marked retired) and any live
# model the catalog omits (a candidate). The keyless half — every price in the batch eval
# must be for a catalogued model — is also a unit test, so it runs in `make test`.
#
#   make check-models                          # catalog vs live provider lists (needs keys)
#   make check-models MODELCHECK_ARGS=-candidates   # also list live models not catalogued
#   make update-model-prices                   # refresh prices.json from the vendors' pages
#   (refresh the catalog itself: scripts/prompts/update-model-catalog.md)
check-models: ## Report catalogued models a provider no longer serves (and, with -candidates, new ones)
	$(GO) run ./scripts/modelcheck $(MODELCHECK_ARGS)

# Prices are not exposed over any API, so refreshing them means reading the vendors'
# pricing pages. That is a job for an agent with a browser, driven by a prompt that
# spells out which of the many published rates is the right one.
update-model-prices: ## Refresh scripts/batcheval/prices.json from the vendors' pricing pages
	@command -v claude >/dev/null || { echo "needs the claude CLI: brew install claude"; exit 1; }
	claude -p "$$(cat scripts/prompts/update-model-prices.md)"
# batcheval's table is canonical; contexteval embeds a copy, byte-identical
# (TestPricesMatchBatcheval gates the drift).
	cp scripts/batcheval/prices.json scripts/contexteval/prices.json

# The catalog carries lifecycle facts no API exposes, so refreshing it is a curation
# job: reconcile check-models against the live lists, retire what is gone, adopt what
# is new. Driven by an agent with the providers' model cards.
update-model-catalog: ## Refresh providers/ai/models.json against the providers' live model lists
	@command -v claude >/dev/null || { echo "needs the claude CLI: brew install claude"; exit 1; }
	claude -p "$$(cat scripts/prompts/update-model-catalog.md)"

batch-eval-publish: ## Sweep the real models → bench/results/batch-eval.json (costs calls)
	$(GO) run $(GOTAGS) ./scripts/batcheval -models $(BATCHEVAL_GEMINI) -blocks $(BATCHEVAL_BLOCKS) \
		-n $(BATCHEVAL_N) -repeat 2 -concurrency 4 -append $(BATCHEVAL_DATA)
	$(GO) run $(GOTAGS) ./scripts/batcheval -models $(BATCHEVAL_CLAUDE) -blocks $(BATCHEVAL_BLOCKS) \
		-n $(BATCHEVAL_N) -repeat 1 -concurrency 3 -append $(BATCHEVAL_DATA)
# Bedrock rate-limits on *requests*, so the small batch sizes — which issue the most
# calls — are the ones that get throttled. Low concurrency, and a throttled N is
# recorded as unmeasured rather than as a failure the model did not have.
# The Bedrock leg needs AWS credentials (`aws sso login --profile bowrain-prod`),
# which CI does not hold — the evals-refresh workflow sets EVALS_SKIP_BEDROCK=1
# and the leg stays a desktop responsibility.
ifeq ($(strip $(EVALS_SKIP_BEDROCK)),)
	$(GO) run $(GOTAGS) ./scripts/batcheval -models $(BATCHEVAL_BEDROCK) -blocks $(BATCHEVAL_BLOCKS) \
		-n $(BATCHEVAL_N) -repeat 1 -concurrency 2 -append $(BATCHEVAL_DATA)
else
	@echo "EVALS_SKIP_BEDROCK set — skipping the Bedrock batch-eval leg (no AWS credentials)"
endif
	@echo "Published batch-eval history → $(BATCHEVAL_DATA)"

# ── Context-adherence eval ───────────────────────────────────────────────────
# The batch eval's sibling: measures whether a model *follows the context kapi
# injects* — terms, brand voice, instruction — as a differential (adherence
# with context minus adherence without = lift), scored per dimension with the
# framework's own check tools over an engineered trap corpus. The headline is
# lift per 1,000 context tokens: is the brand guide earning what it costs to
# send on this model? Design note: strategy/2026-07-model-evals.md.
#
# The default target runs the demo stub: it proves the harness and measures
# NOTHING about any model, and says so.
CONTEXTEVAL_ARGS ?=
context-eval: ## Measure context-adherence lift (demo stub unless -models given)
	$(GO) run $(GOTAGS) ./scripts/contexteval $(CONTEXTEVAL_ARGS)

# The sweep behind bench/results/context-eval.json. Steerability is model-
# and time-specific — an alias like `sonnet` points at different weights over
# time — so re-run it when the models move. Same-day re-runs correct their entry.
#
# Judges are cross-family by construction (self-preference bias): the Claude and
# Bedrock sweeps are judged by Gemini, the Gemini sweep by Claude. Judged scores
# stay out of use until `-judge-validate` records agreement above the bar.
CONTEXTEVAL_DATA    ?= bench/results/context-eval.json
CONTEXTEVAL_TARGETS ?= de,fr,en-GB,nb
CONTEXTEVAL_GEMINI  ?= gemini:gemini-3.5-flash,gemini:gemini-3.1-flash-lite,gemini:gemini-3.1-pro-preview
CONTEXTEVAL_CLAUDE  ?= claude-code:opus,claude-code:sonnet,claude-code:haiku
CONTEXTEVAL_BEDROCK ?= bedrock:eu.anthropic.claude-sonnet-4-6
CONTEXTEVAL_JUDGE_FOR_CLAUDE ?= gemini:gemini-3.5-flash
CONTEXTEVAL_JUDGE_FOR_GEMINI ?= claude-code:sonnet

# ── Judge validation ─────────────────────────────────────────────────────────
# A judged score cannot be trusted above the judge's measured agreement with a
# person, and until that measurement exists nobody should read the judged
# dimension. The plumbing to USE labels has been here since the judge was
# written; what was missing is the part a person can do, because nobody
# hand-writes 150 items of JSON.
#
# Three steps, and the middle one is yours:
#
#   make judge-candidates   sweep and save every scored translation (costs calls)
#   make judge-label        answer y/n per criterion, resumable, ~20 min
#   make judge-validate     measure kappa and record it in the history
#
# The loop is blind on purpose: it never shows the judge's verdict, the model,
# or whether the translation came from the steered or the bare pass. Seeing any
# of them turns this into a measurement of agreement with a hint.
CONTEXTEVAL_CANDIDATES ?= scripts/contexteval/candidates.json
CONTEXTEVAL_LABELS     ?= scripts/contexteval/labels.json

judge-candidates: ## Sweep and save translations to label (costs calls)
	$(GO) run $(GOTAGS) ./scripts/contexteval -models $(CONTEXTEVAL_CLAUDE) \
	    -targets $(CONTEXTEVAL_TARGETS) -repeat 1 -concurrency 3 \
	    -save-outputs $(CONTEXTEVAL_CANDIDATES)
	@echo "Candidates → $(CONTEXTEVAL_CANDIDATES). Now: make judge-label"

judge-label: ## Label saved translations for judge validation (interactive, free)
	@$(GO) run $(GOTAGS) ./scripts/contexteval -label $(CONTEXTEVAL_CANDIDATES) -labels $(CONTEXTEVAL_LABELS)

judge-validate: ## Measure judge–human agreement over the labels and record it
	$(GO) run $(GOTAGS) ./scripts/contexteval -judge $(CONTEXTEVAL_JUDGE_FOR_CLAUDE) \
	    -judge-validate $(CONTEXTEVAL_LABELS) -append $(CONTEXTEVAL_DATA)

context-eval-publish: ## Sweep real models for context adherence → bench/results/context-eval.json (costs calls)
	$(GO) run $(GOTAGS) ./scripts/contexteval -models $(CONTEXTEVAL_GEMINI) -targets $(CONTEXTEVAL_TARGETS) \
		-repeat 2 -concurrency 4 -judge $(CONTEXTEVAL_JUDGE_FOR_GEMINI) -append $(CONTEXTEVAL_DATA)
	$(GO) run $(GOTAGS) ./scripts/contexteval -models $(CONTEXTEVAL_CLAUDE) -targets $(CONTEXTEVAL_TARGETS) \
		-repeat 1 -concurrency 3 -judge $(CONTEXTEVAL_JUDGE_FOR_CLAUDE) -append $(CONTEXTEVAL_DATA)
# Bedrock rate-limits on requests; low concurrency, and a throttled run is
# recorded as unmeasured rather than as 0% adherence. The leg needs AWS
# credentials CI does not hold — evals-refresh sets EVALS_SKIP_BEDROCK=1.
ifeq ($(strip $(EVALS_SKIP_BEDROCK)),)
	$(GO) run $(GOTAGS) ./scripts/contexteval -models $(CONTEXTEVAL_BEDROCK) -targets $(CONTEXTEVAL_TARGETS) \
		-repeat 1 -concurrency 2 -judge $(CONTEXTEVAL_JUDGE_FOR_CLAUDE) -append $(CONTEXTEVAL_DATA)
else
	@echo "EVALS_SKIP_BEDROCK set — skipping the Bedrock context-eval leg (no AWS credentials)"
endif
	@echo "Published context-eval history → $(CONTEXTEVAL_DATA)"

# Measure judge–human agreement on the committed Norwegian seed set and record
# it (both cross-family judges). The judged voice dimension stays out of use
# until a judge clears kappa >= 0.6 over >= 30 verdicts — reporting an
# unvalidated judge's opinion as a model's behaviour is how adherence evals rot.
# -dump prints the per-item disagreements so a low kappa can be inspected.
CONTEXTEVAL_LABELS ?= scripts/contexteval/evaldata/nb-labels.json
context-eval-validate: ## Measure judge–human agreement on the labeled seed set
	$(GO) run $(GOTAGS) ./scripts/contexteval -judge $(CONTEXTEVAL_JUDGE_FOR_CLAUDE) \
		-judge-validate $(CONTEXTEVAL_LABELS) -append $(CONTEXTEVAL_DATA) $(CONTEXTEVAL_VALIDATE_ARGS)
	$(GO) run $(GOTAGS) ./scripts/contexteval -judge $(CONTEXTEVAL_JUDGE_FOR_GEMINI) \
		-judge-validate $(CONTEXTEVAL_LABELS) -append $(CONTEXTEVAL_DATA) $(CONTEXTEVAL_VALIDATE_ARGS)

# ── Frontend Checks ──────────────────────────────────────────────────────────

audit-vite-alias: ## Assert the vite catalog alias names the core the installed vite-plus depends on
	bash scripts/audit-vite-alias.sh --self-test
	bash scripts/audit-vite-alias.sh --installed

frontend-check-all: audit-vite-alias ## Run lint, format, and typecheck across all frontend projects
	$(MAKE) -C bowrain frontend-check-all

story-coverage: ## Report frontend components >=200 lines that lack a Storybook story (non-blocking)
	node scripts/story-coverage.mjs

story-coverage-strict: ## Fail if any tracked tree has a >=200-line component without a story
	node scripts/story-coverage.mjs --strict

# ── Documentation Assets ────────────────────────────────────────────────────
#
# Walkthrough engine (issue #425): scenes are recorded by docs-kapi.yml /
# docs-bowrain.yml workflows from web/scenes/ and bowrain/web/docs/scenes/.
# The legacy screenshots/recordings/cli-recordings/docs-assets/Remotion
# pipeline is removed — see commit history for what was here.

# Regenerate every neokapi-branded logo/icon/favicon from the two-background
# source pair (web/assets/neokapi-logo-2-{black,white}.png): combines them
# into one transparent, watermark-free master and fans it out. Fully scripted —
# no AI. Re-render the demo videos afterwards (make harness-videos) to pick up
# the new mascot. Bowrain is a separate brand: see `make bowrain-logo`.
logo: ## Regenerate all neokapi logo/icon/favicon assets from the source pair
	@bash scripts/generate-neokapi-logo.sh

# The card a link preview shows. Its text is neokapi's line in
# packaging/product-lines.json, so draw it again when that line changes.
og-card: ## Draw the neokapi site's social card from the product line and the mascot
	@bash scripts/generate-neokapi-og-card.sh

# Regenerate every bowrain-branded logo/icon/favicon from the canonical vector
# mark (assets/brand/bowrain/mark.svg + mark-favicon.svg). Fully scripted —
# drop in an updated mark and re-run.
bowrain-logo: ## Regenerate all bowrain logo/icon/favicon assets from the vector mark
	@bash scripts/generate-bowrain-brand-assets.sh

# ── CDN (S3 + CloudFront) asset publishing ──────────────────────────────────
# The large, desktop-produced docs assets (wasm engine, ONNX vision models,
# walkthrough videos, and screenshots) live ONLY on the S3 CDN origin served at
# $DOCS_CDN_URL (cdn.<domain>, fronted by CloudFront) — referenced by URL
# (ThemedVideo/ThemedImage, the Vision Lab), never committed to git or staged
# into the Pages artifact / PR-preview bundle. The GitHub docs-assets /
# bowrain-docs-assets releases are retired; these targets are the single publish
# path. Auth via env: CDN_BUCKET + AWS credentials (an `aws sso login` profile
# locally). See web/docs/contribute/implementation/repo/cdn-assets.md.
# wasm is also published by CI on each push-to-main docs build (versioned by
# sha). The rest are published from the desktop where the harness produces them;
# the vision model set is pulled from the pinned vision-models-v1 release.
publish-cdn-wasm: web-wasm-cli ## Build + sync the playground wasm → CDN (kapi/wasm/<version>/)
	@bash scripts/publish-cdn-assets.sh wasm

publish-cdn-vision-models: ## Sync the Vision Lab ONNX models → CDN (kapi/models/vision/<web/models.version>/)
	@bash scripts/publish-cdn-assets.sh vision-models

publish-cdn-videos: ## Sync kapi walkthrough videos (web/static/video) → CDN (kapi/video/)
	@bash scripts/publish-cdn-assets.sh video-kapi

publish-cdn-bowrain-videos: ## Sync bowrain walkthrough videos → CDN (bowrain/video/)
	@bash scripts/publish-cdn-assets.sh video-bowrain

publish-cdn-icu: ## Sync the ICU4X segmentation wasm (icu_capi.wasm) → CDN (kapi/icu/<ver>/)
	@bash scripts/publish-cdn-assets.sh icu

# What the skill-eval agents produced (translated .docx, rewritten .pptx, …).
# Staged by the sweep under bench/results/skill-eval/artifacts (gitignored, ~50MB a
# run) and named in bench/results/skill-eval.json, so a person can open the
# document rather than read a byte count. Needs CDN_BUCKET + an aws session, like the others.
publish-cdn-eval-artifacts: ## Publish the skill-eval artefacts → CDN (needs CDN_BUCKET + aws session)
	@bash scripts/publish-cdn-assets.sh eval-artifacts

publish-cdn-images: ## Sync kapi docs images/screenshots (web/static/img) → CDN (kapi/img/)
	@bash scripts/publish-cdn-assets.sh images-kapi

publish-cdn-bowrain-images: ## Sync bowrain docs images/screenshots → CDN (bowrain/img/)
	@bash scripts/publish-cdn-assets.sh images-bowrain

# Publish every CDN asset from the local desktop working copy (where the harness
# renders videos/screenshots and fetch-vision-models stages the models). Run
# after re-recording so the live + preview sites pick up the new assets. (wasm is
# published by CI on the next docs build; not included here.)
# Deliberately not including publish-cdn-eval-artifacts: those exist only after
# a metered sweep has run, so the target would fail on a machine that has not
# run one. They publish with the sweep that produced them.
publish-cdn-all: publish-cdn-videos publish-cdn-bowrain-videos publish-cdn-images publish-cdn-bowrain-images publish-cdn-vision-models publish-cdn-icu ## Publish all desktop-produced assets → CDN (S3)
	@echo "✓ all CDN assets published to the S3 CDN."

# Tier B format corpora (docs/internals/format-maturity.md §2.5): one
# corpus-<id>.tar.gz asset per format on the lexically-latest format-corpus-vN
# release, fetched into corpus/<tag>/<id>/ (gitignored). Tests reference the
# files via the `corpus:` input scheme (core/format/spec) and skip — never
# fail — when the corpus is absent. Publishing stages new files from
# corpus-staging/<id>/ and merges per-format assets (never drops).
fetch-corpus: ## Download Tier B format corpora from the format-corpus release (FORMAT=<id> for one format)
	@FORMAT="$(FORMAT)" bash scripts/fetch-corpus.sh

publish-corpus: ## Publish corpus-staging/<id>/ to the format-corpus release (merges per-format, never drops)
	@bash scripts/publish-corpus.sh

.PHONY: test-content-maturity check-content-maturity refresh-content-maturity
test-content-maturity: i18n-catalogs i18n-react-build ## Test the format contracts and maturity report tooling
	$(GO) test $(GOTAGS) -short ./core/formats/...
	$(GO) test -tags fts5,e2e -count=1 ./kapi/e2e -run '^TestKpzEmailDelivery$$'
	python3 -B scripts/format-ops/test_audit_receipts.py
	node --test scripts/format-ops/*.test.mjs
	cd web && vp test run src/pages/format-maturity
	node scripts/format-ops/check-support-gates.mjs
	node scripts/format-ops/validate-ledger.mjs

check-content-maturity: test-content-maturity ## Measure format, output and connector evidence and check the published reports
	node scripts/format-ops/content-maturity.mjs --check $${MATURITY_HISTORY_BASE:+--history-base "$$MATURITY_HISTORY_BASE"}

refresh-content-maturity: test-content-maturity ## Measure content support and update the dated reports
	node scripts/format-ops/content-maturity.mjs --write $${MATURITY_DATE:+--date "$$MATURITY_DATE"}
	node scripts/format-ops/validate-ledger.mjs

# prose-probe scores the Prose maturity axis (docs/internals/format-maturity.md
# §2.8). It runs every TestProseP<n>_<subject> rung test in the workspace and
# plugin modules, and writes the report the dashboard publish reads. A run
# whose canary is not scored exactly as its tests were built exits 1 and writes
# nothing, so nothing is published from it.
PROSE_PROBE_OUT ?= $(BIN_DIR)/prose-probe.json
prose-probe: i18n-catalogs ## Score the Prose maturity axis from its rung tests → $(PROSE_PROBE_OUT)
	@mkdir -p $(dir $(PROSE_PROBE_OUT))
	$(GO) run ./scripts/proseprobe -tags fts5 -o $(PROSE_PROBE_OUT)

# corpus-sweep (docs/internals/format-ops.md §3 ritual 8) — the out-of-band
# Tier B sweep: every wild file read→write→read in its OWN worker subprocess
# with wall-clock + RSS caps, classified OK/OK_ROUNDTRIP/EXPECTED_REJECT/
# ROUNDTRIP_DRIFT/CRASH/HANG/OOM (Tika ForkParser doctrine). The Go driver
# (cmd/corpus-sweep) runs the sweep and emits a report; record-sweep.mjs folds
# the per-format counts into the ledger's corpus-sweep watermarks. Until
# `make fetch-corpus` has a format-corpus-vN release, no format declares Tier B
# files, so the driver sweeps committed Tier A testdata as a smoke corpus and
# says so. Safety failures (CRASH/HANG/OOM) break the run (exit 3) and
# auto-promote into core/formats/<id>/testdata/fuzz/ regardless of tier;
# ROUNDTRIP_DRIFT is advisory (recorded for the count-delta check) and promotes
# only for Tier B wild files. Promotions are uncommitted, for the maintainer to
# review and add the suggested origin:bug manifest entry. FORMATS=json,po,...
# limits the set (default: every format with a corpus.yaml). Pass NO_PROMOTE=1
# to skip the fuzz-seed promotion.
corpus-sweep: ## Run the Tier B corpus-sweep harness + record counts to the ledger (FORMATS=<id,id,...>)
	@tmp=$$(mktemp); \
	go run ./cmd/corpus-sweep --formats "$(or $(FORMATS),all)" $(if $(NO_PROMOTE),--no-promote,) --report "$$tmp"; \
	status=$$?; \
	node scripts/format-ops/record-sweep.mjs "$$tmp"; \
	rm -f "$$tmp"; \
	exit $$status

# harness/ records kapi driven by Claude Code as narrated 1-min explainer videos
# and publishes them theme-matched (light + dark) into the docs site. Recording
# runs from your desktop against a real stack, so no CI job performs it. See
# harness/Makefile for details.
harness-deps: ## Install the demo-video harness deps (node + Playwright)
	$(MAKE) -C harness deps

# The sources that drive a recording are ordinary TypeScript, and they carry
# their own unit tests. `make -C harness check` is the definition both this
# target and the CI `harness` job call, so the two cannot drift. It installs
# the harness node dependencies itself (its own lockfile, outside the root
# workspace), which is why this joins `make lint` without a setup step.
harness-check: ## Typecheck + unit-test the walkthrough harness sources
	$(MAKE) -C harness check

harness-videos: ## Render + convert the docs demo videos (light + dark) → web/static/video/kapi/
	$(MAKE) -C harness videos

# Phased video pipeline — seed once, record every screencast (the only phase
# needing the bowrain stack), then narrate, then package. Bring the stack up
# once and re-render freely without re-recording. `harness-videos-staged` runs
# the whole thing with the stack up only for seed+record. FORCE=1 redoes a phase.
harness-seed: build build-bowrain-plugin ## Phase 0: seed bowrain (BowMart workspace + content, the Help Center project-screens project) + mint record tokens → harness/.env
	$(MAKE) -C harness seed

harness-record: ## Phase 1: record all screencasts + artifacts (needs the bowrain stack up + harness-seed)
	$(MAKE) -C harness record FORCE=$(FORCE)

harness-narrate: ## Phase 2: synthesize all narration (no Docker; TTS only)
	$(MAKE) -C harness narrate FORCE=$(FORCE)

harness-package: ## Phase 3: render + publish all assets from persisted captures (no Docker/network)
	$(MAKE) -C harness package FORCE=$(FORCE)

harness-videos-all: harness-seed harness-record harness-narrate harness-package ## All phases in sequence (reuse existing outputs)

harness-videos-staged: ## Full fresh pass: stack up → seed → record, then narrate + package offline
	-$(MAKE) -C bowrain stack-up-web
	$(MAKE) harness-seed                || { $(MAKE) -C bowrain stack-down; exit 1; }
	$(MAKE) harness-record FORCE=1      || { $(MAKE) -C bowrain stack-down; exit 1; }
	$(MAKE) -C bowrain stack-down
	$(MAKE) harness-narrate FORCE=1
	$(MAKE) harness-package FORCE=1

# Docs screenshots, light and dark, from the real screens: the Bowrain web app
# on the seeded local stack and Kapi Desktop screens from the Kapi Storybook
# build. Bring the stack up and seed it first (`make -C bowrain stack-up-web`,
# `make harness-seed`). The files are gitignored CDN assets; publish them with
# `make publish-cdn-images publish-cdn-bowrain-images`.
docs-screenshots: kapi-storybook-build ## Shoot the docs screenshots (Bowrain web + Kapi Desktop, light + dark) → static/img
	cd harness && vpx tsx scripts/shoot-docs-screens.ts desktop ../web/static/img/desktop
	cd harness && vpx tsx scripts/shoot-docs-screens.ts bowrain ../bowrain/web/docs/static/img/web-app

# ── Generate (scripts at root) ──────────────────────────────────────────────

# okapi-bridge plugin dir feeding the reference dataset.
#
# Bridge inclusion is OPT-IN (WITH_BRIDGE=1), not auto-detected, because the
# generated dataset is COMMITTED. Auto-detection meant the output depended on
# whether the developer happened to have a sibling okapi-bridge checkout built:
# with one, `make generate-reference-docs` wrote ~93 formats and ~156 tools
# instead of the built-in ~38/34, and `make generate-reference-pages` turned
# that into ~180 extra committed MDX pages — enough to run the docs site's
# Docusaurus build out of heap on CI, which is exactly how this was found.
#
# The committed dataset must be reproducible from this repo alone. That is the
# same principle as the kapi dogfood isolation contract above: in-repo tooling
# does not silently consume whatever the developer has installed or checked out
# next door.
BRIDGE_PLUGIN ?= $(NEOKAPI_WORKSPACE_DIR)/okapi-bridge/dist/plugin
BRIDGE_ARG     = $(if $(WITH_BRIDGE),$(if $(wildcard $(BRIDGE_PLUGIN)),-bridge $(BRIDGE_PLUGIN),$(error WITH_BRIDGE=1 but no bridge plugin at $(BRIDGE_PLUGIN))),)

generate-reference-docs: i18n-catalogs ## Generate the reference dataset from THIS repo (built-in + in-repo plugins) → packages/reference-data/data. WITH_BRIDGE=1 adds okapi-bridge (not committed).
	$(GO) run $(GOTAGS) ./scripts/gen-refs $(BRIDGE_ARG)

check-reference-docs: i18n-catalogs ## Drift gate: fail if the committed reference dataset is stale vs. source (gates the built-in subset)
	$(GO) run $(GOTAGS) ./scripts/gen-refs -check $(BRIDGE_ARG)

# Register gate over the authored dossiers the reference dataset is compiled
# from — the recipe's `neokapi-docs-reference` collection, held to the same bar
# as the prose an author writes by hand, at the one place a finding against it
# can be acted on. The generated pages carry a DO-NOT-EDIT banner, so a finding
# reported there would name a file nobody may edit.
#
# The explicit `-p` binds the dogfood recipe (which is what declares the
# collection, its reader config and the voice profile it is judged against);
# $(KAPI_ISO_ENV) still isolates config, caches and plugin discovery, so the gate
# reads nothing of the developer's machine. Any critical, major or minor finding
# fails it: the collection is clean, and a gate that tolerates its own findings
# teaches the reader to stop reading them.
# Distribution metadata is declared in kapi.yaml and checked under the project's
# voice profile. scripts/check-vocabulary.sh covers surfaces kapi cannot read.
#
# The isolated store starts empty, so pull the repository's context from the
# Bowrain project before checking. Without it, checks have no voice profile or
# term rules. A pull writes nothing there. It needs a sign-in: CI sets
# KAPI_SERVER_TOKEN and KAPI_SERVER_URL from its secret, and on a developer's
# machine the pull uses the developer's own sign-in, whose stored token it can
# refresh. So this target alone leaves the KAPI_SERVER_* settings and
# KAPI_CONFIG_DIR, which the sign-in belongs to, out of the isolation. Every other
# setting holds. KAPI_UPDATE_CHANNEL and KAPI_NO_UPDATE_CHECK keep a release build
# from recording a channel or an update check in the developer's configuration.
# --no-files keeps the sync from rewriting the checkout's committed rules files
# (.kapi/rules.md,
# .claude/rules/) from the isolated store: the gates read the context from the
# store, not from those files.
import-dogfood-context: build ## Pull the repository's context from Bowrain into the isolated store the gates use
	$(filter-out KAPI_SERVER_% KAPI_CONFIG_DIR=%,$(KAPI_ISO_ENV)) KAPI_UPDATE_CHANNEL=stable KAPI_NO_UPDATE_CHECK=1 $(BIN_DIR)/kapi context sync --no-push --no-files -p $(CURDIR)/kapi.yaml

# Latency budgets: time kapi's everyday commands on this repository, cold and
# warm, against scripts/perf-budgets.json (docs/internals/performance.md). It
# reports by default; PERF_ENFORCE=1 fails on a measurement over budget.
perf-budget: import-dogfood-context ## Time kapi commands on this repository against the latency budgets
	$(KAPI_ISO_ENV) python3 scripts/perf-budget.py --kapi $(BIN_DIR)/kapi --project $(CURDIR)/kapi.yaml \
		$(if $(PERF_ENFORCE),--enforce) $(if $(PERF_JSON),--json $(PERF_JSON)) $(PERF_ARGS)

# The commit check's cost on web/docs (docs/internals/evals.md): once in a
# scratch project under the Tidewatch sample's context, then in place under
# this repository's recipe and the context import-dogfood-context pulled.
# host's TestMain clears KAPI_DATA_DIR, so the data root travels under a name
# of the benchmark's own.
bench-commit-check: import-dogfood-context ## Measure the commit check on web/docs under the sample's governance and the repository's own
	cd host && $(GOTEST) -run '^$$' -bench BenchmarkCommitCheck -benchtime 5x -count 2 .
	cd host && KAPI_COMMIT_COST_RECIPE=$(CURDIR)/kapi.yaml KAPI_COMMIT_COST_DATA_DIR=$(KAPI_ISO_DIR)/data/kapi \
		$(GOTEST) -run '^$$' -bench BenchmarkCommitCheck -benchtime 5x -count 2 .

check-governed-prose: build import-dogfood-context ## Gate: the collections holding distribution prose pass `kapi check`
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'packaging/nfpm.yaml' 'packaging/product-lines.json' \
		-p $(CURDIR)/kapi.yaml
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'apps/kapi-desktop/build/windows/info.json' \
		-p $(CURDIR)/kapi.yaml

# Check documentation prose on each PR. Failing findings block the check;
# advisory findings are reported. External standard names such as TBX and the
# XLIFF Glossary module are covered by advisory terminology rules.
check-docs-prose: build import-dogfood-context ## Gate: the documentation passes `kapi check` under the project's voice
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'web/docs/**/*.md' 'web/docs/**/*.mdx' \
		-p $(CURDIR)/kapi.yaml
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'bowrain/web/docs/docs/**/*.md' 'bowrain/web/docs/docs/**/*.mdx' \
		-p $(CURDIR)/kapi.yaml
	@# The two READMEs: prose kapi has always been able to read, that no
	@# collection declared. A reader meets the README before anything else.
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'README.md' 'bowrain/README.md' \
		-p $(CURDIR)/kapi.yaml
	@# The narration of the walkthrough videos. Viewers hear it, and its
	@# translations are generated from it.
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'harness/demos/*/demo.yaml' \
		-p $(CURDIR)/kapi.yaml
	@# NOT the agent skill, and not by omission. Gating host/skills reports 30
	@# failing findings, every one of them correct-by-design: @angular/localize and
	@# expo-localization are third-party identifiers, gen-l10n is a Flutter tool,
	@# and EVALS.md quotes user prompts verbatim because the skill description is
	@# intent-matching vocabulary — it must contain the words a user types.
	@# check-vocabulary.sh lists it under PENDING_SURFACES for the same reason.
	@# Deciding what a matching surface owes the vocabulary rule comes first.

check-reference-prose: build import-dogfood-context ## Register gate: the authored reference dossiers pass `kapi check` with no failing finding
	$(KAPI_ISO_ENV) $(BIN_DIR)/kapi check 'scripts/gen-refs/nativedocs/*/*.yaml' \
		-p $(CURDIR)/kapi.yaml

# Superseded by generate-reference-docs; kept as an alias for existing callers.
generate-format-docs: generate-reference-docs

generate-contract-types: ## Generate the shared TS contract, content-model, review and change-contract types and the content JSON Schema from Go
	$(GO) run $(GOTAGS) ./scripts/gen-contract-types

# The packages that own a migration list. Each has a TestMigrationLedgerRecord
# (core/storage.RecordOrCheckLedger), and migration-ledger runs only that test:
# recording a list needs no database, container or frontend tools.
# scripts/migrationledger stops, naming the file, when a migration a file
# declares was not recorded, so a package left off these lists cannot go
# unnoticed.
MIGRATION_LEDGER_PKGS := ./voice/ ./memory/ ./terms/ ./core/blockstore/sqlitestore/ ./core/firstseen/ ./core/history/ ./core/projectdb/ ./core/projector/ ./core/state/ ./core/workhome/ ./core/workspace/
MIGRATION_LEDGER_HOST_PKGS := . ./storage/graph/ ./venue/source/
MIGRATION_LEDGER_BOWRAIN_PKGS := ./migrations/ ./store/sqlitestore/
MIGRATION_LEDGER_RUN := -run '^TestMigrationLedgerRecord$$' -count=1

migration-ledger: i18n-catalogs ## Regenerate the committed migration ledgers (core/storage, bowrain/storage) after adding a migration
	@rm -rf $(CURDIR)/bin/migration-ledger && mkdir -p $(CURDIR)/bin/migration-ledger
	NEOKAPI_MIGRATION_LEDGER_RECORD=$(CURDIR)/bin/migration-ledger $(GO) test $(GOTAGS) $(MIGRATION_LEDGER_RUN) $(MIGRATION_LEDGER_PKGS)
	cd host && NEOKAPI_MIGRATION_LEDGER_RECORD=$(CURDIR)/bin/migration-ledger $(GO) test $(GOTAGS) $(MIGRATION_LEDGER_RUN) $(MIGRATION_LEDGER_HOST_PKGS)
	cd bowrain && NEOKAPI_MIGRATION_LEDGER_RECORD=$(CURDIR)/bin/migration-ledger $(GO) test $(GOTAGS) $(MIGRATION_LEDGER_RUN) $(MIGRATION_LEDGER_BOWRAIN_PKGS)
	@# migrationledger writes each file in the layout the repository formatter
	@# keeps, so no `vp fmt` pass follows.
	$(GO) run ./scripts/migrationledger -record $(CURDIR)/bin/migration-ledger

check-contract-types: ## Drift gate: fail if the committed TS contract types (contract, content, review, change) or content JSON Schema are stale vs. Go
	$(GO) run $(GOTAGS) ./scripts/gen-contract-types -check

test-contract-types: ## Test the contract-types generator and type-check the package with its type-level tests
	cd scripts/gen-contract-types && $(GOTEST_BASE) ./... -count=1
	cd packages/contract-types && vp check
	# vp check skips *.gen.ts (the workspace ignore set); tsc compiles them.
	cd packages/contract-types && vp run typecheck:generated

generate-translatability: ## Generate the W3C translatability table for the Go readers from packages/i18n-react (TS is the single definition)
	node --no-warnings --experimental-strip-types scripts/gen-translatability.ts

check-translatability: ## Drift gate: fail if core/translatability/data/w3c.json is stale vs. the TypeScript table
	node --no-warnings --experimental-strip-types scripts/gen-translatability.ts -check

# Both documentation sites and the shared diagram kit paint from one brand
# palette each, in OKLCH, under packages/ui/src/styles. Docusaurus wants sRGB
# hex, so the bridge is computed rather than hand-kept: three parallel
# encodings of one blue is how a site ends up shipping the starter theme's
# green. The generator links nothing from node_modules, so CI runs it without
# an install.
generate-docs-palette: ## Generate the Docusaurus + diagram-kit palettes from the canonical brand tokens
	node --no-warnings --experimental-strip-types packages/docs-palette/cli/gen-docs-palette.ts

generate-reference-pages: i18n-catalogs ## Generate static per-entry reference MDX pages (R4, #673) → web/docs/reference/{commands,formats,tools,checks}
	cd web && node --no-warnings --experimental-strip-types scripts/gen-reference-pages.ts

# ── Documentation Site ──────────────────────────────────────────────────────

docs-deps: ; cd web && vp install --frozen-lockfile
docs-dev: docs-wasm ; cd web && vp run start
docs-build: ; cd web && vp run build
docs-serve: ; cd web && vp run serve

# Stage the Vision Lab models same-origin (web/static/models/vision) so the
# browser can fetch them without CORS (GitHub release URLs are CORS-blocked for
# fetch()). The docs deploy git-pushes the built site, so files must stay under
# the 100 MB git limit: OCR models (det/rec/dict) ship whole; the ~132 MB layout
# model is split into <100 MB parts plus a "<name>.json" manifest, which the
# browser reassembles before inference (visionBridge.fetchModel). Staged at
# build, never committed (web/.gitignore covers static/models).
VISION_MODELS_REL := https://github.com/neokapi/neokapi/releases/download/vision-models-v1
fetch-vision-models: ## Stage Vision Lab models (OCR whole + layout chunked) → web/static/models/vision
	@mkdir -p web/static/models/vision
	@for f in ppocrv5_det.onnx ppocrv5_rec.onnx ppocrv5_dict.txt; do \
	  if [ ! -f web/static/models/vision/$$f ]; then \
	    gh release download vision-models-v1 -p $$f -O web/static/models/vision/$$f 2>/dev/null \
	      || curl -sSfL -o web/static/models/vision/$$f "$(VISION_MODELS_REL)/$$f"; \
	  fi; \
	done
	@if [ ! -f web/static/models/vision/ppdoclayoutv3.onnx.json ]; then \
	  tmp=$$(mktemp); \
	  gh release download vision-models-v1 -p ppdoclayoutv3.onnx -O $$tmp 2>/dev/null \
	    || curl -sSfL -o $$tmp "$(VISION_MODELS_REL)/ppdoclayoutv3.onnx"; \
	  bytes=$$(wc -c < $$tmp | tr -d ' '); \
	  ( cd web/static/models/vision && rm -f ppdoclayoutv3.onnx.part-* \
	    && split -b 94371840 "$$tmp" ppdoclayoutv3.onnx.part- ); \
	  parts=$$(cd web/static/models/vision && ls ppdoclayoutv3.onnx.part-* | sort | sed 's/.*/"&"/' | paste -sd, -); \
	  printf '{"parts":[%s],"bytes":%s}\n' "$$parts" "$$bytes" > web/static/models/vision/ppdoclayoutv3.onnx.json; \
	  rm -f $$tmp; \
	fi
	@echo "Staged Vision Lab models → web/static/models/vision"

# Output dir for the in-browser playground (gitignored; built locally or in CI).
WASM_DEMO_DIR := web/static/wasm

# Self-host @embedpdf/pdfium's wasm next to the kapi wasm so the browser PDF
# reader's bridge (packages/kapi-playground/src/pdfiumBridge.ts) can fetch it
# locally — no CDN, no Content-Type/streaming-compile constraints. Requires
# `vp install` to have populated node_modules. Best-effort: warns if absent so a
# non-PDF docs build still succeeds (PDF inspection then surfaces a clear error).
PDFIUM_WASM_SRC := node_modules/@embedpdf/pdfium/dist/pdfium.wasm
web-pdfium-wasm: ## Stage @embedpdf/pdfium wasm → web/static/wasm/pdfium.wasm
	@mkdir -p $(WASM_DEMO_DIR)
	@if [ -f "$(PDFIUM_WASM_SRC)" ]; then \
		cp "$(PDFIUM_WASM_SRC)" $(WASM_DEMO_DIR)/pdfium.wasm; \
		ls -lh $(WASM_DEMO_DIR)/pdfium.wasm | awk '{print "  staged",$$NF,$$5}'; \
	else \
		echo "  warning: $(PDFIUM_WASM_SRC) not found — run 'vp install'; browser PDF disabled"; \
	fi

# Stage SQLite's own wasm (@sqlite.org/sqlite-wasm) beside the engine: the
# engine's stores run on it, and @neokapi/engine loads it from beside the engine
# binary (precompressed, like kapi-cli.wasm.gz). The JavaScript half is bundled
# from the same pinned package, so the two are always one SQLite release.
# Requires `vp install`; warns when absent like the PDFium staging above, since
# the Go-only CI job that builds the engine has no node_modules and the docs job
# stages it after installing them.
SQLITE_WASM_SRC := node_modules/@sqlite.org/sqlite-wasm/dist/sqlite3.wasm
web-sqlite-wasm: ## Stage @sqlite.org/sqlite-wasm's sqlite3.wasm (+ .gz) → web/static/wasm/
	@mkdir -p $(WASM_DEMO_DIR)
	@if [ -f "$(SQLITE_WASM_SRC)" ]; then \
		cp "$(SQLITE_WASM_SRC)" $(WASM_DEMO_DIR)/sqlite3.wasm; \
		gzip -9 -f -k -c $(WASM_DEMO_DIR)/sqlite3.wasm > $(WASM_DEMO_DIR)/sqlite3.wasm.gz; \
		ls -lh $(WASM_DEMO_DIR)/sqlite3.wasm.gz | awk '{print "  staged",$$NF,$$5}'; \
	else \
		echo "  warning: $(SQLITE_WASM_SRC) not found; run 'vp install' (the browser engine cannot open its stores without it)"; \
	fi

web-wasm-cli: web-pdfium-wasm web-sqlite-wasm i18n-catalogs ## Build the in-browser kapi CLI (wasm) → web/static/wasm/kapi-cli.wasm
	@mkdir -p $(WASM_DEMO_DIR)
	cd kapi && GOOS=js GOARCH=wasm $(GO) build -o $(CURDIR)/$(WASM_DEMO_DIR)/kapi-cli.wasm ./cmd/kapi-wasm-cli
	@cp "$$($(GO) env GOROOT)/lib/wasm/wasm_exec.js" $(WASM_DEMO_DIR)/wasm_exec.js
	@# Precompress for the browser: the kit prefers kapi-cli.wasm.gz and inflates
	@# it via DecompressionStream('gzip'), so this works without the host having
	@# to set Content-Encoding (GitHub Pages / Docusaurus static serving do not).
	@gzip -9 -f -k -c $(WASM_DEMO_DIR)/kapi-cli.wasm > $(WASM_DEMO_DIR)/kapi-cli.wasm.gz
	@ls -lh $(WASM_DEMO_DIR)/kapi-cli.wasm | awk '{print "  built",$$NF,$$5}'
	@ls -lh $(WASM_DEMO_DIR)/kapi-cli.wasm.gz | awk '{print "  built",$$NF,$$5}'

# Stage the in-browser wasm for `docs-dev` when it's missing (a fresh checkout
# has none — the binaries are gitignored) OR stale (any engine Go source is newer
# than the built wasm). The freshness check means changing the engine and
# re-running `docs-dev` rebuilds automatically, instead of silently serving an
# old binary (which surfaced as missing exports / unsegmented output). Force a
# rebuild anytime with `make web-wasm-cli`.
#
# sqlite3.wasm is checked on its own: it changes with the pinned package (a
# lockfile bump, no Go change), and the staged copy has to match the JavaScript
# glue the docs bundle from that package.
WASM_SRC_DIRS := core cli kapi host providers memory terms voice
docs-wasm:
	@if [ -f $(WASM_DEMO_DIR)/kapi-cli.wasm.gz ] && \
	   [ -z "$$(find $(WASM_SRC_DIRS) -name '*.go' -newer $(WASM_DEMO_DIR)/kapi-cli.wasm.gz 2>/dev/null | head -1)" ]; then \
		echo "  wasm up to date in $(WASM_DEMO_DIR)"; \
	else \
		echo "  staging in-browser wasm (missing or engine sources changed)…"; \
		$(MAKE) web-wasm-cli; \
	fi
	@if [ -f "$(SQLITE_WASM_SRC)" ] && ! cmp -s "$(SQLITE_WASM_SRC)" $(WASM_DEMO_DIR)/sqlite3.wasm; then \
		echo "  staging sqlite3.wasm (missing or the package changed)…"; \
		$(MAKE) --no-print-directory web-sqlite-wasm; \
	fi

docs-verify-snippets: web-wasm-cli ## Verify every RunnableSnippet + scene smoke_contract runs green in wasm
	node --experimental-strip-types scripts/verify-snippets/harness.ts

kbf-smoke: web-wasm-cli ## Verify KBF Go(wasm)↔TS parity (serialization, preview, anchors, target validation, structure)
	node --experimental-strip-types scripts/verify-snippets/kbf-smoke.ts

# The learning labs (/learn) run the sample projects under samples/ in the
# browser engine. learn-gen writes the samples into the module the player
# seeds from; learn-verify runs every lab's chapters in Node against the wasm
# and holds each command to the exit code and output the chapter declares.
learn-gen: ## Write samples/ into packages/kapi-learn/src/samples.gen.ts (the learning labs' fixtures)
	node --experimental-strip-types scripts/learn-gen/gen.ts

learn-gen-check: ## Fail when samples.gen.ts is stale against samples/
	node --experimental-strip-types scripts/learn-gen/gen.ts --check

learn-verify: web-wasm-cli ## Run every learning lab's chapters in the wasm engine and hold them to their declared exit codes and output
	node --experimental-strip-types scripts/learn-verify/verify.ts

learn-samples: ## Write the Office documents the File conversion lab converts into web/static/samples/ (needs uv)
	uv run scripts/learn-gen/office.py

learn-samples-check: ## Fail when the committed Office samples differ from what scripts/learn-gen/office.py writes (needs uv)
	uv run scripts/learn-gen/office.py --check

kpz-smoke: build ## Verify the resumable .kpz workspace lifecycle (open→step→finish == one-shot; pack stable)
	bash scripts/kpz-smoke.sh $(BIN_DIR)/kapi

kpz-wasm-smoke: web-wasm-cli ## Verify .kpz workspace + kapi project run in the browser WASM engine (JSON + Office)
	GOROOT="$$($(GO) env GOROOT)" node --experimental-strip-types scripts/kpz-wasm-smoke.ts

wasm-surface-smoke: web-wasm-cli ## Verify no browser verb answers "unknown command", gaps explain themselves, and the labs' own argv still runs
	node --experimental-strip-types scripts/verify-snippets/command-surface-smoke.ts

change-wasm-smoke: web-wasm-cli ## Verify kapiRead, kapiApply and kapiDescribe in the browser WASM engine (read, edit, record, refusals)
	node --experimental-strip-types scripts/verify-snippets/change-smoke.ts

wasm-persist-smoke: web-wasm-cli ## Verify the browser engine keeps its workspace (Worker + opfs-sahpool) across reload, restart, a tab takeover, a reset and an export, and syncs through a folder, in headless Chromium
	node --experimental-strip-types scripts/wasm-persist/run.ts

# ── Pages publishing (local) ──────────────────────────────────────────────────
#
# Local equivalents of the docs-kapi.yml / docs-bowrain.yml / web-landing.yml +
# pages-deploy.yml chain: build each site with the PRODUCTION base URL pinned,
# then deploy via scripts/publish-pages.sh (clone neokapi.github.io, slot the
# builds, push with rebase-retry). The production base MUST be pinned or the
# live site 404s every asset (Vite/Docusaurus bake the base into the bundle).
# These are a manual escape hatch; the normal path is push-to-main → workflows.
# Pass PAGES_PUBLISH_YES=1 to skip the confirm prompt, DRY_RUN=1 to build-only.

BOWRAIN_LANDING_BASE := /web/bowrain/
NEOKAPI_DOCS_BASE    := /web/neokapi/
BOWRAIN_DOCS_BASE    := /web/bowrain/docs/

landing-build: ## Build the bowrain landing page (en + nb variants) with its production base URL → bowrain/web/landing/dist
	cd bowrain/web/landing && VITE_BASE=$(BOWRAIN_LANDING_BASE) vp run build
	cd bowrain/web/landing && VITE_BASE=$(BOWRAIN_LANDING_BASE) vp run build:nb

docs-build-prod: web-wasm-cli ## Build the kapi docs+landing site with the production base (set DOCS_CDN_URL so videos/models/images resolve from R2) → web/build
	cd web && DOCS_BASE_URL=$(NEOKAPI_DOCS_BASE) vp run build

bowrain-docs-build-prod: ## Build the standalone bowrain docs site with the production base → bowrain/web/docs/build
# bowrain/web/docs carries its own pnpm-workspace.yaml (packages: []), so it is
# already its own workspace root and needs no --ignore-workspace to stay out of
# the repo workspace. The flag would make pnpm skip that file and its settings.
	cd bowrain/web/docs && vp install
	cd bowrain/web/docs && DOCS_BASE_URL=$(BOWRAIN_DOCS_BASE) vpx docusaurus build

publish-landing: landing-build ## Build + deploy the bowrain landing page to neokapi.github.io (PAGES_PUBLISH_YES=1 to skip prompt)
	@bash scripts/publish-pages.sh bowrain-landing

publish-website: docs-build-prod bowrain-docs-build-prod ## Build + deploy the kapi & bowrain docs sites to neokapi.github.io (set DOCS_CDN_URL so assets resolve from R2)
	@bash scripts/publish-pages.sh neokapi-docs bowrain-docs

# ── Tools ────────────────────────────────────────────────────────────────────

# The versions match what CI runs and what wrote the committed *.pb.go files;
# scripts/check-tool-versions.py holds each copy to the others. golangci-lint
# v2 lives under the /v2 module path: the v1 path installs a v1 binary, which
# cannot read the version 2 .golangci.yml.
tools: ## Install development tools
	$(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
	$(GO) install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
	$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0

setup-remote: ## Install dependencies for cloud environments
	CLAUDE_CODE_REMOTE=true bash scripts/setup-remote.sh

doctor: ## Check this machine can build and test neokapi; report what is missing
	@bash scripts/doctor.sh

pre-push: ## Run checks relevant to your changes (mirrors CI)
	@./scripts/pre-push-check.sh

pre-push-all: audit-modules ## Run all checks regardless of changes
	@./scripts/pre-push-check.sh --all

gha-lint: ## Lint GitHub Actions workflow files
	@command -v actionlint >/dev/null 2>&1 || { echo "actionlint not installed."; exit 1; }
	actionlint

# ── Release ───────────────────────────────────────────────────────────────────
# Releases are tag-driven. `make release v=1.3.4` tags + pushes v1.3.4;
# release.yml then builds & publishes the CLI, desktop apps, Docker images,
# Homebrew casks and the plugin registry (macOS/Linux signed+notarized in CI).
# The Windows binaries come out as CI artifacts and are signed locally
# afterwards (SimplySign is a local Mac step) with `make release-windows`.

# Version is passed as v=1.3.4 (a leading "v" is tolerated, e.g. v=v1.3.4).
# The git tag is always vX.Y.Z; $(VER) is the bare X.Y.Z.
v   ?=
VER := $(patsubst v%,%,$(strip $(v)))
TAG := v$(VER)

.PHONY: release release-windows release-winget release-bowrain release-bowrain-windows release-coordinated

release: ## Tag + push a kapi release (v=1.3.4 → tag v1.3.4); CI builds & publishes the rest
	@[ -n "$(strip $(v))" ] || { echo "usage: make release v=1.3.4"; exit 1; }
	@echo "$(VER)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+' || { echo "✗ version must look like 1.3.4 (got '$(v)')"; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "✗ working tree not clean"; exit 1; }
	@test "$$(git rev-parse --abbrev-ref HEAD)" = "main" || { echo "✗ not on main"; exit 1; }
	@git fetch --quiet origin main
	@test "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" || { echo "✗ local main is not in sync with origin/main"; exit 1; }
	@git rev-parse "$(TAG)" >/dev/null 2>&1 && { echo "✗ tag $(TAG) already exists"; exit 1; } || true
	@git ls-remote --exit-code --tags origin "$(BTAG)" >/dev/null 2>&1 || { \
	  printf '\n⚠️  No %s release found. The kapi CLI container image (ghcr.io/neokapi/kapi:%s)\n' "$(BTAG)" "$(VER)"; \
	  printf '    bundles the kapi-bowrain plugin and is SKIPPED unless a matching %s release\n' "$(BTAG)"; \
	  printf '    publishes its archives — samples and GitLab CI pull that image. Cut them together:\n'; \
	  printf '        make release-coordinated   (or run make release-bowrain v=%s right after this).\n\n' "$(VER)"; \
	}
	@printf "Tag and push %s at %s? [y/N] " "$(TAG)" "$$(git rev-parse --short HEAD)"; read ok; [ "$$ok" = "y" ] || { echo aborted; exit 1; }
	git tag -a "$(TAG)" -m "Release $(TAG)"
	git push origin "$(TAG)"
	@echo ""
	@echo "Pushed $(TAG). Follow CI with:  gh run watch"
	@echo "After CI finishes, sign Windows (with SimplySign Desktop logged in):"
	@echo "    make release-windows v=$(VER)"

release-windows: ## Sign the Windows artifacts, finalize the release, and dispatch winget (after CI; SimplySign logged in)
	@[ -n "$(strip $(v))" ] || { echo "usage: make release-windows v=1.3.4"; exit 1; }
	JSIGN_KEYSTORE="$${JSIGN_KEYSTORE:-$$HOME/simplysign-pkcs11.cfg}" \
		./scripts/publish-windows-signed.sh "$(TAG)"
	@echo "(winget.yml is dispatched automatically once the signed assets are up; SKIP_WINGET=1 to opt out)"

release-winget: ## Re-dispatch the winget update (release-windows already does this; needs WINGET_TOKEN + `komac new` bootstrap)
	@[ -n "$(strip $(v))" ] || { echo "usage: make release-winget v=1.3.4"; exit 1; }
	gh workflow run winget.yml --repo neokapi/neokapi -f tag="$(TAG)"

# ── Bowrain release track (independent of kapi; tag bowrain-vX.Y.Z) ───────────
# The kapi-bowrain plugin, Bowrain Desktop, and bowrain-server images release on
# their own cadence via release-bowrain.yml. Cut bowrain from a commit whose
# kapi-bowrain plugin matches a released kapi (the two share the framework + cli
# modules); they need not be the same commit, but keep them close.
BTAG := bowrain-v$(VER)

release-bowrain: ## Tag + push a bowrain release (v=2.1.0 → tag bowrain-v2.1.0); CI builds & publishes the rest
	@[ -n "$(strip $(v))" ] || { echo "usage: make release-bowrain v=2.1.0"; exit 1; }
	@echo "$(VER)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+' || { echo "✗ version must look like 2.1.0 (got '$(v)')"; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "✗ working tree not clean"; exit 1; }
	@test "$$(git rev-parse --abbrev-ref HEAD)" = "main" || { echo "✗ not on main"; exit 1; }
	@git fetch --quiet origin main
	@test "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" || { echo "✗ local main is not in sync with origin/main"; exit 1; }
	@git rev-parse "$(BTAG)" >/dev/null 2>&1 && { echo "✗ tag $(BTAG) already exists"; exit 1; } || true
	@printf "Tag and push %s at %s? [y/N] " "$(BTAG)" "$$(git rev-parse --short HEAD)"; read ok; [ "$$ok" = "y" ] || { echo aborted; exit 1; }
	git tag -a "$(BTAG)" -m "Release $(BTAG)"
	git push origin "$(BTAG)"
	@echo ""
	@echo "Pushed $(BTAG). Follow CI with:  gh run watch"
	@echo "After CI finishes, sign Windows (with SimplySign Desktop logged in):"
	@echo "    make release-bowrain-windows v=$(VER)"

release-bowrain-windows: ## Sign the Bowrain Windows artifacts + publish its update feed (after CI; SimplySign logged in)
	@[ -n "$(strip $(v))" ] || { echo "usage: make release-bowrain-windows v=2.1.0"; exit 1; }
	JSIGN_KEYSTORE="$${JSIGN_KEYSTORE:-$$HOME/simplysign-pkcs11.cfg}" \
		./scripts/publish-windows-signed.sh "$(BTAG)"
	@echo "(winget is kapi-only and is skipped for bowrain tags; the Windows update feed is dispatched automatically)"

# ── Coordinated release (kapi + bowrain land in the package managers together) ─
# For a joint launch only — routine ships still use `make release` /
# `make release-bowrain` independently. Dispatches release-coordinated.yml, which
# builds both tracks and holds their tap/registry publishes behind the
# `coordinated-release` GitHub Environment; approve both pending deployments at
# once (Actions UI) and they publish within seconds of each other. Leave a
# version blank to gate only the other track. Requires the environment to have
# required reviewers configured.
release-coordinated: ## Joint launch: kapi=1.3.4 bowrain=2.1.0 → dispatch + manual-approve both publishes together
	@[ -n "$(strip $(kapi))$(strip $(bowrain))" ] || { echo "usage: make release-coordinated kapi=1.3.4 bowrain=2.1.0 (either may be blank)"; exit 1; }
	gh workflow run release-coordinated.yml --repo neokapi/neokapi --ref main \
		-f kapi_version="$(strip $(kapi))" -f bowrain_version="$(strip $(bowrain))"
	@echo ""
	@echo "Dispatched. Both tracks build, then wait at the 'coordinated-release' gate."
	@echo "Approve both pending deployments together:  gh run watch  (or the Actions UI)"

# ── Clean ────────────────────────────────────────────────────────────────────

clean: ## Remove all build artifacts
	rm -rf bin coverage
	@$(MAKE) -C bowrain clean

# ── Help ─────────────────────────────────────────────────────────────────────

help: ## Show this help
	@awk '/^# ── / { \
		gsub(/# ── /, ""); gsub(/ ─+$$/, ""); category = $$0; next \
	} \
	/^[a-zA-Z0-9_-]+:.*## / { \
		match($$0, /## (.*)/); desc = substr($$0, RSTART+3); \
		match($$0, /^[a-zA-Z0-9_-]+/); target = substr($$0, RSTART, RLENGTH); \
		targets[++n] = target; descs[n] = desc; cats[n] = category \
	} \
	END { \
		cur = ""; \
		for (i = 1; i <= n; i++) { \
			if (cats[i] != cur) { cur = cats[i]; printf "\n\033[1m%s\033[0m\n", cur } \
			printf "  \033[36m%-28s\033[0m %s\n", targets[i], descs[i] \
		} \
		printf "\n" \
	}' $(MAKEFILE_LIST)
	@echo "  Sub-Makefile:  make -C bowrain help"
	@echo ""

.PHONY: all help $(BOTH_TARGETS) test test-fast test-unit test-race test-verbose test-integration fuzz \
        check-eval batch-eval batch-eval-publish context-eval context-eval-publish context-eval-validate check-models update-model-prices update-model-catalog \
        contract-audit contract-audit-all contract-audit-clean okapi-failsafe-reports \
        fmt vet lint plugins-vet plugins-lint ci-lint-framework ci-lint-scripts ci-lint-platform ci-lint-plugins ci-lint-kapi-desktop ci-lint-tags ci-lint-affected warm-lint-cache check check-framework check-bowrain check-lockfile-idempotent reliability-checklist warm-build-cache warm-race-cache workspace-paths test-parallel \
        test-framework test-cli test-kapi test-platform test-bowrain-plugin test-bowrain \
        test-plugins test-sat-plugin test-check-plugin test-vision-plugin test-asr-plugin test-pdfium-plugin \
        bowrain-desktop-test \
        ci-test-framework ci-test-cli ci-test-kapi ci-test-platform \
        ci-test-bowrain ci-test-kapi-desktop ci-test-bowrain-desktop ci-test-all \
        ci-frontend ci-frontend-packages ci-kapi-desktop-frontend ci-bowrain-desktop-frontend ci-i18n-react ci-build ci-tidy \
        audit-modules audit-vite-alias check-module-boundaries check-ts-license-boundary \
        build build-all build-server build-worker build-kapi-bowrain-plugin build-bowrain-plugin build-bowrain build-headless \
        plugin-bundle dev-skills \
        install install-kapi-bowrain-plugin \
        frontend-check-all \
        build-kapi-desktop kapi-desktop-dev kapi-desktop-test regen-kapimart-sample regen-compass-sample \
        kapi-desktop-lint kapi-desktop-lint-deps \
        kapi-desktop-frontend-deps kapi-desktop-frontend-dev kapi-desktop-frontend-build \
        kapi-desktop-frontend-test kapi-desktop-frontend-check kapi-desktop-extract \
        kapi-desktop-bindings bowrain-desktop-bindings wails-bindings check-wails-bindings \
        check-kapi-desktop-bindings check-bowrain-desktop-bindings wails3-cli \
        bowrain-app-extract bowrain-ctrl-extract bowrain-mobile-extract \
        kapi-i18n-generate kapi-cli-i18n-generate telemetry-names i18n-react-build i18n-catalogs \
        l10n l10n-build l10n-extract l10n-converge l10n-pseudo l10n-compile \
        l10n-verify l10n-derived-paths l10n-loop-owned-paths l10n-owned-paths l10n-loop-locale-paths \
        l10n-extract-globs check-app-wording check-docs-wording verb-sweep l10n-extract-warnings-check l10n-extract-warnings-baseline l10n-review-export \
        l10n-context-import \
        l10n-collapse-check l10n-report l10n-content-pairs l10n-content-check \
        l10n-orphans l10n-orphans-report l10n-stale-report \
        app-qps kapi-desktop-qps bowrain-app-qps bowrain-ctrl-qps bowrain-mobile-qps \
        flow-editor-deps flow-editor-check flow-editor-test \
        kapi-storybook kapi-storybook-build bowrain-storybook bowrain-storybook-build \
        cover test-e2e test-e2e-kapi gate-conformance test-e2e-bowrain test-e2e-cloud \
        face-parity face-parity-update \
        bench bench-build bench-run bench-run-full bench-stress fetch-okapi-testdata \
        logo og-card harness-deps harness-check harness-videos \
        harness-seed harness-record harness-narrate harness-package harness-videos-all harness-videos-staged docs-screenshots \
        publish-cdn-wasm publish-cdn-vision-models publish-cdn-videos publish-cdn-bowrain-videos \
        publish-cdn-images publish-cdn-bowrain-images publish-cdn-all \
        fetch-corpus publish-corpus corpus-sweep \
        generate-format-docs generate-reference-docs check-reference-docs check-reference-prose generate-reference-pages \
        import-dogfood-context bench-commit-check \
        generate-contract-types check-contract-types test-contract-types \
        generate-translatability check-translatability \
        generate-docs-palette \
        docs-deps docs-dev docs-wasm docs-build docs-serve docs-verify-snippets \
        learn-gen learn-gen-check learn-verify learn-samples learn-samples-check \
        kbf-smoke kpz-smoke kpz-wasm-smoke wasm-surface-smoke change-wasm-smoke wasm-persist-smoke web-sqlite-wasm \
        test-stores-oneconn test-host-oneconn test-wasm-stores \
        landing-build landing-build-nb docs-build-prod bowrain-docs-build-prod publish-landing publish-website \
        emails-frontend-deps emails-extract \
        landing-frontend-deps landing-extract \
        tools setup-remote doctor gha-lint clean \
        _fw-fmt _fw-test _fw-test-fast _fw-test-unit _fw-test-race _fw-test-verbose _fw-test-integration \
        _fw-vet _fw-lint _fw-proto _fw-deps _fw-deps-update
