# ZQK Makefile
# Overlay/export installs this file as dest/Makefile via
# scripts/open-core/install-community-makefile.sh.
# Binary basename comes from brand.executable_name in
# config/zqk-local.yaml (wins) then config/zqk.yaml (default zqk).

.PHONY: help all bootstrap-archive sync-main compile-bin zqk clean test test-unit test-unit-all test-perf test-failclosed-audit test-race test-integration test-integration-go test-coverage test-coverage-html lint vet verify gate-release zqk-vet

.DEFAULT_GOAL := all

BRAND_CONFIG := $(firstword $(wildcard config/zqk-local.yaml config/zqk.yaml))
ifeq ($(BRAND_CONFIG),)
BRAND_EXE := zqk
else
BRAND_EXE := $(shell awk '/^[[:space:]]*executable_name:/{gsub(/["\047]/, "", $$2); print $$2; exit}' $(BRAND_CONFIG))
ifeq ($(strip $(BRAND_EXE)),)
BRAND_EXE := zqk
endif
endif

BIN = bin/$(BRAND_EXE)
BRAND_ENV_PREFIX := $(shell printf '%s' '$(BRAND_EXE)' | tr 'abcdefghijklmnopqrstuvwxyz-' 'ABCDEFGHIJKLMNOPQRSTUVWXYZ_')
ifeq ($(strip $(BRAND_ENV_PREFIX)),)
BRAND_ENV_PREFIX := ZQK
endif
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
ifdef SOURCE_DATE_EPOCH
BUILD_DATE ?= $(shell date -u -r $(SOURCE_DATE_EPOCH) '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || date -u -d @$(SOURCE_DATE_EPOCH) '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || date -u '+%Y-%m-%dT%H:%M:%SZ')
else
BUILD_DATE ?= $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
endif
# Public module path after the bounded community rewrite.
LDFLAGS = -s -w \
          -X github.com/zqk-os/zqk/cmd/zqk/app.version=$(VERSION) \
          -X github.com/zqk-os/zqk/cmd/zqk/app.buildDate=$(BUILD_DATE) \
          -X github.com/zqk-os/zqk/cmd/zqk/app.gitCommit=$(GIT_COMMIT)

# Dynamic help generation
help:
	@echo "ZQK — binary name is brand.executable_name ($(BRAND_EXE))"
	@echo ""
	@echo "Build & Code Generation:"
	@echo "  make / make all       Build ./$(BIN)"
	@echo "  make codegen          Run spec & command builder codegen and refresh bootstrap archive"
	@echo "  make clean            Remove bin/*"
	@echo ""
	@echo "Verification & Gates (Single Source of Truth: config/gates.yaml):"
	@echo "  make lint             Run fast AST hygiene checks (paths, perms, CLI names)"
	@echo "  make vet              Run full verification engine (hygiene, tree_police, payload)"
	@echo "  make verify           Full pre-commit validation (vet + unit tests)"
	@echo "  make gate-release     Full release gate (verify + integration tests)"
	@echo ""
	@echo "Testing:"
	@echo "  make test             Run both unit and integration tests"
	@echo "  make test-unit        Run partitioned unit tests (pkg/... & cmd/...)"
	@echo "  make test-unit-all    Run full non-short unit tests"
	@echo "  make test-integration Run full integration suite (Go integration tests + release gates)"
	@echo "  make test-integration-go Run build-tagged Go integration tests (-tags integration)"
	@echo "  make test-coverage    Run unit tests with coverage profile and print summary table"
	@echo "  make test-coverage-html Generate HTML visual test coverage report (coverage.html)"
	@echo ""
	@echo ""
	@echo "Scheduler CLI: ./$(BIN) scheduler start|stop|status"
	@echo "Run ./$(BIN) from this directory. Do not export a project-root environment variable."

bootstrap-archive:
	@if [ -f scripts/build-bootstrap-archive.sh ]; then \
		$(SHELL) scripts/build-bootstrap-archive.sh "$$(pwd)" && echo "✓ Bootstrap archive ready"; \
	elif [ -f pkg/bootstrap/archive/bootstrap.tar.gz ]; then \
		echo "✓ Pre-built bootstrap archive present"; \
	else \
		echo "Error: no bootstrap archive or builder found" >&2; exit 1; \
	fi

sync-main:
	@CUR_BRANCH="$$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo "")"; \
	if [ "$$CUR_BRANCH" = "main" ] || [ "$$CUR_BRANCH" = "master" ]; then \
		git -c core.fsmonitor=false fetch --no-tags origin main && \
		git -c core.fsmonitor=false merge --ff-only origin/main; \
	else \
		git -c core.fsmonitor=false fetch --no-tags origin main && \
		BEHIND="$$(git rev-list --count HEAD..origin/main 2>/dev/null || echo 0)"; \
		if [ "$$BEHIND" = "0" ]; then \
			echo "✓ Branch '$$CUR_BRANCH' is already up-to-date with origin/main."; \
		elif git -c core.fsmonitor=false merge --no-edit origin/main; then \
			echo "✓ Cleanly merged origin/main into '$$CUR_BRANCH'."; \
		else \
			UNMERGED="$$(git diff --name-only --diff-filter=U)"; \
			OTHER=""; HAS_BOOT=0; \
			for p in $$UNMERGED; do \
				case "$$p" in \
					pkg/bootstrap/archive/bootstrap.tar.gz|pkg/bootstrap/archive/manifest.txt) HAS_BOOT=1 ;; \
					*) OTHER="$$OTHER $$p" ;; \
				esac; \
			done; \
			if [ -n "$$OTHER" ]; then \
				echo "❌ Non-bootstrap merge conflicts remain:$$OTHER" >&2; \
				echo "Resolve those files, run 'make bootstrap-archive' if specs changed, then commit." >&2; \
				exit 1; \
			fi; \
			if [ "$$HAS_BOOT" -eq 1 ]; then \
				echo "⚙️  Auto-resolving bootstrap archive conflict via make bootstrap-archive..."; \
				git checkout --ours pkg/bootstrap/archive/bootstrap.tar.gz pkg/bootstrap/archive/manifest.txt 2>/dev/null || true; \
				$(MAKE) bootstrap-archive && \
				git add pkg/bootstrap/archive/bootstrap.tar.gz pkg/bootstrap/archive/manifest.txt && \
				git commit --no-edit && \
				echo "✓ Resolved bootstrap archive conflict and committed merge with origin/main."; \
			else \
				exit 1; \
			fi; \
		fi; \
	fi

compile-bin: bootstrap-archive
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/zqk
	ln -sf $(BRAND_EXE) bin/$(BRAND_EXE)-mcp-ide-adapter
	ln -sf $(BRAND_EXE) bin/$(BRAND_EXE)-pw
	ln -sf $(BRAND_EXE) bin/$(BRAND_EXE)-amb
	ln -sf $(BRAND_EXE) bin/$(BRAND_EXE)-sched
	ln -sf $(BRAND_EXE) bin/$(BRAND_EXE)-overseer

codegen: compile-bin
	@echo "Generating builders from specs..."
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-command-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-instance-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-config-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-api-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-profile-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-lifecycle-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system generate-trait-builders --overwrite --allow-degraded
	@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system sync-id-prefixes-from-specs --apply --dry-run=false --allow-degraded
	-@$(BRAND_ENV_PREFIX)_DEV_CODEGEN=1 ./$(BIN) system sync-glossary-from-specs --apply --dry-run=false --allow-degraded
	@$(MAKE) bootstrap-archive
	@$(MAKE) compile-bin

all: codegen

build: all
build-all: all
zqk: compile-bin

# Host-friendly test resource governance (ADR_TEST_RESOURCE_GOVERNANCE_AND_FORK_BOMB_PREVENTION.md).
# By default, local test runs yield CPU priority (nice -n 10) and bound package/test parallelism
# so critical host workloads (overseer, daemons, IDE) are never starved.
# Set TEST_PERF=1 (or run `make test-perf`) for intentional high-throughput performance runs.
TEST_PERF ?= 0
ifeq ($(TEST_PERF),1)
  TEST_RUNNER_PREFIX := ZQK_TEST_UNBOUNDED_RESOURCES=1
  TEST_PARALLEL_FLAGS :=
else
  TEST_RUNNER_PREFIX := nice -n 10
  TEST_PARALLEL_FLAGS := -p 2 -parallel 2
endif

test-unit:
	$(TEST_RUNNER_PREFIX) go test -short $(TEST_PARALLEL_FLAGS) -timeout 15m ./pkg/... ./cmd/... ./internal/... ./ext/...
	@if [ -d examples/swarms/code-eval/failclosed_audit ]; then (cd examples/swarms/code-eval/failclosed_audit && $(TEST_RUNNER_PREFIX) go test -short -timeout 1m .); fi

test-unit-all:
	$(TEST_RUNNER_PREFIX) go test $(TEST_PARALLEL_FLAGS) -timeout 20m ./pkg/... ./cmd/... ./internal/... ./ext/...
	@if [ -d examples/swarms/code-eval/failclosed_audit ]; then (cd examples/swarms/code-eval/failclosed_audit && $(TEST_RUNNER_PREFIX) go test -timeout 1m .); fi

test-perf:
	@$(MAKE) TEST_PERF=1 test-unit-all

test-failclosed-audit:
	@if [ -d examples/swarms/code-eval/failclosed_audit ]; then (cd examples/swarms/code-eval/failclosed_audit && $(TEST_RUNNER_PREFIX) go test -v -timeout 1m .); fi

test-race:
	$(TEST_RUNNER_PREFIX) go test -race -short $(TEST_PARALLEL_FLAGS) -timeout 10m ./pkg/goroutinelabels/... ./pkg/concurrency/... ./pkg/bufferpool/... ./pkg/coordination/... ./pkg/agentfeed/... ./pkg/mcp/... ./pkg/ambience/... ./pkg/storage/... ./pkg/scheduler/... ./pkg/ambient/... ./pkg/mesh/...

test-integration-go:
	$(TEST_RUNNER_PREFIX) go test -tags integration $(TEST_PARALLEL_FLAGS) -timeout 10m ./pkg/storage -run TestAdversarialConcurrency
	$(TEST_RUNNER_PREFIX) go test -tags integration $(TEST_PARALLEL_FLAGS) -timeout 10m ./pkg/testdiscovery

test-integration: all test-integration-go
	$(BRAND_ENV_PREFIX)_SHARED_TEST_BIN="$$(pwd)/$(BIN)" sh scripts/open-core/test-public-release-gates.sh

test-coverage:
	$(TEST_RUNNER_PREFIX) go test -short $(TEST_PARALLEL_FLAGS) -timeout 15m -coverprofile=coverage.out -covermode=atomic ./pkg/... ./cmd/... ./internal/... ./ext/...
	python3 scripts/open-core/generate-coverage-summary.py coverage.out "Whole-Project Test Coverage"

test-coverage-html: test-coverage
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage HTML report generated at coverage.html"
 
test: test-unit test-integration

bin/zqk-vet: $(shell find pkg cmd -name '*.go') config/gates.yaml
	@mkdir -p bin
	go build -trimpath -o bin/zqk-vet ./cmd/zqk-vet

zqk-vet: bin/zqk-vet

lint: bin/zqk-vet
	sh scripts/scan-secrets.sh .
	./bin/zqk-vet --suite hygiene

vet: compile-bin bin/zqk-vet
	sh scripts/scan-secrets.sh .
	./bin/zqk-vet --suite all

check-fd-leaks:
	sh scripts/open-core/check-process-fd-leaks.sh

verify: vet check-fd-leaks test-unit

gate-release: vet check-fd-leaks test-integration

clean:
	rm -rf bin/* coverage.out coverage.html
