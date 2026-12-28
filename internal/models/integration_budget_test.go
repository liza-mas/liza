package models

import (
	"strings"
	"testing"
	"time"
)

func TestIntegrationBudgetViolations(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 12, 28, 9, 0, 0, 7, time.UTC)
	change := func(number, from, to int) IntegrationBudgetChange {
		return IntegrationBudgetChange{Time: created.Add(time.Hour), RunID: "goal-1", RunCreated: created, Budget: IntegrationBudgetRepairRounds,
			Number: number, From: from, To: to, Actor: "operator", Approver: "Ada Owner", Reason: "one more"}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*State)
		want   string
	}{
		{name: "two chained changes", mutate: func(*State) {}},
		{name: "other budget is separate", mutate: func(s *State) {
			other := change(1, 3, 5)
			other.Budget = IntegrationBudgetIntegrationRechecks
			s.IntegrationBudgetChanges = append(s.IntegrationBudgetChanges, other)
			s.Config.DeepReview.IntegrationRecheckLimit = 5
		}},
		{name: "hand-edited value", mutate: func(s *State) { s.Config.DeepReview.RepairRoundLimit = 9 }, want: "is 9 but its last approved change set 4"},
		{name: "gap in numbers", mutate: func(s *State) { s.IntegrationBudgetChanges[1].Number = 3 }, want: "does not follow change 1"},
		{name: "broken chain", mutate: func(s *State) { s.IntegrationBudgetChanges[1].From = 2 }, want: "from 2 does not follow change 1"},
		{name: "other run id", mutate: func(s *State) { s.IntegrationBudgetChanges[1].RunID = "goal-2" }, want: "another run"},
		{name: "same id, other creation", mutate: func(s *State) { s.IntegrationBudgetChanges[1].RunCreated = created.Add(1) }, want: "another run"},
		{name: "no approver", mutate: func(s *State) { s.IntegrationBudgetChanges[1].Approver = " " }, want: "approver"},
		{name: "unknown budget", mutate: func(s *State) { s.IntegrationBudgetChanges[1].Budget = "tokens" }, want: "unknown budget"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := &State{
				Goal:                     Goal{ID: "goal-1", Created: created},
				Config:                   Config{DeepReview: &DeepReviewConfig{RepairRoundLimit: 4}},
				IntegrationBudgetChanges: []IntegrationBudgetChange{change(1, 2, 3), change(2, 3, 4)},
			}
			tc.mutate(state)

			violations := IntegrationBudgetViolations(state)

			if tc.want == "" {
				if len(violations) != 0 {
					t.Fatalf("violations = %v, want none", violations)
				}
				return
			}
			if len(violations) == 0 || !strings.Contains(violations[0].Error(), tc.want) {
				t.Fatalf("violations = %v, want %q", violations, tc.want)
			}
		})
	}
}
