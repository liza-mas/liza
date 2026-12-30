# Testing Guide

Running tests, coverage targets, and test utilities for the Liza Go codebase.

## Running Tests

### Quick Reference

| Command | What |
|---------|------|
| `make test-fast` | Short-mode iteration; skips integration tests and tests that take 5s or more |
| `make test` | Required routine full-suite check, without race or coverage instrumentation |
| `make test-par` | Same tests as `make test`, with the slowest packages split across `go test -run` processes (`scripts/test-par.sh`) |
| `make test-race` | Full suite with the race detector; required once during final pre-commit/merge validation |
| `make coverage` | Full suite with whole-module coverage (`-coverpkg=./...`), then an HTML report |
| `go test -run TestFoo ./internal/db/` | Specific test |
| `go test -run "TestBlackboard.*" ./internal/db/` | Pattern match |
| `go test -tags e2e ./internal/integration/` | Run e2e full sprint test (gated by `//go:build e2e`, ~40s) |
| `make test-e2e` | Same as above via Makefile target |

### Linux CI

Linux tests run on seven independent runners:

| Shard | Makefile target | Coverage |
|-------|-----------------|----------|
| Core | `ci-test-core-nosync` | All Go packages except ops, oracle, integration, and CLI |
| Ops (3 runners) | `scripts/ci/testshard` plan, then `go test -race -run <range>` | `internal/ops`, as weighted contiguous ranges of its top-level test names |
| Oracle | `ci-test-oracle-nosync` | All packages under `internal/oracle/`, `a9` first |
| Integration | `ci-test-integration-nosync` | `internal/integration` with the `e2e` tag |
| CLI | `ci-test-cli-nosync` | `cmd/liza` |

Each runner executes `make ci-prepare` first. All Go tests retain race
instrumentation; core and oracle limit package concurrency to two. CI sets
`GOFLAGS=-count=1` so restored build caches cannot replay test results. Python
tests run after integration when enabled. The `Linux tests` aggregate check
fails unless all seven shards succeed. Each ops runner plans from
`scripts/ci/testshard/windows-weights.json`, and its plan fails unless every
listed test falls in exactly one range; the first and last ranges are open, so
a test added after the weights still runs. `make ci-test-ops-nosync` runs the
whole package locally.

Keep an expensive test's independent table rows visible to this planner.
The mixed-route inheritance refusal matrix has eight top-level tests, one
for each route pair and inheritance mode. A shared helper keeps each pair's
four generation/recovery and Proceed/report cases together with their
original assertions. The Windows weights divide the former 31.72-second
estimate equally across these groups until fresh artifacts replace it.
When splitting another matrix, compare the complete leaf test names and
outcomes with an explicit old-to-new parent mapping, and check that each
case's setup, assertions and cleanup remain equivalent.

For a combined local run, use `make ci-prepare` followed by
`GOFLAGS=-count=1 make ci-test-nosync` (or `ci-test-go-nosync` without Python).

### macOS CI

macOS runs on `main` pushes, version tags and manual runs, as five runners
covering the same packages as the Linux shards. Only integration keeps race
instrumentation (`ci-test-integration-nosync`); core, ops, oracle and CLI use
`ci-test-compat-core-nosync`, `ci-test-compat-ops-nosync`,
`ci-test-compat-oracle-nosync` and `ci-test-compat-cli-nosync`. Both oracle
targets list `internal/oracle/a9` first: `go test` starts packages in
command-line order, and a9, the longest and mostly waiting, would otherwise
start only when another package freed a slot. The CLI runner also builds
the binary. The `macOS compatibility` aggregate check fails unless all five
shards succeed.

### Windows compatibility

The Windows CI job runs the Go suite natively with Git for Windows on `PATH`.
Local cross-compilation checks platform-specific code but does not replace that
runtime check. Fixtures must use native executable names, portable shell stubs,
and the same home-directory resolver as production. POSIX permission bits are
not Windows ACLs; tests requiring privacy must check access control rather than
equating a writable attribute with a private file.

A path put into a shell command needs `filepath.ToSlash`: Git Bash reads a
backslash as an escape. Compare paths as text only after the same conversion. To
check a Windows fix before it reaches `main`, push a branch and run
`gh workflow run CI --ref <branch>`: pull requests skip the Windows job.

The CI job shards the suite into a `test-windows-shard` matrix planned by
`scripts/ci/testshard`, and the aggregate job's `reconcile` step proves every
test ran exactly once in its assigned shard. The `ops` group shards the
top-level tests of `internal/ops` by name range and `rest` runs every other
package whole; a weights file may name further groups under `split`, each
sharding one more package's tests by name range, which `rest` then leaves out.
Refresh
`scripts/ci/testshard/windows-weights.json` from downloaded shard artifacts
with `go run ./scripts/ci/testshard weights -base <file> <artifact-dirs>`.

### Coverage

```bash
make coverage
```

The target creates a unique profile under `${TMPDIR:-/tmp}`, keeps it through
`go tool cover -html`, and removes it on success, failure, or interruption.
Coverage is measured on the whole-module basis (`-coverpkg=./...`): every test
binary instruments every package of the module, so a package exercised only
through its callers is credited. `go test` writes one profile and `go tool cover`
merges duplicate blocks. This is the basis of the architecture review's figures.
The measurement is local and gates nothing.

### Race Detection

`make test` intentionally omits `-race` so routine iteration stays responsive.
Run the race target once for every final change set, not only changes that
obviously use goroutines or locks:

```bash
make test-race
```

This is enforced by the project-local worktree validation instructions. Linux
CI also runs every Go test shard with race instrumentation, including the E2E
integration suite.

### Faster temporary storage

State-heavy tests fsync many temporary files. On Linux, a tmpfs can reduce that
filesystem latency when it has enough free space:

```bash
mkdir -p /dev/shm/liza-tests
TMPDIR=/dev/shm/liza-tests make test
```

Use a private writable directory and monitor its capacity. Keep the default
`/tmp` on hosts without tmpfs or when the suite could exceed available memory.

### Benchmarks

```bash
go test -bench=. ./internal/db/                          # Run all
go test -bench=BenchmarkRead ./internal/db/               # Specific
go test -bench=. -benchmem ./internal/db/                 # Memory stats
go test -bench=. -benchtime=10s -count=5 ./internal/db/   # Stability
```

See [PERFORMANCE.md](PERFORMANCE.md) for benchmark targets and regression detection.

### Oracle goldens

Goldens that capture embedded assets, prompts and CLI help are checked at commit
by the `oracle-goldens` pre-commit hook (`make oracle-check`). Pairing init installs
the `pre-commit` hook type in a repo that has a `.pre-commit-config.yaml`, so the
hook runs in Pairing clones too. When it fails, run
`make oracle-regen`, read the golden diff (every line must trace to your change),
and stage it. Nothing regenerates goldens automatically; see
[ADR-0219](../specs/architecture/ADR/0219-oracle-harness-and-chained-provenance.md).

The `a2/artifact`, `a7/install` and `a7/present` goldens are Linux-only. On
macOS both targets run them in a `golang:<go.mod version>` container when a
local docker is running; the first run pulls the image and downloads modules, so
run `make oracle-check` once before relying on the hook. Without a usable docker
they are skipped with a warning (the hook is verbose so the warning shows), and
CI's Linux oracle shard is the first to check them.

### Home directory in tests

Production code resolves the home with `paths.UserHomeDir`, which reads `HOME`
first on every OS, so a test isolates the home with `t.Setenv("HOME", dir)`.
`os.UserHomeDir` reads `USERPROFILE` on Windows and ignores `HOME`: code that
calls it passes such a test on Linux and macOS and reads the runner's real
profile on Windows. The archguard home-dir guard (`make lint-archguard`, also the
`archguard` pre-commit hook) refuses a new production call to `os.UserHomeDir`
outside `internal/paths`; the files that already made one are listed in
`osHomeBaseline` and may only leave it.

## Test Organization

```
internal/
├── db/
│   ├── blackboard.go           # Production code
│   ├── blackboard_test.go      # Unit tests
│   ├── metrics.go / metrics_test.go
│   ├── watcher.go / watcher_test.go
│   └── errors.go / errors_test.go
├── commands/
│   ├── add_task.go / add_task_test.go
│   ├── validate.go / validate_test.go
│   └── ... (each command has its test)
├── models/
│   └── state.go / state_test.go
├── git/
│   └── worktree.go / worktree_test.go
├── testhelpers/               # Shared test utilities
│   ├── fixtures.go            # State/task factory functions
│   ├── setup.go               # Git repo, .liza dir, worktree setup
│   ├── assertions.go          # Test assertion helpers
│   ├── git.go                 # Git operation helpers
│   └── utils.go               # Misc utilities
└── integration/               # End-to-end tests
    ├── e2e_workflow_test.go
    ├── concurrent_operations_test.go
    ├── full_sprint_test.go        # //go:build e2e — full pipeline test
    ├── lease_expiry_test.go
    └── sprint_and_merge_test.go
```

## Coverage Targets

**Project standards**: 80% minimum for core packages, 80% overall target.

| Package | Coverage | Status |
|---------|----------|--------|
| internal/prompts | 100% | Excellent |
| internal/analysis | ~96% | Excellent |
| internal/models | ~93% | Excellent |
| internal/git | ~88% | Very Good |
| internal/commands | ~84% | Very Good |
| internal/db | ~83% | Very Good |
| internal/agent | ~62% | Adequate |

**Note**: High coverage != good tests. Tests must validate requirements, not just exercise code. Focus on critical paths (state machine, locking, validation), error handling, edge cases (empty lists, nil values, concurrent access), and integration points.

## Test Utilities

The `internal/testhelpers` package provides utilities for writing tests.

### Test State Fixtures

```go
import "github.com/liza-mas/liza/internal/testhelpers"

// Complete valid state with sensible defaults
state := testhelpers.CreateValidState()

// Customize as needed
state.Goal.Description = "Custom goal"
state.Tasks = []models.Task{
    testhelpers.BuildTaskByStatus("task-1", models.TaskStatusReady, time.Now().UTC()),
}

// Write state to blackboard
tmpDir := t.TempDir()
statePath, _ := testhelpers.SetupLizaDir(t, tmpDir)
bb := testhelpers.WriteInitialState(t, statePath, state)
```

### Task Fixtures by Status

```go
now := time.Now().UTC()

// BuildTaskByStatus sets all required fields for the given status
task := testhelpers.BuildTaskByStatus("task-1", models.TaskStatusImplementing, now)
// IMPLEMENTING task has AssignedTo, LeaseExpires, BaseCommit, Worktree set

task := testhelpers.BuildTaskByStatus("task-2", models.TaskStatusBlocked, now)
// BLOCKED task has BlockedReason, BlockedQuestions set

// Pointer helpers for optional fields
task.AssignedTo = testhelpers.StringPtr("coder-1")
task.LeaseExpires = testhelpers.TimePtr(now.Add(30 * time.Minute))
```

### Setup Helpers

```go
dir := t.TempDir()  // Automatic cleanup, parallel-safe

// Git repo with initial commit + integration branch
testhelpers.SetupTestGitRepo(t, dir)

// .liza directory with state.yaml and lock file
statePath, lockPath := testhelpers.SetupLizaDir(t, dir)

// Worktree directory (filesystem only, not git worktree)
testhelpers.CreateTestWorktree(t, dir, "task-1")

// Spec file
testhelpers.CreateSpecFile(t, dir, "vision.md", "# Vision\nTest spec")

// Register agent in blackboard
testhelpers.RegisterTestAgent(t, bb, "coder-1", "coder")
```

### Time Helpers

```go
// Fixed time for reproducible tests
now := time.Date(2024, 1, 15, 12, 0, 0, 0, time.UTC)

// For time-based tests, truncate to avoid flakiness
now := time.Now().UTC().Truncate(time.Second)
```

## Writing Tests

### Table-Driven Tests (Preferred Pattern)

```go
func TestAddTaskCommand(t *testing.T) {
    tests := []struct {
        name        string
        taskID      string
        wantErr     bool
        errContains string
    }{
        {name: "add basic task", taskID: "task-1", wantErr: false},
        {name: "duplicate ID", taskID: "task-1", wantErr: true, errContains: "already exists"},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            dir := t.TempDir()
            bb := setupTestBlackboard(t, dir)

            err := AddTaskCommand(/* ... */)

            if tt.wantErr {
                if err == nil {
                    t.Errorf("Expected error containing %q, got nil", tt.errContains)
                }
            } else if err != nil {
                t.Errorf("Unexpected error: %v", err)
            }
        })
    }
}
```

### Assertion Guidelines

```go
// Use Fatal for setup failures (stops test immediately)
state, err := bb.Read()
if err != nil {
    t.Fatalf("Failed to read state: %v", err)
}

// Use Error for assertions (continues to report all failures)
if state.Config.Mode != models.SystemModeRunning {
    t.Errorf("Expected RUNNING mode, got %s", state.Config.Mode)
}
```

### Integration Tests

Located in `internal/integration/`. These tests are long-running end-to-end checks and skip automatically when `go test -short` is used.

```go
func TestFullWorkflow(t *testing.T) {
    dir := t.TempDir()
    // Set up real git repo, init liza, add tasks, claim, submit, review, merge
}
```

Integration tests cover: init -> add-task -> claim -> submit -> review -> merge, multiple agent interaction, concurrent operations, lease expiry, and sprint lifecycle.

### E2E Tests (build tag: `e2e`)

The full sprint sequence test (`full_sprint_test.go`) exercises the complete supervisor pipeline — epic-planning, US-writing, code-planning, and coding — using a mock CLI executor. It's gated by the `e2e` build tag so it doesn't run in the default test suite (~40s).

```bash
go test -tags e2e -v ./internal/integration/   # or: make test-e2e
```
