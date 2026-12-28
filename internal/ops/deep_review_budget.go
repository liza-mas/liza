package ops

import (
	"errors"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/usage"
)

var (
	ErrDeepReviewBudget      = errors.New("deep review budget refuses further work")
	ErrDeepReviewTurnPending = errors.New("previous Deep Review turn is settling")
)

// BeginDeepReviewTurn is called at the existing, authority-checked provider
// start barrier. The state transaction serializes starts across both roles.
func BeginDeepReviewTurn(bb *db.Blackboard, authority models.AgentAuthority, taskID, turnID string, timeout time.Duration) error {
	now := time.Now().UTC()
	return ModifyWithAgentAuthority(bb, authority, func(state *models.State) error {
		task := state.FindTask(taskID)
		agent := state.Agents[authority.ID]
		if !isDeepReviewTask(task) || state.Goal.Integration == nil || agent.CurrentTask == nil || *agent.CurrentTask != taskID {
			return &PreconditionError{Reason: "Deep Review launch requires the current assigned task"}
		}
		lifecycle := state.Goal.Integration
		if lifecycle.DeepUsage == nil {
			lifecycle.DeepUsage = &models.DeepReviewUsage{}
		}
		total := lifecycle.DeepUsage
		policy := state.Config.DeepReview.WithDefaults()
		if reason := deepReviewBudgetReason(policy, total); reason != "" {
			return fmt.Errorf("%w: %s", ErrDeepReviewBudget, reason)
		}
		if total.Pending != nil {
			if !deepReviewTurnInterrupted(state, total.Pending, now) {
				return ErrDeepReviewTurnPending
			}
			if policy.TokenLimit > 0 {
				return fmt.Errorf("%w: an interrupted turn has unknown usage; disable the token limit to resume if usage cannot be recovered", ErrDeepReviewBudget)
			}
			total.UnknownTurns++
			total.UnpricedTurns++
		}
		total.Pending = &models.DeepReviewTurn{
			ID: turnID, TaskID: taskID, AgentID: authority.ID, AgentGeneration: authority.Generation,
			Started: now, Deadline: now.Add(timeout),
		}
		return nil
	})
}

func deepReviewTurnInterrupted(state *models.State, turn *models.DeepReviewTurn, now time.Time) bool {
	agent, registered := state.Agents[turn.AgentID]
	return !registered || agent.Generation != turn.AgentGeneration || !now.Before(turn.Deadline)
}

// SettleDeepReviewTurn consumes only the matching pending receipt. An
// authoritative result can settle once, including after its task verdict.
func SettleDeepReviewTurn(bb *db.Blackboard, turnID string, record usage.Record) error {
	return bb.Modify(func(state *models.State) error {
		lifecycle := state.Goal.Integration
		if lifecycle == nil || lifecycle.DeepUsage == nil {
			return nil
		}
		total := lifecycle.DeepUsage
		if total.Pending == nil || total.Pending.ID != turnID {
			return nil
		}
		if record.Provenance == usage.ProvenanceTerminalAuthoritative && record.TaskID == total.Pending.TaskID &&
			record.AgentID == total.Pending.AgentID {
			total.KnownTokens += int64(record.FreshInputTokens) + int64(record.CacheReadTokens) +
				int64(record.CacheWriteTokens) + int64(record.OutputTokens)
		} else {
			total.UnknownTurns++
		}
		if record.CostUSD == nil {
			total.UnpricedTurns++
		} else {
			total.CostUSD += *record.CostUSD
		}
		total.Pending = nil
		return nil
	})
}

func deepRepairAdmission(state *models.State, task *models.Task) error {
	if !isDeepReviewTask(task) || state.Goal.Integration == nil {
		return nil
	}
	usage := state.Goal.Integration.DeepUsage
	if deepRepairLimitReached(state, task.ID) {
		return &PreconditionError{Reason: "Deep Review repair-round limit reached; accepted report retains the outstanding findings; " + integrationBudgetGuidance()}
	}
	if reason := deepReviewBudgetReason(state.Config.DeepReview.WithDefaults(), usage); reason != "" {
		return fmt.Errorf("%w: %s", ErrDeepReviewBudget, reason)
	}
	if usage != nil && usage.Pending != nil {
		if !deepReviewTurnInterrupted(state, usage.Pending, time.Now()) {
			return ErrDeepReviewTurnPending
		}
		if state.Config.DeepReview.WithDefaults().TokenLimit > 0 {
			return ErrDeepReviewBudget
		}
	}
	return nil
}
