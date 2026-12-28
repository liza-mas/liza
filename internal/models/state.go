package models

import (
	"fmt"

	"github.com/liza-mas/liza/internal/roles"
)

// State represents the complete Liza state.yaml structure
type State struct {
	Version             int                                       `yaml:"version"`
	PipelineVersion     int                                       `yaml:"pipeline_version,omitempty"`
	MutationSequence    uint64                                    `yaml:"mutation_sequence,omitempty" json:"mutation_sequence,omitempty"`
	Goal                Goal                                      `yaml:"goal"`
	Tasks               []Task                                    `yaml:"tasks"`
	Agents              map[string]Agent                          `yaml:"agents"`
	AgentHealth         map[string]AgentHealth                    `yaml:"agent_health,omitempty"`
	ValidationReadiness map[string]map[string]ValidationReadiness `yaml:"validation_readiness,omitempty"`
	Discovered          []Discovery                               `yaml:"discovered"`
	HumanNotes          []HumanNote                               `yaml:"human_notes"`
	SpecChanges         []SpecChange                              `yaml:"spec_changes"`
	Anomalies           []Anomaly                                 `yaml:"anomalies"`
	QuarantinedVerdicts []QuarantinedVerdict                      `yaml:"quarantined_verdicts,omitempty"`
	ProofReaffirmations []ProofReaffirmation                      `yaml:"proof_reaffirmations,omitempty"`
	// RuntimeInputs is the consumption ledger (ADR-0169), keyed by each
	// instance's keyed identity digest.
	RuntimeInputs  map[string]RuntimeInputInstance `yaml:"runtime_inputs,omitempty"`
	Sprint         Sprint                          `yaml:"sprint"`
	SprintHistory  []SprintSummary                 `yaml:"sprint_history,omitempty"`
	CircuitBreaker CircuitBreaker                  `yaml:"circuit_breaker"`
	// PendingCheckpointSummary records a checkpoint whose steering report has
	// not been written yet. It lives here rather than on Sprint because a
	// sprint rollover replaces Sprint wholesale — including its timeline — so
	// a checkpoint identified only by Sprint.Timeline.CheckpointAt disappears
	// when another role auto-resumes a terminal checkpoint into a new sprint
	// before the orchestrator has looked.
	PendingCheckpointSummary *PendingCheckpointSummary `yaml:"pending_checkpoint_summary,omitempty"`
	// PoolReservations hold run-wide slots for roles with actionable work and
	// no agent, in reservation order. Pool auto-repair is the only writer;
	// registration and surplus retirement read them (ADR-0246).
	PoolReservations []PoolReservation `yaml:"pool_reservations,omitempty"`
	// IntegrationBudgetChanges is the append-only record of approved changes to the
	// integration and Deep Review budgets (ADR-0267).
	IntegrationBudgetChanges []IntegrationBudgetChange `yaml:"integration_budget_changes,omitempty"`
	Config                   Config                    `yaml:"config"`
	Extra                    map[string]any            `yaml:",inline"`
}

// FindTask returns a pointer to the task with the given ID, or nil if not found.
// The returned pointer refers to the element within s.Tasks, so mutations are
// reflected in the state (useful inside Blackboard.Modify closures).
func (s *State) FindTask(taskID string) *Task {
	for i := range s.Tasks {
		if s.Tasks[i].ID == taskID {
			return &s.Tasks[i]
		}
	}
	return nil
}

// FindTaskIndex returns the index of the task with the given ID, or -1 if not found.
// Use when you need to remove a task from the slice.
func (s *State) FindTaskIndex(taskID string) int {
	for i := range s.Tasks {
		if s.Tasks[i].ID == taskID {
			return i
		}
	}
	return -1
}

// FindOrchestratorID returns the agent ID of the registered orchestrator.
// Returns an error if zero or more than one orchestrator is registered,
// since map iteration order is nondeterministic.
//
// Lease expiry is intentionally not checked here. This function answers
// "who is the orchestrator?" not "is the orchestrator alive?". The
// registration guard in agent.registerAgent prevents two live orchestrators;
// stale agents should be cleaned up via delete-agent.
func (s *State) FindOrchestratorID() (string, error) {
	var found string
	for id, agent := range s.Agents {
		if agent.Role == roles.Orchestrator {
			if found != "" {
				return "", fmt.Errorf("multiple orchestrators registered (%s, %s); pass --agent-id explicitly", found, id)
			}
			found = id
		}
	}
	if found == "" {
		return "", fmt.Errorf("no orchestrator agent registered; pass --agent-id explicitly")
	}
	return found, nil
}
