package pairingindex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/scipsearch"
)

func TestRenderScipCommandOffersOwnershipOnlyForNestedPython(t *testing.T) {
	for _, test := range []struct {
		language scipsearch.Language
		root     string
		nested   string
		want     bool
	}{
		{scipsearch.LanguagePython, "apps/api", "apps/api/child", true},
		{scipsearch.LanguagePython, "apps/api", "apps/api-v2", false},
		{scipsearch.LanguageGo, ".", "child", false},
		{scipsearch.LanguageTypeScript, ".", "child", false},
	} {
		script := renderScipCommand(scipsearch.LanguageAggregatePlan{
			Language: test.language,
			IndexPlans: []scipsearch.RuntimeCommandPlan{
				{Language: test.language, Root: test.root},
				{Language: test.language, Root: test.nested},
			},
		})
		if got := strings.Contains(script, `scip-search --help 3>&- | grep -Fq -- --prefer-nested-roots`); got != test.want {
			t.Errorf("%s roots %q and %q: capability check = %t, want %t", test.language, test.root, test.nested, got, test.want)
		}
	}
}

func TestInstalledNestedPythonIndexAssignsDocumentOwnership(t *testing.T) {
	if _, err := exec.LookPath("scip-python"); err != nil {
		t.Skip("scip-python is required for the real SCIP integration check")
	}
	help, err := exec.Command("scip-search", "--help").Output()
	if err != nil || !strings.Contains(string(help), "--prefer-nested-roots") {
		t.Skip("scip-search with --prefer-nested-roots is required")
	}

	repo := initGitRepo(t)
	child := filepath.Join(repo, "child")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "pyproject.toml"), "[project]\nname = \"parent-fixture\"\nversion = \"0.0.0\"\n\n[tool.pyright]\nexclude = [\"child\"]\n", 0644)
	writeFile(t, filepath.Join(repo, "parent_fixture.py"), "from child.child_fixture import from_child\n\ndef from_parent():\n    return from_child()\n", 0644)
	writeFile(t, filepath.Join(child, "pyproject.toml"), "[project]\nname = \"child-fixture\"\nversion = \"0.0.0\"\n", 0644)
	writeFile(t, filepath.Join(child, "child_fixture.py"), "def from_child():\n    return 2\n", 0644)
	plan, err := scipsearch.PlanPairingCommands(scipsearch.PairingPlanOptions{
		ProjectRoot:       repo,
		ExplicitLanguages: []string{"python"},
		GitFiles: func(string) ([]string, error) {
			return []string{"pyproject.toml", "parent_fixture.py", "child/pyproject.toml", "child/child_fixture.py"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot: repo, DisableStacklit: true, ScipPlans: plan.Plans,
	})
	if err != nil {
		t.Fatal(err)
	}
	if output, err := scriptCommand(t, result.Path).CombinedOutput(); err != nil {
		t.Fatalf("index script failed: %v\n%s", err, output)
	}
	for _, want := range []struct {
		symbol string
		owner  string
	}{
		{"from_parent", "parent-fixture"},
		{"from_child", "child-fixture"},
	} {
		output, err := exec.Command("scip-search", "symbols", "--index", filepath.Join(repo, "python.scip"), "--name", want.symbol).CombinedOutput()
		if err != nil || !strings.Contains(string(output), " python "+want.owner+" ") {
			t.Fatalf("symbol %s missing from %s: %v\n%s", want.symbol, want.owner, err, output)
		}
		if strings.Count(string(output), " symbol=") != 1 {
			t.Fatalf("symbol %s appeared more than once: %s", want.symbol, output)
		}
	}
	assertStagingCleanedUp(t, repo)
}
