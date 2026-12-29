package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

// checkoutFixture is a project with a coding task under way, its reviewer, and a
// second task's worktree. Only directories matter to where a check runs.
type checkoutFixture struct {
	t                    *testing.T
	root, wt, other, tmp string
	statePath            string
}

const (
	checkedTask = "task-1"
	otherTask   = "task-2"
)

func newCheckoutFixture(t *testing.T) *checkoutFixture {
	t.Helper()
	root := resolvedPath(t.TempDir())
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	now := time.Now().UTC()
	task := testhelpers.BuildTaskByStatus(checkedTask, models.TaskStatusImplementing, now)
	reviewed := testhelpers.BuildTaskByStatus(otherTask, models.TaskStatusReviewing, now)
	// Commands of another task count too: a reviewer's task may declare none.
	reviewed.Validation = []string{
		"go -C apps/cli test ./...", "env CI=1 bun run --cwd apps/app test unit", "make -C apps verify", "npm --prefix apps/app test",
		".venv/bin/python -m pytest tests/api -q", "python tools/links.py HEAD", "pre-commit run --files a.md", "sh -c 'cd apps && scripts/smoke.sh fast'",
	}
	state.Tasks = []models.Task{task, reviewed}
	for agent, held := range map[string]struct{ role, task string }{*task.AssignedTo: {models.RoleCoder, checkedTask}, *reviewed.ReviewingBy: {models.RoleCodeReviewer, otherTask}} {
		registration := testhelpers.RegisteredTestAgent(held.role)
		registration.CurrentTask = &held.task
		state.Agents[agent] = registration
	}
	state.Agents["coder-7"] = testhelpers.RegisteredTestAgent(models.RoleCoder)
	state.Agents["orchestrator-1"] = testhelpers.RegisteredTestAgent(models.RoleOrchestrator)
	testhelpers.WriteInitialState(t, statePath, state)
	f := &checkoutFixture{t: t, root: root, statePath: statePath, tmp: resolvedPath(t.TempDir())}
	f.wt, f.other = git.New(root).GetWorktreePath(checkedTask), git.New(root).GetWorktreePath(otherTask)
	for _, checkout := range []string{root, f.wt, f.other, f.tmp} {
		for _, dir := range []string{"apps/cli", "apps/app", "tools", "scripts", "tests/api", "deploy"} {
			if err := os.MkdirAll(filepath.Join(checkout, dir), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

// expand fills in the fixture's directories, as a shell command can hold them.
func (f *checkoutFixture) expand(text string) string {
	return strings.NewReplacer("ROOT", filepath.ToSlash(f.root), "WT", filepath.ToSlash(f.wt), "OTHER", filepath.ToSlash(f.other), "TMP", filepath.ToSlash(f.tmp), "ENGINE", brand.RuntimeValues().BinaryName).Replace(text)
}

func (f *checkoutFixture) attempt(agent, dir, command string) DirectCheckAttempt {
	return DirectCheckAttempt{Authority: registered(agent), Command: f.expand(command), Dir: f.expand(dir), Getenv: func(string) string { return "" }}
}

func (f *checkoutFixture) gate(attempt DirectCheckAttempt) string {
	return GateDirectChecks(attempt, func(dir string) (string, error) {
		if rel, err := filepath.Rel(f.root, dir); err != nil || !filepath.IsLocal(rel) {
			return "", os.ErrNotExist
		}
		return f.root, nil
	})
}

// where names the checkout each check of a command works in.
func (f *checkoutFixture) where(attempt DirectCheckAttempt) string {
	f.t.Helper()
	state, err := db.For(f.statePath).Read()
	if err != nil {
		f.t.Fatal(err)
	}
	var places []string
	for _, check := range declaredChecks(f.root, checkedTask, state, candidateChecks(attempt)) {
		place := "uncertain"
		switch {
		case !check.dirKnown:
		case !check.place.inside:
			place = "outside"
		case check.place.taskID == checkedTask:
			place = "assigned:" + check.place.rel
		case check.place.taskID == otherTask:
			place = "other:" + check.place.rel
		default:
			place = "main:" + check.place.rel
		}
		places = append(places, place)
	}
	return strings.Join(places, " ")
}

func TestDirectCheckWorksWhereItsCommandPutsIt(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	for _, tc := range []struct{ dir, command, want string }{
		// The shell's directory, as a relative command or a workdir gives it.
		{"ROOT", "go test ./...", "main:."},
		{"WT", "go test ./...", "assigned:."},
		{"WT/apps/cli", "go test ./...", "assigned:apps/cli"},
		{"OTHER", "go test ./...", "other:."},
		{"TMP", "go test ./...", "outside"},
		{"ROOT", "cd WT && go test ./...", "assigned:."},
		{"WT", "cd ROOT/apps/cli && go test ./...", "main:apps/cli"},
		{"WT", "cd ../.. && go test ./...", "main:."},
		{"ROOT", "cd WT; cd apps/cli; go test ./...", "assigned:apps/cli"},
		{"ROOT", "W=WT; cd $W && go test ./...", "assigned:."},
		{"ROOT", "env -C WT go test ./...", "assigned:."},
		{"WT", "cd \"$SOMEWHERE\" && go test ./...", "uncertain"},
		{"ROOT", "cd WT/missing; go test ./...", "uncertain"},
		{"ROOT", "test -d x && cd WT; go test ./...", "uncertain"},
		// The options known to move their program, both ways.
		{"ROOT", "go -C WT test ./...", "assigned:."},
		{"ROOT", "go -C=WT/apps/cli test ./...", "assigned:apps/cli"},
		{"WT", "go -C apps/cli test ./...", "assigned:apps/cli"},
		{"WT", "go -C ../.. test ./...", "main:."},
		{"ROOT", "make -C WT verify", "assigned:."},
		{"ROOT", "make -CWT verify", "assigned:."},
		{"ROOT", "make --directory=WT verify", "assigned:."},
		{"WT", "make -s --directory ROOT verify", "main:."},
		{"WT", "make -C ../.. verify", "main:."},
		{"ROOT", "npm --prefix WT/apps/app test", "assigned:apps/app"},
		{"WT", "npm --prefix=ROOT/apps/app test", "main:apps/app"},
		{"ROOT", "bun --cwd WT/apps/app run test", "assigned:apps/app"},
		{"ROOT", "bun run --cwd WT/apps/app test unit", "assigned:apps/app"},
		{"WT", "bun run --cwd=../../apps/app test unit", "main:apps/app"},
		{"WT", "bun run --cwd apps/app test unit", "assigned:apps/app"},
		{"ROOT", "cd \"$SOMEWHERE\"; go -C WT test ./...", "assigned:."},
		{"TMP", "go -C ROOT test ./...", "main:."},
		{"WT", "go -C \"$SOMEWHERE\" test ./...", "uncertain"},
		// Any other option that names another checkout leaves it uncertain.
		{"ROOT", "go test -o WT/out ./...", "uncertain"},
		{"ROOT", "go test -coverprofile=WT/cover.out ./...", "uncertain"},
		{"ROOT", "python -m pytest --rootdir WT -q", "uncertain"},
		{"WT", "python -m pytest --rootdir=ROOT -q", "uncertain"},
		{"ROOT", "python tools/links.py --prefix WT", "uncertain"},
		{"WT", "python tools/links.py --prefix ../..", "uncertain"},
		{"ROOT", "npm test --prefix WT", "uncertain"},
		{"ROOT", "npm test -- --prefix WT", "uncertain"},
		{"WT", "npm test -- --prefix ROOT", "uncertain"},
		{"ROOT", "go test ./... -args -C WT", "uncertain"},
		{"ROOT", "pre-commit run -- -C WT", "uncertain"},
		{"WT", "make verify -C ROOT", "uncertain"},
		{"WT", "python -m pytest --config \"$SOMEWHERE\"", "uncertain"},
		{"WT", "python -m pytest --junitxml TMP/out.xml", "assigned:."},
		{"WT", "python -m pytest --rootdir apps", "assigned:."},
		// A path after an option may be its value or the script to run.
		{"ROOT", "python -I TMP/probe.py", "uncertain"},
		{"ROOT", "python -I -B TMP/probe.py WT", "uncertain"},
		{"ROOT", "python -m pytest --junitxml TMP/out.xml", "uncertain"},
		{"ROOT", "python -m pytest tests/api --junitxml TMP/out.xml", "main:."},
		{"ROOT", "python -I tools/links.py", "main:."},
		// A path to run changes nothing.
		{"ROOT", "WT/.venv/bin/python -m pytest WT/tests/api", "main:."},
		{"ROOT", "WT/scripts/smoke.sh fast", "main:."},
		{"ROOT", "python WT/tools/links.py HEAD", "main:."},
		{"WT", "ROOT/.venv/bin/python -m pytest tests/api", "assigned:."},
		// Wrappers, the engine's own included, whose options do not move a check.
		{"ROOT", "rtk timeout 60 env CI=1 go test ./...", "main:."},
		{"ROOT", "sh -c 'cd WT && go test ./...'", "assigned:."},
		{"WT", "ENGINE -C ROOT admit --max-wait 600 -- bun run --cwd apps/app test unit", "assigned:apps/app"},
		{"ROOT", "ENGINE -C WT admit --max-wait 600 -- bun run --cwd apps/app test unit", "main:apps/app"},
		{"ROOT", "ENGINE run-live --task task-1 --timeout 60 -- env CI=1 go -C WT test ./...", "assigned:."},
		{"ROOT", "ENGINE admit -- sh -c 'cd WT && go test ./...'", "assigned:."},
		// Several checks in one command.
		{"WT", "go test ./... | tail -5; (cd ROOT && pre-commit run --all-files)", "assigned:. main:."},
	} {
		attempt := f.attempt("coder-1", tc.dir, tc.command)
		if got := f.where(attempt); got != tc.want {
			t.Errorf("in %s, %q works in %q, want %q", tc.dir, tc.command, got, tc.want)
		}
		refused := strings.Contains(tc.want, "main:") || strings.Contains(tc.want, "other:")
		if reason := f.gate(attempt); (reason != "") != refused {
			t.Errorf("in %s, %q: reason %q, want refused = %v", tc.dir, tc.command, reason, refused)
		}
	}
}

func TestDirectCheckIsWhatTheProjectDeclares(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	for command, check := range map[string]bool{
		"go test ./internal/...":                    true,
		"go -v test":                                true,
		"python3.12 -m pytest":                      true,
		"pytest -k 'a or b' tests/api":              true,
		"pytest -q":                                 true,
		"pytest tests":                              true, // A directory, as ./tests is.
		"pytest ./tests":                            true,
		"cd tests && pytest api":                    true,
		"pytest missing":                            false,
		"command pytest":                            true,
		"command -v pytest":                         false,
		"command -V pytest":                         false,
		"python tools/other.py":                     true,
		"scripts/smoke.sh":                          false, // Another operation of the script: "fast" is declared.
		"scripts/smoke.sh fast":                     true,
		"make verify":                               true,
		"go vet ./...":                              false,
		"go version":                                false,
		"go test --help":                            false,
		"pytest --version":                          false,
		"make deploy":                               false,
		"cargo test":                                false,
		"python TMP/probe.py":                       false,
		"TMP/scripts/smoke.sh fast":                 false,
		"python -c 'import os; print(os.getcwd())'": false,
		"python - <<'E'\nprint(1)\nE":               false,
		"python <<'E'\nprint(1)\nE":                 false,
		"echo go test ./...":                        false,
		"grep -rn 'go test' .":                      false,
		"git diff --check":                          false,
		"cat apps/cli/go.mod":                       false,
		"ENGINE get tasks task-1":                   false,
		"ENGINE submit-for-review task-1 HEAD":      false,
		"ENGINE submit-verdict task-1 REJECTED --reason 'go test fails'": false,
		"ENGINE write-checkpoint task-1 --validation 'go test ./...'":    false,
	} {
		if reason := f.gate(f.attempt("coder-1", "ROOT", command)); (reason != "") != check {
			t.Errorf("%q from the main checkout: reason %q, want refused = %v", command, reason, check)
		}
	}
}

// A path selects the same check however it is written, in the declaration and
// in the attempt.
func TestDirectCheckReadsPathsInDeclarationsToo(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	for _, declared := range []string{"pytest tests", "pytest ./tests", "pytest tests/api"} {
		state := &models.State{Tasks: []models.Task{{ID: checkedTask, Validation: []string{declared, "make verify"}}}}
		for command, want := range map[string]int{"pytest tests": 1, "pytest ./tests": 1, "pytest tests/api": 1, "make verify": 1, "make deploy": 0} {
			if got := declaredChecks(f.root, checkedTask, state, candidateChecks(f.attempt("coder-1", "ROOT", command))); len(got) != want {
				t.Errorf("with %q declared, %q is %d checks, want %d", declared, command, len(got), want)
			}
		}
	}
}

func TestDirectCheckRefusalNamesBothCheckouts(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	reason := f.gate(f.attempt("coder-1", "ROOT", "SERVICE_TOKEN=abc123 go -C apps/cli test ./... -url postgres://me:hunter2@db/x -id "+testhelpers.TestAgentGeneration))
	for _, want := range []string{"go -C apps/cli test", "the main checkout (" + filepath.Join(f.root, "apps/cli") + ")", "task " + checkedTask, "cd " + filepath.ToSlash(filepath.Join(f.wt, "apps/cli"))} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q does not hold %q", reason, want)
		}
	}
	for _, secret := range []string{"abc123", "hunter2", testhelpers.TestAgentGeneration} {
		if strings.Contains(reason, secret) {
			t.Errorf("the reason shows a value it should hide")
		}
	}
	if reason := f.gate(f.attempt("coder-1", "OTHER", "go test ./...")); !strings.Contains(reason, "the worktree of task "+otherTask) {
		t.Errorf("reason %q does not name the other task", reason)
	}
}

// Only a doer or reviewer working on a task with a worktree is judged.
func TestDirectCheckJudgesTaskHoldersOnly(t *testing.T) {
	t.Parallel()
	f := newCheckoutFixture(t)
	const command = "go test ./..."
	if f.gate(f.attempt("code-reviewer-1", "ROOT", command)) == "" || f.gate(f.attempt("code-reviewer-1", "WT", command)) == "" {
		t.Error("a reviewer's check outside the reviewed worktree ran")
	}
	requireAllowed(t, "the reviewer's own worktree", f.gate(f.attempt("code-reviewer-1", "OTHER", command)))
	requireAllowed(t, "an orchestrator", f.gate(f.attempt("orchestrator-1", "ROOT", command)))
	requireAllowed(t, "a doer without a task", f.gate(f.attempt("coder-7", "ROOT", command)))
	replaced := f.attempt("coder-1", "ROOT", command)
	replaced.Authority.Generation = "replaced-generation"
	requireAllowed(t, "a replaced session", f.gate(replaced))
	outsider := f.attempt("coder-7", "ROOT", command)
	outsider.TaskID = checkedTask
	requireAllowed(t, "a session launched for a task another agent holds", f.gate(outsider))

	held := f.attempt("coder-1", "ROOT", command)
	if err := os.RemoveAll(f.wt); err != nil {
		t.Fatal(err)
	}
	requireAllowed(t, "a task without a worktree", f.gate(held))
	if err := os.MkdirAll(f.wt, 0o755); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, "the same task with one", f.gate(held), "Check refused")
	if err := os.WriteFile(f.statePath, []byte("tasks: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	requireAllowed(t, "unreadable state", f.gate(held))
}
