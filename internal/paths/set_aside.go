package paths

// SetAsideDir returns the branded runtime directory holding, per task and
// claim, the drafts write-checkpoint moved out of a task worktree (ADR-0268).
// Nothing in the engine deletes them.
func (p LizaPaths) SetAsideDir() string {
	return p.get("set-aside")
}
