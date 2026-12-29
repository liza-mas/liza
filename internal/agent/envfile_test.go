package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/sessionvalidation"
)

func TestAgentTaskEnvReplacesInheritedIdentity(t *testing.T) {
	name, legacy := brand.EnvName("TASK_ID"), brand.LegacyEnvName("TASK_ID")
	base := []string{"KEEP=unchanged", name + "=stale", legacy + "=older", name + "=duplicate"}
	before := append([]string(nil), base...)
	for _, taskID := range []string{"task-778", ""} {
		got := agentTaskEnv(base, taskID)
		want := []string{"KEEP=unchanged", name + "=" + taskID}
		if name != legacy {
			want = append(want, legacy+"="+taskID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("task %q: got %v, want %v", taskID, got, want)
		}
		if !reflect.DeepEqual(base, before) {
			t.Fatal("input environment mutated")
		}
	}
}

// Each launch has an identity of its own, whatever its parent process carries.
func TestSessionLaunchEnvNamesEachLaunch(t *testing.T) {
	name, legacy := brand.EnvName(ops.SessionLaunchIDEnvSuffix), brand.LegacyEnvName(ops.SessionLaunchIDEnvSuffix)
	base := []string{"KEEP=unchanged", name + "=inherited", legacy + "=inherited"}
	launch := func() string {
		t.Helper()
		env := sessionLaunchEnv(base, "task-778")
		value := envValue(env, name)
		if value == "" || value == "inherited" || envValue(env, legacy) != value || envValue(env, brand.EnvName("TASK_ID")) != "task-778" || envValue(env, "KEEP") != "unchanged" {
			t.Fatal("the launch does not carry its own identity and its task under both names")
		}
		return value
	}
	if first, second := launch(), launch(); first == second {
		t.Fatal("two launches share an identity")
	}
}

func TestResolveOptionalEnvFile(t *testing.T) {
	loadEnvFile := func(path string) []string {
		t.Helper()
		env, err := sessionvalidation.ResolveEnvironment(nil, "", []string{path}, true)
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	t.Run("missing optional file adds no variables", func(t *testing.T) {
		got := loadEnvFile("/nonexistent/path/claude.env")
		if len(got) != 0 {
			t.Fatalf("expected no variables, got %v", got)
		}
	})

	t.Run("parses KEY=VALUE lines", func(t *testing.T) {
		dir := t.TempDir()
		envFile := filepath.Join(dir, "claude.env")
		content := "FOO=bar\nBAZ=qux\n"
		if err := os.WriteFile(envFile, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		got := loadEnvFile(envFile)
		want := []string{"FOO=bar", "BAZ=qux"}
		slices.Sort(want)
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("skips comments and empty lines", func(t *testing.T) {
		dir := t.TempDir()
		envFile := filepath.Join(dir, "claude.env")
		content := "# comment\n\n  \nFOO=bar\n# another comment\nBAZ=qux\n"
		if err := os.WriteFile(envFile, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		got := loadEnvFile(envFile)
		want := []string{"FOO=bar", "BAZ=qux"}
		slices.Sort(want)
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("skips lines without equals", func(t *testing.T) {
		dir := t.TempDir()
		envFile := filepath.Join(dir, "claude.env")
		content := "GOOD=value\nBADLINE\nALSO_GOOD=123\n"
		if err := os.WriteFile(envFile, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		got := loadEnvFile(envFile)
		want := []string{"GOOD=value", "ALSO_GOOD=123"}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("strips inline comments", func(t *testing.T) {
		dir := t.TempDir()
		envFile := filepath.Join(dir, "claude.env")
		content := "FOO=bar # this is a comment\nBAZ=qux  # another one\n"
		if err := os.WriteFile(envFile, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		got := loadEnvFile(envFile)
		want := []string{"FOO=bar", "BAZ=qux"}
		slices.Sort(want)
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("handles values with equals signs", func(t *testing.T) {
		dir := t.TempDir()
		envFile := filepath.Join(dir, "claude.env")
		content := "KEY=value=with=equals\n"
		if err := os.WriteFile(envFile, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		got := loadEnvFile(envFile)
		if len(got) != 1 || got[0] != "KEY=value=with=equals" {
			t.Fatalf("got %v, want [KEY=value=with=equals]", got)
		}
	})
}

func TestAgentProcessEnvExportsBrandedAndLegacyAgentID(t *testing.T) {
	previous := brand.EnvPrefix
	brand.EnvPrefix = "ACME_AGENT"
	defer func() {
		brand.EnvPrefix = previous
	}()

	got := agentProcessEnv([]string{
		"ACME_AGENT_AGENT_ID=old-branded",
		"LIZA_AGENT_ID=old-legacy",
		"ACME_AGENT_AGENT_GENERATION=old-branded-generation",
		"LIZA_AGENT_GENERATION=old-legacy-generation",
		"PATH=/bin",
	}, "coder-7", "generation-7")

	want := []string{
		"PATH=/bin",
		"ACME_AGENT_AGENT_ID=coder-7",
		"ACME_AGENT_AGENT_GENERATION=generation-7",
		"LIZA_AGENT_ID=coder-7",
		"LIZA_AGENT_GENERATION=generation-7",
	}
	if len(got) != len(want) {
		t.Fatalf("agentProcessEnv() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("agentProcessEnv()[%d] = %q, want %q (full env %v)", i, got[i], want[i], got)
		}
	}
}
