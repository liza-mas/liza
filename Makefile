.PHONY: build build-nosync ci-prepare ci-test-nosync ci-test-go-nosync ci-test-core-nosync ci-test-ops-nosync ci-test-oracle-nosync ci-test-integration-nosync ci-test-cli-nosync ci-test-compat-core-nosync ci-test-compat-ops-nosync ci-test-compat-oracle-nosync ci-test-compat-cli-nosync ci-test-slow-race-nosync test test-nosync test-par test-units-nosync test-units-race-nosync test-integration-nosync test-fast test-race test-race-nosync test-e2e test-e2e-nosync test-python-nosync clean install lint lint-nosync lint-archguard vet check-testhelpers check-embedded oracle-check oracle-regen rolebudget-check release package build-all tidy run coverage help

# Windows shell selection. This must come before the first $(shell ...) below:
# every $(shell) and recipe runs under whatever SHELL is in effect when make
# reaches it, and from PowerShell or cmd that is cmd.exe — printf, tr, date and
# mkdir -p all fail there, silently producing an empty VERSION and a "The
# system cannot accept the date entered" BUILD_DATE.
#
# When make already found a POSIX sh on PATH (launched from Git Bash, or with
# Git\usr\bin prepended by the caller) $(SHELL) holds that sh's full path and is
# left alone. When it found none, $(SHELL) is the bare default "sh.exe" and we
# point it at Git for Windows' bash.
#
# A bare "bash" resolves by PATH, and C:\Windows\System32\bash.exe — the WSL
# launcher — is on the machine PATH ahead of any user-level Git for Windows
# entry; reordering it needs elevation the managed machines this targets do
# not grant. The runtime resolver probes the standard per-user and machine-wide
# Git for Windows locations before PATH, so make must cover the same locations.
# wildcard needs spaces escaped while probing, but returns the original path;
# keeping each result in its own variable avoids splitting it with firstword.
#
# GNU make (4.4.1 verified) cannot run a SHELL whose path holds a space, escaped
# or quoted: $(shell) falls back to CreateProcess and fails with "pipe: Invalid
# argument". C:\Program Files\Git\bin\bash.exe therefore goes through its 8.3
# short name (C:\PROGRA~1\...). Still in cmd mode at that point, $(shell) runs
# through a batch file, hence the doubled %% in the for-variable.
ifeq ($(OS),Windows_NT)
ifeq ($(SHELL),sh.exe)
empty :=
space := $(empty) $(empty)
escape_spaces = $(subst $(space),\$(space),$(1))
LOCAL_GIT_BASH := $(if $(LOCALAPPDATA),$(wildcard $(call escape_spaces,$(subst \,/,$(LOCALAPPDATA))/Programs/Git/bin/bash.exe)))
# ProgramW6432 comes first: make imports the environment case-insensitively and
# ProgramFiles(x86) clobbers ProgramFiles, which then reads as empty or as the
# x86 directory. ProgramW6432 always names the native Program Files.
PROGRAM_W6432_GIT_BASH := $(if $(ProgramW6432),$(wildcard $(call escape_spaces,$(subst \,/,$(ProgramW6432))/Git/bin/bash.exe)))
PROGRAM_FILES_GIT_BASH := $(if $(ProgramFiles),$(wildcard $(call escape_spaces,$(subst \,/,$(ProgramFiles))/Git/bin/bash.exe)))
PROGRAM_FILES_X86_GIT_BASH := $(if ${ProgramFiles(x86)},$(wildcard $(call escape_spaces,$(subst \,/,${ProgramFiles(x86)})/Git/bin/bash.exe)))
GIT_BASH := $(or $(LOCAL_GIT_BASH),$(PROGRAM_W6432_GIT_BASH),$(PROGRAM_FILES_GIT_BASH),$(PROGRAM_FILES_X86_GIT_BASH))
ifeq ($(GIT_BASH),)
$(error Git for Windows bash.exe not found under %LOCALAPPDATA%\Programs\Git or %ProgramW6432%\Git; install Git for Windows or run make from Git Bash)
endif
ifneq ($(findstring $(space),$(GIT_BASH)),)
GIT_BASH := $(subst \,/,$(shell for %%I in ("$(subst /,\,$(GIT_BASH))") do @echo %%~sI))
endif
ifneq ($(findstring $(space),$(GIT_BASH)),)
$(error Git bash path "$(GIT_BASH)" contains a space and has no 8.3 short name; run make from Git Bash instead)
endif
SHELL := $(GIT_BASH)
.SHELLFLAGS := -c
endif
endif

# Brand variables
BRAND_NAME_LOWER?=liza
BRAND_NAME_UPPER?=$(shell printf '%s' '$(BRAND_NAME_LOWER)' | tr '[:lower:]-' '[:upper:]_')
BRAND_NAME_TITLE?=$(shell printf '%s' '$(BRAND_NAME_LOWER)' | awk -F- 'BEGIN{OFS=" "} {for (i=1;i<=NF;i++) $$i=toupper(substr($$i,1,1)) substr($$i,2); print}')
BRAND_REPO?=liza-mas/liza
BRAND_BINARY_NAME?=$(BRAND_NAME_LOWER)
BRAND_GLOBAL_DIRNAME?=.$(BRAND_NAME_LOWER)
BRAND_PROJECT_DIRNAME?=.$(BRAND_NAME_LOWER)
BRAND_ENV_PREFIX?=$(BRAND_NAME_UPPER)
BRAND_ARCHIVE_PREFIX?=$(BRAND_BINARY_NAME)
BRAND_RELEASE_REPO?=$(BRAND_REPO)
BRAND_RELEASE_BASE_URL?=https://github.com/$(BRAND_RELEASE_REPO)/releases/download
BRAND_CHECKSUM_BASE_URL?=$(BRAND_RELEASE_BASE_URL)

# Binary name
BINARY_NAME?=$(BRAND_BINARY_NAME)

# Windows will not resolve an extensionless file through PATHEXT, so a binary
# built as "liza" installs fine and is then found by nothing: not the shell, not
# exec.LookPath, not `liza toolchain doctor`. The suffix follows the platform the
# binary is built FOR (GOOS, as `go build` sees it), not the host running make:
# a Windows host building for linux must not produce "liza.exe", and a linux
# host building for windows must. A BINARY_NAME that already ends in .exe is
# kept as is. Callers that pin an exact artifact filename pass BINARY_EXT=.
ifeq ($(origin GOOS),undefined)
GOOS := $(shell go env GOOS)
endif
ifeq ($(GOOS),windows)
BINARY_EXT ?= .exe
endif
BINARY_FILE := $(BINARY_NAME)$(if $(filter %.exe,$(BINARY_NAME)),,$(BINARY_EXT))

# Build variables
# Derived from git rather than pinned, because a pinned default goes stale and
# then lies: the binary claimed 0.2.0 long after 0.8.0 shipped. Only an exact,
# clean tag produces the semver value — anything else (commits past the tag, a
# dirty tree, no tags, no git) is the non-semver "dev-<sha>". A prerelease-style
# value like "v0.8.0-3-gabc123" would still be valid semver but would sort
# *below* the v0.8.0 release, so the updater would offer to replace a newer
# dev build with an older one. Non-semver keeps the updater's "valid semver
# current version required" gate closed, so a source build is left alone
# instead of being offered a release to overwrite itself with.
VERSION?=$(shell tag=$$(git describe --tags --exact-match 2>/dev/null); if [ -n "$$tag" ] && [ -z "$$(git status --porcelain 2>/dev/null)" ]; then printf '%s' "$$tag"; else printf 'dev-%s' "$$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"; fi)
GIT_COMMIT?=$(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_DATE?=$(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS=-ldflags "-X 'github.com/liza-mas/liza/internal/embedded.Version=$(VERSION)' \
		-X 'github.com/liza-mas/liza/internal/embedded.GitCommit=$(GIT_COMMIT)' \
		-X 'github.com/liza-mas/liza/internal/embedded.BuildDate=$(BUILD_DATE)' \
		-X 'github.com/liza-mas/liza/internal/brand.NameLower=$(BRAND_NAME_LOWER)' \
		-X 'github.com/liza-mas/liza/internal/brand.NameUpper=$(BRAND_NAME_UPPER)' \
		-X 'github.com/liza-mas/liza/internal/brand.NameTitle=$(BRAND_NAME_TITLE)' \
		-X 'github.com/liza-mas/liza/internal/brand.Repo=$(BRAND_REPO)' \
		-X 'github.com/liza-mas/liza/internal/brand.BinaryName=$(BRAND_BINARY_NAME)' \
		-X 'github.com/liza-mas/liza/internal/brand.GlobalDirName=$(BRAND_GLOBAL_DIRNAME)' \
		-X 'github.com/liza-mas/liza/internal/brand.ProjectDirName=$(BRAND_PROJECT_DIRNAME)' \
		-X 'github.com/liza-mas/liza/internal/brand.EnvPrefix=$(BRAND_ENV_PREFIX)' \
		-X 'github.com/liza-mas/liza/internal/brand.ArchivePrefix=$(BRAND_ARCHIVE_PREFIX)' \
		-X 'github.com/liza-mas/liza/internal/brand.ReleaseRepo=$(BRAND_RELEASE_REPO)' \
		-X 'github.com/liza-mas/liza/internal/brand.ReleaseBaseURL=$(BRAND_RELEASE_BASE_URL)' \
		-X 'github.com/liza-mas/liza/internal/brand.ChecksumBaseURL=$(BRAND_CHECKSUM_BASE_URL)' \
		-X 'main.Version=$(VERSION)' -X 'main.GitCommit=$(GIT_COMMIT)' -X 'main.BuildDate=$(BUILD_DATE)'"

# Sync embedded files from project root
.PHONY: sync-embedded
sync-embedded:
	@echo "Syncing files to internal/embedded/..."
	@go run ./internal/brandrender/cmd/sync-embedded --repo-root .
	@echo "Files synced successfully"

# Oracle packages whose goldens capture embedded assets, prompt templates or CLI help.
ORACLE_ASSET_PKGS := ./internal/oracle/a2/artifact/ ./internal/oracle/a7/install/ \
	./internal/oracle/a7/present/ ./internal/oracle/a8/ ./internal/oracle/sample/

# The a2 and a7 asset oracles are Linux-only (ADR-0219), so elsewhere they
# skip and go test passes without checking them. On macOS the go test step
# therefore re-runs in a golang container of go.mod's version, as the invoking
# user (CI runs unprivileged; root would mask file-mode behaviour), with the
# module and build caches kept in ORACLE_LINUX_CACHE. Only a local docker (a
# unix:// endpoint) is used: a remote context would pull the image and create
# the bind directories on the remote host. Without one, when docker cannot run
# the check (Go's build or module cache not writable in the container, daemon
# or image error, repository not visible: exit 3, 125-127, or killed by a
# signal), and on Windows, where the container
# path is untested, the portable packages run on the host and a warning names
# the Linux goldens that did not run. GOHOSTOS, not GOOS, so an
# exported GOOS=linux cannot select the native branch on macOS.
ORACLE_HOST_GOOS = $(shell go env GOHOSTOS)
ORACLE_LINUX_IMAGE ?= golang:$(shell sed -n 's/^go //p' go.mod)
ORACLE_LINUX_CACHE ?= $(HOME)/.cache/liza-oracle-linux

# $(1): extra environment for go test, such as ORACLE_WRITE=1.
define oracle_go_test
if [ "$(ORACLE_HOST_GOOS)" = linux ]; then \
	env -i HOME="$$HOME" PATH="$$PATH" TMPDIR=/tmp $(1) go test -count=1 $(ORACLE_ASSET_PKGS); \
	exit $$?; \
fi; \
status=; \
if [ "$(ORACLE_HOST_GOOS)" != windows ] && \
	case "$$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null)" in \
		unix://*) docker info >/dev/null 2>&1;; *) false;; esac; then \
	echo "oracle: $(ORACLE_HOST_GOOS) host, running the Linux goldens in $(ORACLE_LINUX_IMAGE)" >&2; \
	if mkdir -p "$(ORACLE_LINUX_CACHE)"; then \
		docker run --rm --user "$$(id -u):$$(id -g)" -v "$(CURDIR):$(CURDIR)" -w "$(CURDIR)" \
			-v "$(ORACLE_LINUX_CACHE):/cache" $(ORACLE_LINUX_IMAGE) \
			sh -c 'test -f go.mod || exit 3; \
				set -- env -i HOME=/cache PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin TMPDIR=/tmp; \
				for d in $$("$$@" go env GOCACHE GOMODCACHE); do mkdir -p "$$d" && test -w "$$d" || exit 3; done; \
				exec "$$@" $(1) go test -count=1 $(ORACLE_ASSET_PKGS)'; \
		status=$$?; \
	else status=3; fi; \
	case $$status in 3|12[5-9]|1[3-9][0-9]|2[0-9][0-9]) \
		echo "WARNING: docker could not run the Linux oracle tests (exit $$status: cache not writable, daemon or image error, repository not visible, or killed)." >&2; \
		status=;; \
	esac; \
fi; \
if [ -z "$$status" ]; then \
	env -i HOME="$$HOME" PATH="$$PATH" TMPDIR=/tmp $(1) go test -count=1 $(ORACLE_ASSET_PKGS); \
	status=$$?; \
	echo "WARNING: Linux-only oracle goldens (a2/artifact, a7/install, a7/present) did NOT run on this $(ORACLE_HOST_GOOS) host." >&2; \
	echo "WARNING: run with a working local docker, or CI's Linux oracle shard will be the first to check them." >&2; \
fi; \
exit $$status
endef

# Check asset-capturing oracle goldens (live mode never writes)
oracle-check: sync-embedded
	@( $(call oracle_go_test) ) || \
		{ echo "Stale oracle goldens: run 'make oracle-regen', review the golden diff, stage it." >&2; exit 1; }

# Regenerate asset-capturing oracle goldens for review
oracle-regen: sync-embedded
	@$(call oracle_go_test,ORACLE_WRITE=1)
	@git diff --stat -- internal/oracle

# Check the per-role context budget against its committed baseline
rolebudget-check: sync-embedded
	@env -i HOME="$$HOME" PATH="$$PATH" TMPDIR=/tmp go test -count=1 -run '^(TestRoleBudget|TestRoleTemplatesDeclareRequiredReads)$$' ./internal/prompts ./internal/prompts/rolebudget/ || \
		{ echo "Role budget check failed: review the diagnostics and update only the affected baseline rows for approved changes." >&2; exit 1; }

# Build the binaries
build: sync-embedded
	@$(MAKE) build-nosync

build-nosync:
	@echo "Building $(BINARY_NAME) (version=$(VERSION), commit=$(GIT_COMMIT), date=$(BUILD_DATE))"
	@go build $(LDFLAGS) -o $(BINARY_FILE) ./cmd/liza

# Run tests
# IMPORTANT: Always use `make test`, not bare `go test ./...`.
# The sync-embedded step copies contracts/ and skills/ into internal/embedded/ for go:embed.
# claude-settings.json and hooks/ are mastered directly in internal/embedded/.
ci-prepare: sync-embedded check-testhelpers

ci-test-nosync: ci-test-go-nosync test-python-nosync

ci-test-go-nosync:
	@$(MAKE) -j2 test-units-race-nosync ci-test-slow-race-nosync

# Linux CI uses separate runners for core, ops, oracle, integration, and CLI
# tests; internal/ops and cmd/liza each fill too much of a 30-minute job to share one.
# ci-core.yml further splits internal/ops into test-name ranges planned by
# scripts/ci/testshard; ci-test-ops-nosync runs all of them in one process.
# The combined targets above retain two local lanes, including all oracle tests.
# Integration runs once with the e2e tag, which adds the sprint tests.
CI_UNIT_PACKAGES = $$(go list ./... | grep -v -e '/internal/integration$$' -e '/cmd/liza$$')
CI_CORE_PACKAGES = $$(go list ./... | grep -Ev '/internal/integration$$|/cmd/liza$$|/internal/ops$$|/internal/oracle(/|$$)')
# go test starts packages in command-line order. a9 is the longest oracle
# package but mostly waits; in its natural place near the end of the list it
# started only once the others freed a slot, so it goes first.
CI_ORACLE_PACKAGES = ./internal/oracle/a9/ $$(go list ./internal/oracle/... | grep -v '/internal/oracle/a9$$')

ci-test-core-nosync:
	go test -race -timeout 30m -p 2 $(CI_CORE_PACKAGES)

ci-test-ops-nosync:
	go test -race -timeout 30m ./internal/ops/

ci-test-oracle-nosync:
	go test -race -timeout 30m -p 2 $(CI_ORACLE_PACKAGES)

ci-test-integration-nosync: test-integration-nosync

ci-test-cli-nosync:
	go test -race -timeout 30m ./cmd/liza/

ci-test-slow-race-nosync: test-integration-nosync
	go test -race -timeout 30m ./cmd/liza/

# macOS CI runs the same five suites on separate runners, without race
# instrumentation; its integration runner reuses ci-test-integration-nosync.
ci-test-compat-core-nosync:
	go test -timeout 30m $(CI_CORE_PACKAGES)

ci-test-compat-ops-nosync:
	go test -timeout 30m ./internal/ops/

ci-test-compat-oracle-nosync:
	go test -timeout 30m $(CI_ORACLE_PACKAGES)

ci-test-compat-cli-nosync:
	go test -timeout 30m ./cmd/liza/

test-units-nosync:
	go test -timeout 30m $(CI_UNIT_PACKAGES)

test-units-race-nosync:
	go test -race -timeout 30m -p 2 $(CI_UNIT_PACKAGES)

test-integration-nosync:
	go test -race -tags e2e -timeout 30m -count=1 ./internal/integration/

test: ci-prepare
	@$(MAKE) test-nosync

test-nosync:
	go test -timeout 30m ./...

# Run the full suite with the slowest packages split across processes
test-par: ci-prepare
	@scripts/test-par.sh

# Run the short test subset for fast local feedback
test-fast: sync-embedded check-testhelpers
	go test -short ./...

# Run the full suite with race instrumentation
#
# The timeout is raised from the 10m default because internal/commands and
# internal/ops each exceed it under -race on a slower filesystem — measured at
# 10m12s and 17m55s on Windows. Go kills the whole package when that fires, so
# the tests after the one running at the time are silently never reported.
#
# -p 2 caps how many test binaries run at once; the default is GOMAXPROCS, so
# on an 8-core host up to 8 race-instrumented packages compete. Tests with
# wall-clock tolerances then fail on load rather than on logic — measured 818ms
# against an 800ms budget, and 2s/10s readiness waits timing out in
# await_resubmission_test.go while the same tests pass in isolation. Those
# tolerances are the real fragility (TECH_DEBT.md); this gate has to be
# trustworthy before the work that depends on it can fix them. Raise this only
# with evidence that the tolerances survive the contention.
test-race: ci-prepare
	@$(MAKE) test-race-nosync

test-race-nosync:
	go test -race -timeout 30m -p 2 ./...

# Run e2e tests (full sprint sequence with mock CLI — ~40s)
test-e2e: ci-prepare
	@$(MAKE) test-e2e-nosync

test-e2e-nosync:
	go test -race -tags e2e -run '^(TestFullSprintSequence|TestTerminalDependencyRecovery)$$' ./internal/integration/ -count=1

# Run the log analyzer tests in the uv-locked environment
test-python-nosync:
	uv run --frozen python3 -m pytest skills/liza-logs/scripts evals/requirement-authority

# Run tests with a per-invocation, self-cleaning coverage profile
coverage: sync-embedded check-testhelpers
	@set -eu; \
		coverage_file="$$(mktemp "$${TMPDIR:-/tmp}/$(BINARY_NAME)-coverage.XXXXXX")"; \
		trap 'rm -f "$$coverage_file"' EXIT HUP INT TERM; \
		go test -coverpkg=./... -coverprofile="$$coverage_file" ./...; \
		go tool cover -html="$$coverage_file"

# Clean build artifacts
clean:
	rm -f $(BINARY_FILE)
	rm -f $(BINARY_NAME)-*
	rm -f coverage.out
	rm -rf dist
	rm -rf internal/embedded/contracts internal/embedded/skills internal/embedded/support-docs internal/embedded/docs internal/embedded/specs
	go clean

# Install the binaries
# Prefer INSTALL_DIR env var, then ~/.local/bin (same as install.sh)
# $(HOME) is a native path on Windows, and the recipes below run under Git
# Bash, which reads its backslashes as escapes: C:\Users\me reaches test(1)
# as C:Usersme. Give the shell a path it can actually resolve.
#
# HOME is not a Windows variable: it exists only when the caller is a POSIX-ish
# shell such as Git Bash. From PowerShell or cmd it is empty, and the install
# directory silently becomes /.local/bin — mkdir then fails at the filesystem
# root. USERPROFILE is what Windows itself sets, so fall back to it.
ifeq ($(OS),Windows_NT)
WINDOWS_HOME := $(if $(HOME),$(HOME),$(USERPROFILE))
INSTALL_DIR ?= $(subst \,/,$(WINDOWS_HOME))/.local/bin
# The install directory belongs to the user, and Windows sudo is absent or
# disabled on managed machines; escalating here only turns a working install
# into an error.
SUDO :=
else
INSTALL_DIR ?= $(HOME)/.local/bin
SUDO := $(shell test -w $(INSTALL_DIR) && echo "" || echo "sudo")
endif
install: build
	@mkdir -p "$(INSTALL_DIR)"
	$(SUDO) install -m 755 "$(BINARY_FILE)" "$(INSTALL_DIR)/$(BINARY_FILE)"
	@if [ "$(INSTALL_DIR)" != "/usr/local/bin" ] && [ -f /usr/local/bin/$(BINARY_FILE) ]; then \
		echo "Warning: old $(BINARY_NAME) binary found in /usr/local/bin — run 'sudo rm /usr/local/bin/$(BINARY_FILE)' to avoid shadowing"; \
	fi

# Check that testhelpers package is not imported in production code
# This prevents test utilities from leaking into production binaries and
# ensures clear separation between test and production code. Test helpers
# should only be used in *_test.go files.
# The check matches text rather than imports, so the package's own directory is
# excluded: a helper naming its own sub-package is not a leak into production.
check-testhelpers:
	@echo "Checking for testhelpers in production code..."
	@matches="$$(grep -rl --include='*.go' --exclude='*_test.go' --exclude-dir=testhelpers 'internal/testhelpers' cmd internal plugin || true)"; \
	if [ -n "$$matches" ]; then \
		echo "ERROR: testhelpers package imported in production code:"; \
		printf '%s\n' "$$matches"; \
		echo ""; \
		echo "The testhelpers package should only be imported in test files (*_test.go)."; \
		echo "This ensures test utilities don't leak into production binaries."; \
		exit 1; \
	fi
	@echo "✓ No testhelpers in production code"

# Check that embedded copies match repo master files
check-embedded:
	@echo "Checking embedded artifact consistency..."
	@go test ./internal/embedded/ -run TestArtifactConsistency -count=1
	@echo "✓ Embedded artifacts are consistent with masters"

# Run linters
lint: ci-prepare check-embedded
	@$(MAKE) lint-nosync

lint-nosync:
	@unformatted="$$(gofmt -l $$(find . -name '*.go' -type f -not -path './vendor/*'))"; \
	if [ -n "$$unformatted" ]; then \
		echo "Go files need formatting:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	@$(MAKE) vet
	@$(MAKE) lint-archguard

# Architecture guards (size, import direction): one test-only package, so a
# new guard file needs no Makefile edit. Also run by "make test" via ./...
lint-archguard:
	@go test -count=1 ./internal/testguard/archguard/

# Vet every supported OS from any host, so build-tag splits (!windows,
# unix, linux) break here rather than on that OS's CI runner. Cross-compiled
# vets run with cgo off, as the Windows CI job does.
vet:
	GOOS=linux go vet ./...
	GOOS=windows go vet ./...
	GOOS=darwin go vet ./...

# Tidy dependencies
tidy:
	go mod tidy

# Run the binary
run: build
	./$(BINARY_NAME)

# Build for multiple platforms
build-all: sync-embedded
	GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o $(BINARY_NAME)-linux-amd64 ./cmd/liza
	GOOS=darwin GOARCH=amd64 go build $(LDFLAGS) -o $(BINARY_NAME)-darwin-amd64 ./cmd/liza
	GOOS=darwin GOARCH=arm64 go build $(LDFLAGS) -o $(BINARY_NAME)-darwin-arm64 ./cmd/liza
	GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o $(BINARY_NAME)-windows-amd64.exe ./cmd/liza
	GOOS=windows GOARCH=arm64 go build $(LDFLAGS) -o $(BINARY_NAME)-windows-arm64.exe ./cmd/liza

# Create release artifacts
release: clean lint test-race
	@echo "Building release artifacts..."
	@mkdir -p dist
	@# Build $(BINARY_NAME) for all platforms
	GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY_NAME)-linux-amd64 ./cmd/liza
	GOOS=linux GOARCH=arm64 go build $(LDFLAGS) -o dist/$(BINARY_NAME)-linux-arm64 ./cmd/liza
	GOOS=darwin GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY_NAME)-darwin-amd64 ./cmd/liza
	GOOS=darwin GOARCH=arm64 go build $(LDFLAGS) -o dist/$(BINARY_NAME)-darwin-arm64 ./cmd/liza
	GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY_NAME)-windows-amd64.exe ./cmd/liza
	GOOS=windows GOARCH=arm64 go build $(LDFLAGS) -o dist/$(BINARY_NAME)-windows-arm64.exe ./cmd/liza
	@# Create checksums
	@cd dist && sha256sum * > checksums.txt
	@echo "✓ Release artifacts created in dist/"
	@echo ""
	@echo "Artifacts:"
	@ls -lh dist/
	@echo ""
	@echo "Checksums:"
	@cat dist/checksums.txt

# Create distribution packages (tarballs)
package: release
	@echo "Creating distribution packages..."
	@cd dist && \
		tar -czf $(BINARY_NAME)-$(VERSION)-linux-amd64.tar.gz $(BINARY_NAME)-linux-amd64 && \
		tar -czf $(BINARY_NAME)-$(VERSION)-linux-arm64.tar.gz $(BINARY_NAME)-linux-arm64 && \
		tar -czf $(BINARY_NAME)-$(VERSION)-darwin-amd64.tar.gz $(BINARY_NAME)-darwin-amd64 && \
		tar -czf $(BINARY_NAME)-$(VERSION)-darwin-arm64.tar.gz $(BINARY_NAME)-darwin-arm64
	@echo "✓ Distribution packages created"
	@ls -lh dist/*.tar.gz

# Help target
help:
	@echo "Available targets:"
	@echo "  build              - Build $(BINARY_NAME) binary"
	@echo "  build-nosync       - Build against an already-synced checkout"
	@echo "  ci-prepare         - Sync generated files and run shared CI checks"
	@echo "  ci-test-nosync     - Run race, integration, and Python tests without syncing"
	@echo "  ci-test-go-nosync  - Run race units and integration tests concurrently without syncing"
	@echo "  ci-test-core-nosync - Run units except ops and oracle with race (Linux CI shard)"
	@echo "  ci-test-ops-nosync - Run internal/ops tests with race (all Linux CI ops shards)"
	@echo "  ci-test-oracle-nosync - Run oracle tests with race, a9 first (Linux CI shard)"
	@echo "  ci-test-integration-nosync - Run integration tests with race and e2e (Linux CI shard)"
	@echo "  ci-test-cli-nosync - Run cmd/liza tests with race (Linux CI shard)"
	@echo "  ci-test-compat-core-nosync - Run units except ops and oracle (macOS CI shard)"
	@echo "  ci-test-compat-ops-nosync - Run internal/ops tests (macOS CI shard)"
	@echo "  ci-test-compat-oracle-nosync - Run oracle tests, a9 first (macOS CI shard)"
	@echo "  ci-test-compat-cli-nosync - Run cmd/liza tests (macOS CI shard)"
	@echo "  ci-test-slow-race-nosync - Run integration then cmd/liza race tests (CI lane)"
	@echo "  test-units-nosync  - Run all packages except internal/integration"
	@echo "  test-units-race-nosync - Run all packages except internal/integration with race"
	@echo "  test-integration-nosync - Run internal/integration once, including e2e tests"
	@echo "  test               - Run the full suite without race or coverage instrumentation"
	@echo "  test-nosync        - Run the full suite against an already-synced checkout"
	@echo "  test-par           - Run the full suite with slow packages sharded across processes"
	@echo "  test-fast          - Run the short test subset"
	@echo "  test-race          - Run the full suite with race instrumentation"
	@echo "  test-race-nosync   - Run the race suite against an already-synced checkout"
	@echo "  test-e2e           - Run e2e full sprint test (~40s, requires -tags e2e)"
	@echo "  test-e2e-nosync    - Run e2e tests against an already-synced checkout"
	@echo "  test-python-nosync - Run the log analyzer and evaluation scoring Python tests with uv"
	@echo "  coverage           - Run tests with coverage report"
	@echo "  clean              - Clean build artifacts"
	@echo "  install            - Install $(BINARY_NAME) binary"
	@echo "  lint               - Run linters (includes testhelpers check)"
	@echo "  lint-nosync        - Run nonmutating format and vet checks without syncing"
	@echo "  vet                - Run go vet for linux, windows and darwin"
	@echo "  check-testhelpers  - Verify testhelpers not in production code"
	@echo "  check-embedded     - Verify embedded copies match repo masters"
	@echo "  oracle-check       - Check oracle goldens for embedded assets, prompts and CLI help (Linux-only ones via docker off Linux)"
	@echo "  oracle-regen       - Regenerate those goldens for review (ORACLE_WRITE=1)"
	@echo "  rolebudget-check   - Check per-role context budget against its baseline"
	@echo "  tidy               - Tidy dependencies"
	@echo "  run                - Build and run the $(BINARY_NAME) binary"
	@echo "  build-all          - Build $(BINARY_NAME) for multiple platforms"
	@echo "  release            - Create release artifacts (run tests, build all platforms, create checksums)"
	@echo "  package            - Create distribution packages (tarballs)"
