package commands

import (
	"errors"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
)

// SprintCheckpointNoOp is the result of an agent's request that needed no
// checkpoint: nothing was written.
type SprintCheckpointNoOp struct {
	NoOp    bool   `json:"no_op"`
	Message string `json:"message"`
}

// CreateSprintCheckpoint creates a checkpoint with an empty trigger, from which
// ops detects a transition checkpoint. An operator always gets one; an agent
// whose request has no reason gets a no-op instead.
func CreateSprintCheckpoint(projectRoot string, byAgent bool) (*ops.SprintCheckpointResult, *SprintCheckpointNoOp, error) {
	if !byAgent {
		result, err := ops.SprintCheckpoint(projectRoot, "")
		return result, nil, err
	}
	result, err := ops.AgentSprintCheckpoint(projectRoot, false)
	if errors.Is(err, ops.ErrNoCheckpointDue) {
		return nil, &SprintCheckpointNoOp{NoOp: true, Message: "No checkpoint created: " + ops.ErrNoCheckpointDue.Error()}, nil
	}
	return result, nil, err
}

// SprintCheckpointCommand creates a sprint checkpoint and prints the result to stdout.
func SprintCheckpointCommand(projectRoot string, byAgent bool) error {
	result, noOp, err := CreateSprintCheckpoint(projectRoot, byAgent)
	if err != nil {
		return fmt.Errorf("checkpoint: %w", err)
	}
	if noOp != nil {
		fmt.Println(noOp.Message)
		return nil
	}

	fmt.Println("Sprint checkpoint created")
	fmt.Printf("  Status: IN_PROGRESS → CHECKPOINT\n")
	fmt.Printf("  Checkpoint at: %s\n", result.CheckpointAt.Format(time.RFC3339))
	fmt.Println()
	fmt.Printf("Sprint summary written to: %s\n", result.ReportPath)
	fmt.Println()
	if models.IsTransitionCheckpointTrigger(result.Trigger) {
		fmt.Println("Transition gate is pending; doer/reviewer agents may continue existing work.")
		fmt.Printf("Orchestrator transition execution waits for '%s'.\n", brand.Command("resume"))
	} else {
		fmt.Println("Agents will pause at their next check.")
	}
	fmt.Printf("Review the sprint summary, then use '%s' to continue.\n", brand.Command("resume"))
	return nil
}
