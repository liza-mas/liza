package commands

import (
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/models"
)

// An orchestrator assessment is a record about the task, not a moment at which
// it became ready, so it must not cost the task its place in the pool order.
func TestTaskReadySinceIgnoresAssessment(t *testing.T) {
	t.Parallel()
	ready := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	task := &models.Task{ID: "task-1", History: []models.TaskHistoryEntry{
		{Time: ready, Event: models.TaskEventUnblocked},
		{Time: ready.Add(time.Hour), Event: models.TaskEventOrchestratorAssessment},
	}}
	if got := taskReadySince(&models.State{}, task); !got.Equal(ready) {
		t.Errorf("taskReadySince = %s, want the unblock at %s", got, ready)
	}
}
