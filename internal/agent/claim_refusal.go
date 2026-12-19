package agent

import (
	"errors"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
)

// escalateRefusedClaim hands a candidate's failed claim to the escalation that
// blocks the task once its refusal has proved permanent. Failing to record or
// block is logged and leaves the ordinary retry in place; only a halt or a lost
// registration is returned, since the claim attempt must stop on either.
func escalateRefusedClaim(projectRoot string, authority models.AgentAuthority, role, taskID, boundary string, claimErr error) error {
	blocked, err := ops.EscalateDoerClaimRefusal(ops.DoerClaimRefusalInput{
		ProjectRoot: projectRoot,
		Authority:   authority,
		Role:        role,
		TaskID:      taskID,
		Boundary:    boundary,
		Err:         claimErr,
	})
	if err != nil {
		if ops.IsAgentAuthorityError(err) || errors.Is(err, ops.ErrSystemHalted) {
			return err
		}
		GetLogger().Warn("Failed to escalate refused claim", "task_id", taskID, "error", err)
		return nil
	}
	if blocked {
		GetLogger().Error("Refused claim escalated to BLOCKED for the orchestrator",
			"task_id", taskID, "error", claimErr)
	}
	return nil
}
