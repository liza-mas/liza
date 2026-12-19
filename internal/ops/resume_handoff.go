package ops

import (
	"errors"
	"fmt"
	"time"

	"github.com/liza-mas/liza/internal/db"
	lizaerrors "github.com/liza-mas/liza/internal/errors"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/roles"
)

// ResumeHandoffInput contains the parameters for resuming a handoff task.
type ResumeHandoffInput struct {
	ProjectRoot string
	AgentID     string
	Authority   *models.AgentAuthority
	Session     *ValidationSession
}

// ResumeHandoffResult reports the same resume and repair outcomes as owned work.
type ResumeHandoffResult = ResumeOwnedTaskResult

// ResumeHandoff looks for a handoff task assigned to agentID and resumes it.
// Returns Found=false when no resumable handoff exists.
func ResumeHandoff(input ResumeHandoffInput) (*ResumeHandoffResult, error) {
	if input.AgentID == "" {
		return nil, &PreconditionError{Reason: "agent ID is required"}
	}
	if input.Authority != nil {
		if err := requireAuthorityActor(*input.Authority, input.AgentID); err != nil {
			return nil, err
		}
	}

	lp := paths.New(input.ProjectRoot)
	bb := db.For(lp.StatePath())

	// Collect pipeline executing statuses
	resolver, _, err := loadResolver(input.ProjectRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to load pipeline config: %w", err)
	}
	var executingStatuses []models.TaskStatus
	for _, rpName := range resolver.RolePairNames() {
		if es, err := resolver.ExecutingStatus(rpName); err == nil {
			executingStatuses = append(executingStatuses, es)
		}
	}

	state, err := bb.Read()
	if err != nil {
		return nil, fmt.Errorf("failed to read state: %w", err)
	}

	return resumeHandoffWithState(bb, state, input, executingStatuses, resolver)
}

func resumeHandoffWithState(bb *db.Blackboard, state *models.State, input ResumeHandoffInput, executingStatuses []models.TaskStatus, resolver *pipeline.Resolver) (*ResumeHandoffResult, error) {
	agentID, authority := input.AgentID, input.Authority
	now := time.Now().UTC()

	for i := range state.Tasks {
		task := &state.Tasks[i]
		if !isResumableHandoff(task, agentID, executingStatuses) {
			continue
		}
		if reason := resumeWorktreeFailure(git.New(input.ProjectRoot), task); reason != "" {
			blocked, err := blockResumeCandidate(bb, task, agentID, authority, resolver, BuildPipelineTransitions(resolver), reason)
			if err != nil {
				return nil, err
			}
			if blocked {
				return &ResumeHandoffResult{Blocked: true, BlockedTaskID: task.ID, BlockReason: reason}, nil
			}
			continue
		}

		id := task.ID
		wt := *task.Worktree
		preflight, err := prepareResumedValidation(input.ProjectRoot, id, agentID, wt, input.Session, authority)
		if err != nil {
			if errors.Is(err, ErrSystemHalted) {
				return nil, err
			}
			if releaseErr := ReleaseValidationOwnership(input.ProjectRoot, id, agentID, authority); releaseErr != nil {
				return nil, releaseErr
			}
			return nil, err
		}

		err = lifecycleMutation(bb, authority)(func(s *models.State) error {
			if err := preflight.CheckCurrent(s); err != nil {
				return err
			}
			t := s.FindTask(id)
			if t == nil {
				return &lizaerrors.NotFoundError{Entity: notFoundEntityTask, ID: id}
			}
			if len(t.ValidationPrerequisites) > 0 && preflight == nil {
				return validationError(validationContextChanged)
			}
			if !sameResumeCandidate(t, task) {
				return &PreconditionError{Reason: fmt.Sprintf("task %s handoff changed during resume", id)}
			}

			renewLease(s, t)

			t.HandoffPending = false
			t.History = append(t.History, models.TaskHistoryEntry{
				Time:  now,
				Event: models.TaskEventHandoffResumed,
				Agent: &agentID,
			})

			agent, ok := s.Agents[agentID]
			if !ok {
				agent = models.Agent{Role: roles.Coder}
			}
			agent.Status = models.AgentStatusWorking
			agent.CurrentTask = &id
			agent.LeaseExpires = t.LeaseExpires
			agent.Heartbeat = now
			s.Agents[agentID] = agent
			return nil
		})
		if err != nil {
			if IsAgentAuthorityError(err) || preflight != nil {
				return nil, err
			}
			// Conflict on this candidate, try next
			continue
		}

		return &ResumeHandoffResult{
			TaskID:   id,
			Worktree: wt,
			Found:    true,
		}, nil
	}

	return &ResumeHandoffResult{Found: false}, nil
}

// isResumableHandoff checks if the task is a handoff that can be resumed by the given agent.
func isResumableHandoff(task *models.Task, agentID string, executingStatuses []models.TaskStatus) bool {
	if !isExecutingStatus(task.Status, executingStatuses) {
		return false
	}
	if task.AssignedTo == nil || *task.AssignedTo != agentID {
		return false
	}
	if !task.HandoffPending {
		return false
	}
	return true
}

// isExecutingStatus returns true if the status is a pipeline-defined executing state.
func isExecutingStatus(status models.TaskStatus, pipelineExecuting []models.TaskStatus) bool {
	for _, es := range pipelineExecuting {
		if status == es {
			return true
		}
	}
	return false
}
