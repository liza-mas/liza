package main

import (
	"io"
	"path/filepath"
	"sync"
	"testing"

	"github.com/liza-mas/liza/internal/db"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestResetRootCmdForTestResetsIdentityFlags(t *testing.T) {
	// --agent-id is now a local flag on specific commands (e.g. submit-verdict)
	if err := submitVerdictCmd.Flags().Set("agent-id", "coder-123"); err != nil {
		t.Fatalf("set --agent-id failed: %v", err)
	}
	// --changed-by is now a local flag on specific commands (e.g. pause)
	if err := pauseCmd.Flags().Set("changed-by", "auditor-4"); err != nil {
		t.Fatalf("set --changed-by failed: %v", err)
	}
	if err := markBlockedCmd.Flags().Set("repair-evidence", "rbac failure"); err != nil {
		t.Fatalf("set --repair-evidence failed: %v", err)
	}
	if err := rootCmd.PersistentFlags().Set("project-root", "/tmp/liza-project"); err != nil {
		t.Fatalf("set --project-root failed: %v", err)
	}
	if err := submitVerdictCmd.Flags().Set("review-commit", quarantinedVerdictTestCommit); err != nil {
		t.Fatalf("set --review-commit failed: %v", err)
	}
	if err := getCmd.Flags().Set("format", "yaml"); err != nil {
		t.Fatalf("set --format failed: %v", err)
	}
	if err := tuiCmd.Flags().Set("headless", "true"); err != nil {
		t.Fatalf("set --headless failed: %v", err)
	}
	if err := markBlockedCmd.Flags().Set("depends-on", "dep-task"); err != nil {
		t.Fatalf("set --depends-on failed: %v", err)
	}

	resetRootCmdForTest(t)

	agentID, err := submitVerdictCmd.Flags().GetString("agent-id")
	if err != nil {
		t.Fatalf("get --agent-id failed: %v", err)
	}
	if agentID != "" {
		t.Fatalf("--agent-id = %q, want empty", agentID)
	}

	changedBy, err := pauseCmd.Flags().GetString("changed-by")
	if err != nil {
		t.Fatalf("get --changed-by failed: %v", err)
	}
	if changedBy != "" {
		t.Fatalf("--changed-by = %q, want empty", changedBy)
	}

	repairEvidence, err := markBlockedCmd.Flags().GetStringArray("repair-evidence")
	if err != nil {
		t.Fatalf("get --repair-evidence failed: %v", err)
	}
	if len(repairEvidence) != 0 {
		t.Fatalf("--repair-evidence = %v, want empty", repairEvidence)
	}
	projectRoot, err := rootCmd.PersistentFlags().GetString("project-root")
	if err != nil {
		t.Fatalf("get --project-root failed: %v", err)
	}
	if projectRoot != "" {
		t.Fatalf("--project-root = %q, want empty", projectRoot)
	}
	for _, flag := range []*pflag.Flag{
		submitVerdictCmd.Flags().Lookup("review-commit"), getCmd.Flags().Lookup("format"),
		tuiCmd.Flags().Lookup("headless"), markBlockedCmd.Flags().Lookup("depends-on"),
	} {
		if flag.Value.String() != flag.DefValue || flag.Changed {
			t.Fatalf("--%s retained prior invocation state", flag.Name)
		}
	}
}

func TestResetRootCmdForTestClearsBlackboardSingletons(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.yaml")

	first := db.For(statePath)
	if first == nil {
		t.Fatal("db.For returned nil")
	}

	resetRootCmdForTest(t)

	second := db.For(statePath)
	if second == first {
		t.Fatal("expected singleton map reset to return a fresh instance")
	}
}

func TestResetRootCmdForTestClearsHelpFlagState(t *testing.T) {
	rootCmd.SetOut(io.Discard)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs([]string{"get", "--help"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("execute get --help failed: %v", err)
	}

	getCmd, _, err := rootCmd.Find([]string{"get"})
	if err != nil {
		t.Fatalf("find get command failed: %v", err)
	}
	helpFlag := getCmd.Flags().Lookup("help")
	if helpFlag == nil {
		t.Fatal("get command help flag not found")
	}
	if !helpFlag.Changed {
		t.Fatal("expected help flag to be marked changed after get --help")
	}

	resetRootCmdForTest(t)

	if helpFlag.Changed {
		t.Fatal("expected help flag changed state to be reset")
	}
	if helpFlag.Value.String() != helpFlag.DefValue {
		t.Fatalf("help flag value = %q, want default %q", helpFlag.Value.String(), helpFlag.DefValue)
	}
}

func TestResetRootCmdForTestClearsScipSearchFlagState(t *testing.T) {
	if err := initCmd.Flags().Set("scip-search", "go"); err != nil {
		t.Fatalf("set --scip-search failed: %v", err)
	}
	if err := initCmd.Flags().Set("scip-search", "typescript"); err != nil {
		t.Fatalf("set --scip-search failed: %v", err)
	}

	resetRootCmdForTest(t)

	values, err := initCmd.Flags().GetStringArray("scip-search")
	if err != nil {
		t.Fatalf("get --scip-search failed: %v", err)
	}
	if len(values) != 0 {
		t.Fatalf("--scip-search = %v, want empty", values)
	}
	if initCmd.Flags().Changed("scip-search") {
		t.Fatal("expected --scip-search changed state to be reset")
	}
}

func resetRootCmdForTest(t *testing.T) {
	t.Helper()

	// Reset once; t.Cleanup ensures no leaked singletons after the test.
	// NOTE: These tests are sequential (os.Chdir prevents t.Parallel).
	// If parallelism is ever enabled, ResetInstances would need per-test
	// isolation (e.g. a scoped registry) instead of a global clear.
	db.ResetInstances()
	t.Cleanup(db.ResetInstances)

	resetHelpFlag(t, rootCmd)
	resetFlagIfPresent(rootCmd, "project-root")
	resetFlagIfPresent(rootCmd, "check-update")
	resetFlagIfPresent(rootCmd, "update-channel")
	removeGeneratedCompletionCmdForTest(rootCmd)
	for _, child := range rootCmd.Commands() {
		resetCommandFlagsForTest(t, child)
	}
	isolateInitConfigDefaultForTest(t)

	rootCmd.SetOut(io.Discard)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs(nil)
}

// registeredInitConfigDefault is init's --config default as the command
// registered it from the real home. It is read on the first reset, and is the
// registered value because no test changes the default before its first reset.
var registeredInitConfigDefault = sync.OnceValue(func() string {
	return initCmd.Flags().Lookup("config").DefValue
})

// isolateInitConfigDefaultForTest clears that registered default, so a
// developer's own global pipeline never decides what init does in a test. A
// default a test set itself (to its own fake home's pipeline) is kept. The
// cleanup restores the flag as this call found it; cleanups run last in, first
// out, so the test's first reset puts the registered default back last.
func isolateInitConfigDefaultForTest(t *testing.T) {
	t.Helper()
	registered := registeredInitConfigDefault()
	configFlag := initCmd.Flags().Lookup("config")
	previousDefault, previousValue, previousChanged := configFlag.DefValue, configFlag.Value.String(), configFlag.Changed
	t.Cleanup(func() {
		configFlag.DefValue = previousDefault
		_ = configFlag.Value.Set(previousValue)
		configFlag.Changed = previousChanged
	})
	if configFlag.DefValue != registered {
		return
	}
	configFlag.DefValue = ""
	_ = configFlag.Value.Set("")
	configFlag.Changed = false
}

func removeGeneratedCompletionCmdForTest(cmd *cobra.Command) {
	for _, child := range cmd.Commands() {
		if child.Name() == "completion" {
			cmd.RemoveCommand(child)
			return
		}
	}
}

func resetCommandFlagsForTest(t *testing.T, cmd *cobra.Command) {
	t.Helper()
	resetHelpFlag(t, cmd)
	// Every registered flag, so a newly added one cannot leak between tests.
	cmd.Flags().VisitAll(resetFlag)
	cmd.PersistentFlags().VisitAll(resetFlag)
	for _, child := range cmd.Commands() {
		resetCommandFlagsForTest(t, child)
	}
}

func resetFlagIfPresent(cmd *cobra.Command, name string) {
	f := cmd.Flags().Lookup(name)
	if f == nil {
		f = cmd.PersistentFlags().Lookup(name)
	}
	if f != nil {
		resetFlag(f)
	}
}

func resetFlag(f *pflag.Flag) {
	if sliceValue, ok := f.Value.(pflag.SliceValue); ok {
		_ = sliceValue.Replace(nil)
		f.Changed = false
		return
	}
	_ = f.Value.Set(f.DefValue)
	f.Changed = false
}

type testingHelper interface {
	Helper()
	Fatalf(string, ...any)
}

func resetHelpFlag(t testingHelper, cmd *cobra.Command) {
	t.Helper()

	helpFlag := cmd.Flags().Lookup("help")
	if helpFlag == nil {
		return
	}
	if err := cmd.Flags().Set("help", "false"); err != nil {
		t.Fatalf("failed to reset help flag for %s: %v", cmd.CommandPath(), err)
	}
	helpFlag.Changed = false
}
