package paths

// DeferredLaneWorktreeName is the first lane worktree's directory name in
// DeferredValidationDir; later lanes append "-1", "-2" and so on.
const DeferredLaneWorktreeName = "worktree"

// DeferredValidationDir returns the branded runtime directory holding the
// deferred-validation lane worktrees and their runner's files (ADR-0204). The
// index hooks' dispatcher exempts the lanes it holds (ADR-0156).
func (p LizaPaths) DeferredValidationDir() string {
	return p.get("deferred-validation")
}
