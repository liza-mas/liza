package pairingindex

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liza-mas/liza/internal/scipsearch"
)

func TestTypeScriptFallbackUsesGroupedSourceRoots(t *testing.T) {
	repo := initGitRepo(t)
	hooks, panel := filepath.Join(repo, "hooks"), filepath.Join(repo, "panel")
	fixtures := filepath.Join(hooks, "fixtures")
	for _, root := range []string{fixtures, panel} {
		if err := os.MkdirAll(root, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(hooks, "mod.ts"), "export const mod = 1\n", 0644)
	writeFile(t, filepath.Join(fixtures, "shared.ts"), "export const shared = 1\n", 0644)
	writeFile(t, filepath.Join(panel, "panel.ts"), "export const panel = 1\n", 0644)
	outputPath := filepath.Join(repo, "typescript.scip")
	plan := typescriptAggregatePlan(repo, outputPath, repo, hooks)
	plan.IndexPlans[0].Args = append(plan.IndexPlans[0].Args, panel)
	plan.IndexPlans[0].TypeScriptSourceRoots = []string{hooks, fixtures, panel}
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot: repo, DisableStacklit: true,
		ScipPlans: []scipsearch.LanguageAggregatePlan{plan},
	})
	if err != nil {
		t.Fatal(err)
	}

	configCopy := filepath.Join(t.TempDir(), "tsconfig.json")
	runIndexScriptWithPath(t, result.Path, writeFakeScipTypeScript(t),
		"LIZA_TEST_SCIP_LOG="+filepath.Join(t.TempDir(), "scip.log"),
		"LIZA_TEST_SCIP_TYPESCRIPT_FAIL_ROOT="+panel,
		"LIZA_TEST_SCIP_TYPESCRIPT_TSCONFIG_COPY="+configCopy,
	)
	var config struct {
		Include []string `json:"include"`
		Exclude []string `json:"exclude"`
	}
	if err := json.Unmarshal([]byte(readFile(t, configCopy)), &config); err != nil {
		t.Fatal(err)
	}
	if got, want := config.Include, []string{
		filepath.ToSlash(hooks) + "/**/*", filepath.ToSlash(fixtures) + "/**/*", filepath.ToSlash(panel) + "/**/*",
	}; !slices.Equal(got, want) {
		t.Fatalf("fallback includes = %v, want %v", got, want)
	}
	if got, want := config.Exclude, []string{
		filepath.ToSlash(hooks) + "/**/node_modules", filepath.ToSlash(fixtures) + "/**/node_modules", filepath.ToSlash(panel) + "/**/node_modules",
	}; !slices.Equal(got, want) {
		t.Fatalf("fallback exclusions = %v, want %v", got, want)
	}
}

// Exercise the real aggregate-index duplicate-document boundary; a successful
// aggregation stub cannot detect a fallback swallowing an independent project.
func TestTypeScriptFallbackPreservesNestedProjectWithRealTools(t *testing.T) {
	for _, tool := range []string{"scip-typescript", "scip-search"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is required for the real SCIP integration check", tool)
		}
	}
	repo := initGitRepo(t)
	nested := filepath.Join(repo, "nested")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "package.json"), `{"name":"fallback-parent","version":"1.0.0"}`, 0644)
	writeFile(t, filepath.Join(repo, "tsconfig.json"), `{"extends":"./missing-generated.json","include":["**/*.ts"],"exclude":["nested"]}`, 0644)
	writeFile(t, filepath.Join(repo, "index.ts"), "export const parentOnly = 1\n", 0644)
	writeFile(t, filepath.Join(nested, "package.json"), `{"name":"healthy-child","version":"1.0.0"}`, 0644)
	writeFile(t, filepath.Join(nested, "tsconfig.json"), `{"compilerOptions":{"noEmit":true},"include":["*.ts"]}`, 0644)
	writeFile(t, filepath.Join(nested, "index.ts"), "export const childOnly = 2\n", 0644)
	outputPath := filepath.Join(repo, "typescript.scip")
	plan := typescriptAggregatePlan(repo, outputPath, repo, repo)
	plan.IndexPlans = append(plan.IndexPlans, typescriptAggregatePlan(repo, outputPath, nested, nested).IndexPlans...)
	result, err := InstallIndexScript(InstallIndexScriptOptions{
		RepoRoot: repo, DisableStacklit: true,
		ScipPlans: []scipsearch.LanguageAggregatePlan{plan},
	})
	if err != nil {
		t.Fatal(err)
	}
	output, err := scriptCommand(t, result.Path).CombinedOutput()
	if err != nil {
		t.Fatalf("index script failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "with a fallback tsconfig") {
		t.Fatalf("expected the broken parent to use fallback, got:\n%s", output)
	}
	for _, name := range []string{"parentOnly", "childOnly"} {
		found, err := exec.Command("scip-search", "symbols", "--index", outputPath, "--name", name).CombinedOutput()
		if err != nil || !strings.Contains(string(found), name) {
			t.Fatalf("aggregate lost %s: %v\n%s", name, err, found)
		}
	}
	assertStagingCleanedUp(t, repo)
}
