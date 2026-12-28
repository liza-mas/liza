package models

import "time"

// WriteBoundary is the last content of a task worktree that was authorized
// without a checkpoint: what a claim handed to its doer, or what the doer last
// submitted. Every later change must be covered by a checkpoint of the claim it
// was made in (ADR-0268).
type WriteBoundary struct {
	Commit string `yaml:"commit" json:"commit"`
	// Agent and ClaimedAt name the claim whose checkpoints cover changes made
	// since. Both are empty after a submission: no earlier checkpoint counts.
	Agent     string     `yaml:"agent,omitempty" json:"agent,omitempty"`
	ClaimedAt *time.Time `yaml:"claimed_at,omitempty" json:"claimed_at,omitempty"`
	Attempt   int        `yaml:"attempt,omitempty" json:"attempt,omitempty"`
	Iteration int        `yaml:"iteration,omitempty" json:"iteration,omitempty"`
	// Residue holds a digest per path left uncommitted at the boundary, such as
	// what the post-worktree command wrote.
	Residue map[string]string `yaml:"residue,omitempty" json:"residue,omitempty"`
	// Released holds what the claim's checkpoints covered when the claim ended.
	// They cover nothing written since.
	Released *ReleasedWork `yaml:"released,omitempty" json:"released,omitempty"`

	// FirstAllowedAttempt is the first write a pre-tool hook let through. The
	// tool may still have failed or changed nothing.
	FirstAllowedAttempt *WriteEvidence `yaml:"first_allowed_attempt,omitempty" json:"first_allowed_attempt,omitempty"`
	// FirstObservedChange is the first surviving change the engine saw, covered
	// or not. It does not prove that nothing was written and undone before.
	FirstObservedChange *WriteEvidence `yaml:"first_observed_change,omitempty" json:"first_observed_change,omitempty"`
	// FirstUndeclaredChange is the first one no checkpoint covered.
	FirstUndeclaredChange *WriteEvidence `yaml:"first_undeclared_change,omitempty" json:"first_undeclared_change,omitempty"`
	// SetAside lists the directories holding drafts moved out during the claim.
	SetAside []string `yaml:"set_aside,omitempty" json:"set_aside,omitempty"`
}

// ReleasedWork is the content of a claim's declared changes when it ended.
type ReleasedWork struct {
	// Commit is the worktree's HEAD, or empty when its content could not be
	// read: then no surviving change is known to predate the release.
	Commit string `yaml:"commit,omitempty" json:"commit,omitempty"`
	// Dirty lists, per declared path HEAD does not hold as is, the versions its
	// commit, index entry and file held.
	Dirty map[string][]string `yaml:"dirty,omitempty" json:"dirty,omitempty"`
}

// WriteEvidence places one write in time relative to the claim's checkpoints.
type WriteEvidence struct {
	Path   string    `yaml:"path" json:"path"`
	Time   time.Time `yaml:"time" json:"time"`
	Source string    `yaml:"source" json:"source"` // the tool or engine check that saw it
	// Checkpoint is the time of the latest checkpoint then in force, if any.
	Checkpoint *time.Time `yaml:"checkpoint,omitempty" json:"checkpoint,omitempty"`
	// Covered reports whether the checkpoints then in force declared the path.
	Covered bool `yaml:"covered" json:"covered"`
}

// ForClaim returns the boundary a claim of task by agent at claimedAt starts
// from, or nil when none was captured.
func (b *WriteBoundary) ForClaim(task *Task, agent string, claimedAt time.Time) *WriteBoundary {
	if b == nil {
		return nil
	}
	return &WriteBoundary{Commit: b.Commit, Residue: b.Residue, Agent: agent, ClaimedAt: &claimedAt,
		Attempt: task.EffectiveAttempt(), Iteration: task.Iteration}
}

// Uncheckpointed reports whether a change no checkpoint covered was observed or
// drafts were set aside, so the claim's order cannot be called clean.
func (b *WriteBoundary) Uncheckpointed() bool {
	return b != nil && (len(b.SetAside) > 0 || b.FirstUndeclaredChange != nil)
}

// Evidence returns what the boundary recorded about its claim, for the history
// event that closes it, or nil when it recorded nothing.
func (b *WriteBoundary) Evidence() map[string]any {
	if b == nil || (b.FirstAllowedAttempt == nil && b.FirstObservedChange == nil && b.FirstUndeclaredChange == nil && len(b.SetAside) == 0) {
		return nil
	}
	evidence := map[string]any{"attempt": b.Attempt, "iteration": b.Iteration}
	if b.Agent != "" {
		evidence["agent"] = b.Agent
	}
	if b.ClaimedAt != nil {
		evidence["claimed_at"] = *b.ClaimedAt
	}
	if b.FirstAllowedAttempt != nil {
		evidence["first_allowed_attempt"] = *b.FirstAllowedAttempt
	}
	if b.FirstObservedChange != nil {
		evidence["first_observed_change"] = *b.FirstObservedChange
	}
	if b.FirstUndeclaredChange != nil {
		evidence["first_undeclared_change"] = *b.FirstUndeclaredChange
	}
	if len(b.SetAside) > 0 {
		evidence["set_aside"] = b.SetAside
	}
	return evidence
}
