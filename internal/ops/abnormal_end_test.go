package ops

import (
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/testhelpers"
)

const stoppedByHook = "hook_stopped"

func (f *c6Fixture) editTask(t *testing.T, edit func(*models.State, *models.Task)) {
	t.Helper()
	if err := f.bb.Modify(func(state *models.State) error {
		edit(state, state.FindTask("task-1"))
		return nil
	}); err != nil {
		t.Fatalf("edit task: %v", err)
	}
}

func (f *c6Fixture) recordAbnormalEnd(t *testing.T, agentID, reason string) CountedAbnormalEnd {
	t.Helper()
	counted, err := RecordAbnormalEnd(f.bb, c6Authority(agentID), f.root, "task-1", reason)
	if err != nil {
		t.Fatalf("RecordAbnormalEnd by %s: %v", agentID, err)
	}
	return counted
}

func holdAsCoder2(s *models.State, task *models.Task) {
	agent := c6LiveAgent("coder", time.Now().UTC())
	agent.Status, agent.CurrentTask = models.AgentStatusWorking, &task.ID
	s.Agents["coder-2"] = agent
	s.ReleaseAgent("coder-1")
	task.AssignedTo = testhelpers.StringPtr("coder-2")
}

// Two ends are on the task when it changes; the third shows whether the change
// was progress.
func TestRecordAbnormalEndRestartsTheCountOnlyOnProgress(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name          string
		agent, reason string
		edit          func(*models.State, *models.Task)
		want          int
	}{
		{name: "nothing changed", want: 3},
		{name: "claimed by another agent", agent: "coder-2", edit: holdAsCoder2, want: 3},
		{name: "a claim bumped the iteration", edit: func(_ *models.State, task *models.Task) { task.Iteration++ }, want: 3},
		{name: "a merge moved the base commit", edit: func(_ *models.State, task *models.Task) { task.BaseCommit = &commit }, want: 3},
		{name: "a session wrote its checkpoint", edit: func(_ *models.State, task *models.Task) {
			task.History = append(task.History, models.TaskHistoryEntry{Time: time.Now().UTC(), Event: models.TaskEventPreExecutionCheckpoint, Agent: testhelpers.StringPtr("coder-1")})
		}, want: 3},

		{name: "another reason", reason: "max_turns", want: 1},
		{name: "a new submission was reviewed", edit: func(_ *models.State, task *models.Task) { task.ReviewCommit = &commit }, want: 1},
		{name: "a review cycle passed", edit: func(_ *models.State, task *models.Task) { task.ReviewCyclesTotal++ }, want: 1},
		{name: "a new attempt", edit: func(_ *models.State, task *models.Task) { task.Attempt = 2 }, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := c6WorkingDoer(t, 1, nil)
			for want := 1; want <= 2; want++ {
				if got := f.recordAbnormalEnd(t, "coder-1", stoppedByHook); got.Count != want {
					t.Fatalf("count = %d, want %d", got.Count, want)
				}
			}
			if tc.edit != nil {
				f.editTask(t, tc.edit)
			}
			agent, reason := "coder-1", stoppedByHook
			if tc.agent != "" {
				agent = tc.agent
			}
			if tc.reason != "" {
				reason = tc.reason
			}

			counted := f.recordAbnormalEnd(t, agent, reason)

			task := f.read(t).FindTask("task-1")
			if counted.Count != tc.want || task.AbnormalEnd == nil || task.AbnormalEnd.Count != tc.want || task.AbnormalEnd.Reason != reason {
				t.Fatalf("counted = %d, task = %+v, want %d for %s", counted.Count, task.AbnormalEnd, tc.want, reason)
			}
			if want := (SupervisorBlockExpectation{Owner: SupervisorBlockOwnerDoer, TransitionID: models.TaskTransitionID(task)}); counted.Observed != want {
				t.Fatalf("observed = %+v, want the task as stored %+v", counted.Observed, want)
			}
		})
	}
}

// Holding a slot is not enough: these tasks moved on during the session, or
// were never the agent's.
func TestRecordAbnormalEndChargesOnlyTheTaskBeingWorked(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*models.State, *models.Task)
	}{
		{"submitted, doer still recorded", func(_ *models.State, task *models.Task) {
			task.Status, task.ReviewCommit = models.TaskStatusReadyForReview, testhelpers.StringPtr("0123456789abcdef0123456789abcdef01234567")
		}},
		{"handed off", func(_ *models.State, task *models.Task) { task.HandoffPending = true }},
		{"held by another agent", holdAsCoder2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := c6WorkingDoer(t, 1, nil)
			f.recordAbnormalEnd(t, "coder-1", stoppedByHook)
			f.editTask(t, tc.edit)
			before := f.bytes(t)

			if counted := f.recordAbnormalEnd(t, "coder-1", stoppedByHook); counted != (CountedAbnormalEnd{}) {
				t.Errorf("counted = %+v, want no charge", counted)
			}
			if after := f.bytes(t); string(after) != string(before) {
				t.Error("an end that is not charged was written")
			}
		})
	}
}

func TestRecordAbnormalEndChargesFirstAndSecondReviews(t *testing.T) {
	for _, status := range []models.TaskStatus{models.TaskStatusReviewing, models.TaskStatusReviewingCode2} {
		t.Run(string(status), func(t *testing.T) {
			f := c6ReviewedTask(t)
			f.editTask(t, func(_ *models.State, task *models.Task) { task.Status = status })

			counted := f.recordAbnormalEnd(t, "code-reviewer-1", stoppedByHook)
			if counted.Count != 1 || counted.Observed.Owner != SupervisorBlockOwnerReviewer {
				t.Fatalf("counted = %+v, want 1 for the reviewer", counted)
			}
			// The doer waiting for this verdict is not working the task.
			if counted := f.recordAbnormalEnd(t, "coder-1", stoppedByHook); counted.Count != 0 {
				t.Fatalf("the waiting doer was charged: %+v", counted)
			}
		})
	}
}

func TestAbnormalEndWritesAreFencedAndClearable(t *testing.T) {
	f := c6WorkingDoer(t, 1, nil)
	f.recordAbnormalEnd(t, "coder-1", stoppedByHook)
	replaced := models.AgentAuthority{ID: "coder-1", Generation: "replaced"}

	_, err := RecordAbnormalEnd(f.bb, replaced, f.root, "task-1", stoppedByHook)
	requireAuthorityError(t, err, "coder-1")
	requireAuthorityError(t, ClearAbnormalEnd(f.bb, replaced, f.root, "task-1"), "coder-1")
	if end := f.read(t).FindTask("task-1").AbnormalEnd; end == nil || end.Count != 1 {
		t.Fatalf("a replaced registration changed the streak: %+v", end)
	}

	if err := ClearAbnormalEnd(f.bb, c6Authority("coder-1"), f.root, "task-1"); err != nil {
		t.Fatalf("ClearAbnormalEnd: %v", err)
	}
	if end := f.read(t).FindTask("task-1").AbnormalEnd; end != nil {
		t.Fatalf("streak = %+v after a finished session, want none", end)
	}
}
