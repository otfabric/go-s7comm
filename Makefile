# Self-documented Makefile (https://marmelab.com/blog/2016/02/29/auto-documented-makefile.html)
# Run 'make' or 'make help' to list targets.

.DEFAULT_GOAL := help

.PHONY: help all check test test-race coverage coverage-check coverage-pkg-check cover e2e fuzz fuzz-targets cross bench bench-smoke lint lint-ci vuln fmt vet vet-386 clean test-interop interop plus plus-coverage plus-example plus-interop plus-harness plus-harness-images docs-check generate generate-check openness-schemas openness-generate openness-check

# Parent otfabric/go.work may pin older modules; isolate toolchain commands.
export GOWORK := off

# Pinned s7comm-interop v0.12.0 multi-arch index digests (override to test other builds).
SNAP_INTEROP_NATIVE_IMAGE ?= ghcr.io/otfabric/s7comm-interop-native@sha256:72baa48ac232f283aaa77ffe84e6c23803f5426dcba1ad4eef42ea72d601ac70
SNAP_INTEROP_PYTHON_IMAGE ?= ghcr.io/otfabric/s7comm-interop-python@sha256:23e86a4ca68ba270008d60750194eaff0caff2909b14c99858d7aef04460c345

help: ## Show this help
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z0-9_-]+:.*?## / {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

all: ## Format, vet, and test
	@echo "Running all: fmt, vet, test"
	@$(MAKE) fmt vet test

# Same value as coverage-min in .github/workflows/ci.yml; raise both together.
COVER_MIN := 90
# Per-package floor (TEST-012): the lowest package, client, measures 92.6 %.
COVER_PKG_MIN := 90
FUZZTIME ?= 10s

# Build tag for the interop package (excluded from default ./... builds).
INTEROP_TAGS := interop

# docsync release of docs-check (DOC-008).
DOCSYNC_VERSION := v0.6.1

check: fmt lint lint-ci vuln vet vet-386 test coverage-pkg-check plus docs-check ## Run all checks

test: ## Run unit tests with race detector
	@echo "Running tests"
	@go test -count=1 -race ./...

e2e: ## Run the end-to-end suite: the client against a simulated PLC on loopback
	@echo "Running end-to-end tests"
	@go test -count=1 -race ./e2e/...

test-race: test ## Alias for race-enabled test run

bench: ## Run benchmarks (discovery, probe, compare, wire parsers)
	@echo "Running benchmarks"
	@go test -count=1 -bench=. -benchmem ./...

bench-smoke: ## Run every benchmark once, without the tests (does each still run?)
	@echo "Running every benchmark once"
	@go test -count=1 -run '^$$' -bench=. -benchtime=1x ./...

coverage: ## Run tests with coverage (writes coverage.out)
	@echo "Running coverage"
	@go test -count=1 -race -coverprofile=coverage.out -covermode=atomic ./...

coverage-check: coverage ## Fail below COVER_MIN (the go-ci coverage-min)
	@total=$$(go tool cover -func=coverage.out | awk '/^total:/ {sub("%","",$$3); print $$3}'); \
	awk -v t="$$total" -v m="$(COVER_MIN)" 'BEGIN { if (t+0 < m+0) { printf "coverage %.1f%% < %s%%\n", t, m; exit 1 } else printf "coverage %.1f%% >= %s%%\n", t, m }'

# Reads a coverage profile and fails when a package in it is below COVER_PKG_MIN.
PKG_COVERAGE = awk -v m="$(COVER_PKG_MIN)" 'NR > 1 { n[$$1] = $$2; if ($$3 > 0) h[$$1] = 1 } \
	END { for (k in n) { p = k; sub(/\/[^\/]*$$/, "", p); s[p] += n[k]; if (k in h) c[p] += n[k] } \
	for (p in s) { v = 100 * c[p] / s[p]; if (v < m) { printf "%s: %.1f%% < %s%%\n", p, v, m; bad = 1 } } exit bad }'

coverage-pkg-check: coverage ## Fail when a package is below COVER_PKG_MIN
	@$(PKG_COVERAGE) coverage.out

# The nested module, which go commands in the root leave out.
plus: plus-coverage plus-example ## Lint, vulnerabilities, vet, tests and coverage of the nested module plus, and its example
	@echo "Checking module plus"
	@cd plus && staticcheck -tags=$(INTEROP_TAGS) ./... && golangci-lint run ./... && govulncheck ./...
	@cd plus && go vet -tags=$(INTEROP_TAGS) ./...

plus-coverage: ## Tests of module plus with the race detector; fail below COVER_MIN or COVER_PKG_MIN
	@echo "Running tests of module plus"
	@cd plus && go test -count=1 -race -covermode=atomic -coverprofile=coverage.out ./...
	@cd plus && $(PKG_COVERAGE) coverage.out
	@cd plus && go tool cover -func=coverage.out | awk -v m="$(COVER_MIN)" '/^total:/ { sub("%", "", $$3); printf "plus: coverage %.1f%%\n", $$3; exit ($$3+0 < m+0) }'

# A module of its own, so that no release takes it along. It is built against the two modules
# beside it.
PLUS_EXAMPLE := plus/examples/project

plus-example: ## Lint, vulnerabilities, vet and tests of the example with a TIA Portal project
	@echo "Checking $(PLUS_EXAMPLE)"
	@cd $(PLUS_EXAMPLE) && go mod tidy -diff && go vet -tags=$(INTEROP_TAGS) ./... && staticcheck -tags=$(INTEROP_TAGS) ./... && golangci-lint run ./... && govulncheck ./...
	@cd $(PLUS_EXAMPLE) && go test -count=1 -race ./...

cover: coverage ## Open coverage report in browser
	@echo "Opening coverage report"
	@go tool cover -html=coverage.out

# Directories of the modules, for the targets below that run in each.
MODULES := . plus $(PLUS_EXAMPLE)

vet-386: ## Typecheck every module and its tests for a 32-bit architecture (no tests run)
	@echo "Running go vet for linux/386"
	@for m in $(MODULES); do (cd $$m && GOOS=linux GOARCH=386 go vet -tags=$(INTEROP_TAGS) ./...) || exit 1; done

fuzz-targets: ## List every Fuzz target as "package target module-directory", one per line
	@for m in $(MODULES); do (cd $$m && for pkg in $$(go list ./...); do \
		for t in $$(go test -list '^Fuzz' $$pkg | grep '^Fuzz'); do echo "$$pkg $$t $$m"; done; \
	done); done

fuzz: ## Run every Fuzz target for FUZZTIME (targets discovered, never listed)
	@for m in $(MODULES); do (cd $$m && for pkg in $$(go list ./...); do \
		for t in $$(go test -list '^Fuzz' $$pkg | grep '^Fuzz'); do \
			echo "fuzz $$pkg $$t"; \
			go test -run '^$$' -fuzz "^$$t$$" -fuzztime $(FUZZTIME) $$pkg || exit 1; \
		done; \
	done) || exit 1; done

cross: ## Cross-compile without cgo for supported platforms
	@for p in linux/amd64 linux/arm64 linux/arm darwin/arm64 windows/amd64; do for m in $(MODULES); do \
		echo "build $$p $$m"; \
		(cd $$m && CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go build -o /dev/null ./...) || exit 1; \
	done; done

lint: ## Run staticcheck (includes -tags=interop for ./interop)
	@echo "Running staticcheck"
	@staticcheck -tags=$(INTEROP_TAGS) ./...

lint-ci: ## Run golangci-lint (build-tags include interop; see .golangci.yml)
	@echo "Running golangci-lint"
	@golangci-lint run ./...

vuln: ## Run govulncheck
	@echo "Running govulncheck"
	@govulncheck ./...

fmt: ## Format Go code with gofmt
	@echo "Running gofmt"
	@gofmt -w .
	@echo "Running go fmt"
	@go fmt ./...

vet: ## Run go vet (includes -tags=interop compile of ./interop)
	@echo "Running go vet"
	@go vet -tags=$(INTEROP_TAGS) ./...
	@echo "Typechecking interop package (no tests run)"
	@go test -tags=$(INTEROP_TAGS) -count=1 -run=^$$ ./interop/

# The documents against the code (DOC-008): docsync, as docs-check.yml runs it.
docs-check: ## Check that the documents agree with the code (docsync)
	@go run github.com/otfabric/docsync@$(DOCSYNC_VERSION) check .

# The generated code that is kept to be compiled and tested (TEST-011).
GENERATED := internal/gentest/plant internal/gentest/truth internal/gentest/truth300 internal/gentest/writes internal/gentest/writes300 \
	plus/internal/gentest $(PLUS_EXAMPLE)/typed

generate: ## Write the kept generated code again with package gen, and with plus/gen
	@go test -count=1 -run '^TestKept$$' ./gen -update
	@cd plus && go test -count=1 -run '^TestKept$$' ./gen -update
	@cd $(PLUS_EXAMPLE) && go test -count=1 -run '^TestKept$$' ./generate -update

generate-check: generate ## Fail when the kept generated code is not what the generators write
	@git diff --exit-code --stat -- $(GENERATED) || { echo "The kept code is out of date: run make generate and commit the result."; exit 1; }

# Siemens' schemas of TIA Portal Openness, in the private repository
# otfabric/tia-portal-openness-schema: their terms do not permit to publish them. Nothing
# here needs them but these targets. A new commit is a change to review: run
# openness-generate and look at what TestGrammarIsRead says.
OPENNESS_REPO := https://github.com/otfabric/tia-portal-openness-schema
OPENNESS_REF := 9700262a3bf9a3f1a2cf552df88dd8ddd09282d6
OPENNESS_DIR ?= .openness-schemas
OPENNESS_API = $(OPENNESS_DIR)/schemas
OPENNESS_GEN = go run ./internal/cmd/opennessgen -schemas "$(OPENNESS_API)" -out project/zz_openness.go

openness-schemas: ## Fetch the schemas of TIA Portal Openness at the pinned commit (needs access to the private repository)
	@if [ -d "$(OPENNESS_DIR)/.git" ]; then git -C "$(OPENNESS_DIR)" fetch -q origin; else git clone -q "$(OPENNESS_REPO)" "$(OPENNESS_DIR)"; fi
	@git -C "$(OPENNESS_DIR)" -c advice.detachedHead=false checkout -q "$(OPENNESS_REF)"

openness-generate: ## Write the grammar of XML exports (project/zz_openness.go) from the schemas
	@$(OPENNESS_GEN)

openness-check: ## Check the schemas (commit, checksums), the generated grammar, and with xmllint that it says what they say
	@test "$$(git -C "$(OPENNESS_DIR)" rev-parse HEAD)" = "$(OPENNESS_REF)" || { echo "$(OPENNESS_DIR) is not at $(OPENNESS_REF): run make openness-schemas"; exit 1; }
	@test -z "$$(git -C "$(OPENNESS_DIR)" status --porcelain)" || { echo "$(OPENNESS_DIR) has local changes"; exit 1; }
	@$(MAKE) -C "$(OPENNESS_DIR)" check
	@$(OPENNESS_GEN) -check
	@OPENNESS_SCHEMAS="$(abspath $(OPENNESS_API))" go test -count=1 -run '^TestGrammar' ./project

clean: ## Remove generated coverage artifacts
	@rm -f coverage.out coverage.html

# SNAP_INTEROP_REQUIRE_DOCKER=1: without Docker the suite fails instead of
# skipping (TEST-007). It applies to managed servers only; with
# SNAP_INTEROP_MANAGED=0 the suite uses running servers and needs no Docker.
test-interop: ## Run SNAP7 interop suite (Docker; full fixture matrix × native+python)
	@echo "Running interop tests against s7comm-interop servers"
	@SNAP_INTEROP_REQUIRE_DOCKER=1 \
		SNAP_INTEROP_NATIVE_IMAGE="$(SNAP_INTEROP_NATIVE_IMAGE)" \
		SNAP_INTEROP_PYTHON_IMAGE="$(SNAP_INTEROP_PYTHON_IMAGE)" \
		go test -tags=interop -count=1 -race ./interop/...

interop: test-interop ## Alias for test-interop

# S7PLUS_INTEROP_REQUIRE_DOCKER=1: without Docker the suite fails instead of
# skipping (TEST-007). It uses free ports and containers of its own.
plus-interop: ## Run the interop suites of module plus and of its example against s7commplus-python (Docker)
	@cd plus && S7PLUS_INTEROP_REQUIRE_DOCKER=1 go test -tags=$(INTEROP_TAGS) -count=1 -race -v ./interop
	@cd $(PLUS_EXAMPLE) && S7PLUS_INTEROP_REQUIRE_DOCKER=1 go test -tags=$(INTEROP_TAGS) -count=1 -race -v . ./typed

# The two S7comm-plus servers of s7comm-interop. That repository does not publish their
# images, so they are built here, from the release below and only from that commit. To
# take another one is a change to review: the tables in plus/interop/harness say what
# each server does. retry.sh builds again only after an error of a registry or the network.
PLUS_HARNESS_REPO := https://github.com/otfabric/s7comm-interop
PLUS_HARNESS_TAG := v0.12.0
PLUS_HARNESS_COMMIT := 61ca8f3de788eea57b23addc2b90fcbfccd286b0
PLUS_HARNESS_DIR ?= .s7comm-interop
PLUS_HARNESS_JAVA_IMAGE := go-s7comm-plus-harness-java:$(PLUS_HARNESS_TAG)
PLUS_HARNESS_PYTHON_IMAGE := go-s7comm-plus-harness-python:$(PLUS_HARNESS_TAG)

plus-harness-images: ## Fetch s7comm-interop at the pinned release and build its two S7comm-plus servers (Docker)
	@test -d "$(PLUS_HARNESS_DIR)/.git" || git init -q "$(PLUS_HARNESS_DIR)"
	@git -C "$(PLUS_HARNESS_DIR)" fetch -q --depth 1 "$(PLUS_HARNESS_REPO)" "refs/tags/$(PLUS_HARNESS_TAG)"
	@test "$$(git -C "$(PLUS_HARNESS_DIR)" rev-parse 'FETCH_HEAD^{commit}')" = "$(PLUS_HARNESS_COMMIT)" || { echo "$(PLUS_HARNESS_TAG) of s7comm-interop is not $(PLUS_HARNESS_COMMIT)"; exit 1; }
	@git -C "$(PLUS_HARNESS_DIR)" -c advice.detachedHead=false checkout -q "$(PLUS_HARNESS_COMMIT)"
	@test -z "$$(git -C "$(PLUS_HARNESS_DIR)" status --porcelain)" || { echo "$(PLUS_HARNESS_DIR) has local changes"; exit 1; }
	@"$(PLUS_HARNESS_DIR)/scripts/retry.sh" $(MAKE) -C "$(PLUS_HARNESS_DIR)" java plus-python BUILD_PLATFORM="linux/$$(go env GOARCH)" \
		JAVA_IMAGE="$(PLUS_HARNESS_JAVA_IMAGE)" PLUS_PYTHON_IMAGE="$(PLUS_HARNESS_PYTHON_IMAGE)"

plus-harness: plus-harness-images ## Run module plus against the two S7comm-plus servers of s7comm-interop (Docker)
	@cd plus && S7PLUS_INTEROP_REQUIRE_DOCKER=1 S7PLUS_HARNESS_DIR="$(abspath $(PLUS_HARNESS_DIR))" \
		S7PLUS_HARNESS_JAVA_IMAGE="$(PLUS_HARNESS_JAVA_IMAGE)" S7PLUS_HARNESS_PLUS_PYTHON_IMAGE="$(PLUS_HARNESS_PYTHON_IMAGE)" \
		go test -tags=$(INTEROP_TAGS) -count=1 -race -v ./interop/harness
