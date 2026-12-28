package runreport

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"github.com/liza-mas/liza/internal/models"
)

// Reviews is what review found, and when.
type Reviews struct {
	// FirstPass counts tasks whose first verdict was an approval.
	FirstPass Count         `yaml:"first_pass_approval" json:"first_pass_approval"`
	ByRole    []RoleReviews `yaml:"by_role_pair" json:"by_role_pair"`
	Causes    Causes        `yaml:"rejection_causes" json:"rejection_causes"`
	Rounds    Rounds        `yaml:"findings_by_round" json:"findings_by_round"`
	Deep      []DeepRound   `yaml:"deep_review" json:"deep_review"`
}

// RoleReviews is one role pair's share of the review record.
type RoleReviews struct {
	RolePair   string `yaml:"role_pair" json:"role_pair"`
	Reviewed   int    `yaml:"reviewed" json:"reviewed"`
	FirstPass  int    `yaml:"first_pass" json:"first_pass"`
	Rejections int    `yaml:"rejections" json:"rejections"`
}

// Causes counts rejections by the causes recorded in root-cause records. A
// rejection with two causes counts under both, so the counts can exceed the
// classified rejections. The rest are unclassified, not guessed.
type Causes struct {
	ByCause      map[string]int `yaml:"by_cause" json:"by_cause"`
	Classified   int            `yaml:"classified" json:"classified"`
	Unclassified int            `yaml:"unclassified" json:"unclassified"`
	Evidence     `yaml:",inline"`
}

// Rounds counts rejections and their blockers by review round of a task. The
// evidence covers rejections: observed ones had a readable blocker list.
type Rounds struct {
	Rounds   []Round `yaml:"rounds" json:"rounds"`
	Evidence `yaml:",inline"`
}

// Round is one review round. A rejection names where a blocker is, not which
// earlier finding it repeats, so blockers split by whether an earlier round of
// the same task already cited that file.
type Round struct {
	Round        int `yaml:"round" json:"round"`
	Rejections   int `yaml:"rejections" json:"rejections"`
	Unparsed     int `yaml:"unparsed" json:"unparsed"`
	Blockers     int `yaml:"blockers" json:"blockers"`
	AtNewFile    int `yaml:"at_new_file" json:"at_new_file"`
	AtCitedFile  int `yaml:"at_cited_file" json:"at_cited_file"`
	WithoutPlace int `yaml:"without_location" json:"without_location"`
}

// DeepRound is one Deep Review generation's independent assessment.
type DeepRound struct {
	Generation int            `yaml:"generation" json:"generation"`
	Findings   int            `yaml:"findings" json:"findings"`
	New        int            `yaml:"new" json:"new"`
	ByPriority map[string]int `yaml:"by_priority" json:"by_priority"`
}

func (r *reader) reviews() Reviews {
	reviews := Reviews{Causes: Causes{ByCause: map[string]int{}}}
	roles := map[string]*RoleReviews{}
	rounds := map[int]*Round{}
	submitted, reviewed, firstPass, rejections, parsed := 0, 0, 0, 0, 0

	for _, task := range r.ordered {
		role := roles[task.RolePair]
		if role == nil {
			role = &RoleReviews{RolePair: task.RolePair}
			roles[task.RolePair] = role
		}
		cited := map[string]bool{}
		verdicts := 0
		wasSubmitted := false
		for _, entry := range task.history {
			switch entry.Event {
			case models.TaskEventSubmittedForReview:
				wasSubmitted = true
			case models.TaskEventApproved, models.TaskEventRejected:
				verdicts++
				rejected := entry.Event == models.TaskEventRejected
				if verdicts == 1 {
					reviewed++
					role.Reviewed++
					if !rejected {
						firstPass++
						role.FirstPass++
					}
				}
				if !rejected {
					continue
				}
				rejections++
				role.Rejections++
				round := rounds[verdicts]
				if round == nil {
					round = &Round{Round: verdicts}
					rounds[verdicts] = round
				}
				if round.read(entry.Reason, cited) {
					parsed++
				}
			}
		}
		if wasSubmitted {
			submitted++
		}
		if record := task.RejectionRCA; record != nil {
			for _, contribution := range record.Contributions {
				reviews.Causes.Classified++
				for _, cause := range contribution.Categories {
					reviews.Causes.ByCause[string(cause)]++
				}
			}
		}
	}

	reviews.FirstPass = countOf(firstPass, reviewed, computed(sourceHistory, reviewed, submitted))
	reviews.ByRole = sortedValues(roles, func(a, b RoleReviews) int { return cmp.Compare(a.RolePair, b.RolePair) })
	reviews.ByRole = slices.DeleteFunc(reviews.ByRole, func(role RoleReviews) bool { return role.Reviewed == 0 })
	reviews.Causes.Unclassified = max(rejections-reviews.Causes.Classified, 0)
	reviews.Causes.Evidence = computed("rejection root-cause records", reviews.Causes.Classified, rejections)
	reviews.Rounds = Rounds{
		Rounds:   sortedValues(rounds, func(a, b Round) int { return a.Round - b.Round }),
		Evidence: computed(sourceHistory, parsed, rejections),
	}
	reviews.Deep = r.deepRounds()
	return reviews
}

func sortedValues[K comparable, V any](values map[K]*V, order func(a, b V) int) []V {
	out := make([]V, 0, len(values))
	for value := range maps.Values(values) {
		out = append(out, *value)
	}
	slices.SortFunc(out, order)
	return out
}

var (
	blockerCount = regexp.MustCompile(`(?m)^\s*Blockers:\s*(\d+)\s*$`)
	blockerItem  = regexp.MustCompile(`(?m)^\s*- \[blocker\]\s*(.*)$`)
	// blockerPlace is the first file an item cites, as path:line or
	// path#heading. Lines and headings move between rounds, so only the path
	// identifies the place.
	blockerPlace = regexp.MustCompile(`([\w./@-]+\.[A-Za-z]\w{0,5})(?::\d|#)`)
	// samePlace is a reviewer's reference to the previous item's file.
	samePlace = regexp.MustCompile(`^(?i:same (?:file|plan|spec|doc|document)\b|:\d)`)
)

// read adds one rejection. It reports whether the declared blocker count
// matches the items, which is what makes the text readable as a list.
func (round *Round) read(reason *string, cited map[string]bool) bool {
	round.Rejections++
	if reason == nil {
		round.Unparsed++
		return false
	}
	declared := blockerCount.FindStringSubmatch(*reason)
	items := blockerItem.FindAllStringSubmatch(*reason, -1)
	if declared == nil || declared[1] != strconv.Itoa(len(items)) {
		round.Unparsed++
		return false
	}
	round.Blockers += len(items)
	here := map[string]bool{}
	previous := ""
	for _, item := range items {
		place := ""
		if match := blockerPlace.FindStringSubmatch(item[1]); match != nil {
			place = match[1]
		} else if samePlace.MatchString(item[1]) {
			place = previous
		}
		switch {
		case place == "":
			round.WithoutPlace++
		case cited[place]:
			round.AtCitedFile++
		default:
			round.AtNewFile++
			here[place] = true
		}
		previous = place
	}
	maps.Copy(cited, here)
	return true
}

func (r *reader) deepRounds() []DeepRound {
	lifecycle := r.state.Goal.Integration
	if lifecycle == nil {
		return nil
	}
	var out []DeepRound
	seen := map[string]bool{}
	for _, generation := range lifecycle.DeepReviews {
		round := DeepRound{Generation: generation.Generation, ByPriority: map[string]int{}}
		found := map[string]bool{}
		for _, assessment := range lifecycle.DeepAssessments {
			if assessment.TaskID != generation.AnalysisTaskID {
				continue
			}
			for _, finding := range assessment.Findings {
				if found[finding.ID] {
					continue
				}
				found[finding.ID] = true
				round.Findings++
				round.ByPriority[finding.Priority]++
				if !seen[finding.ID] {
					round.New++
				}
			}
		}
		maps.Copy(seen, found)
		out = append(out, round)
	}
	return out
}

// Checkpoints keeps two measures apart. Lapses are derived: submissions with
// no checkpoint since their doer's last claim. Violations are writes made
// before the checkpoint, which no record shows and only an observer attests.
type Checkpoints struct {
	Lapses     Count `yaml:"submissions_without_checkpoint" json:"submissions_without_checkpoint"`
	Violations Count `yaml:"writes_before_checkpoint" json:"writes_before_checkpoint"`
}

func (r *reader) checkpoints() Checkpoints {
	lapses, submissions := 0, 0
	for _, task := range r.ordered {
		checkpointed := false
		queued := false
		for _, entry := range task.history {
			switch entry.Event {
			case models.TaskEventClaimed:
				// A claim on submitted work is the reviewer's.
				if !queued {
					checkpointed = false
				}
			case models.TaskEventClaimedForIntegrationFix, models.TaskEventReclaimedAfterRejection, models.TaskEventReassignedAfterRejection:
				checkpointed, queued = false, false
			case models.TaskEventPreExecutionCheckpoint:
				checkpointed = true
			case models.TaskEventSubmittedForReview:
				submissions++
				queued = true
				if !checkpointed {
					lapses++
				}
			case models.TaskEventRejected, models.TaskEventIntegrationFailed, models.TaskEventBlocked,
				models.TaskEventUnblocked, models.TaskEventNewAttempt, models.TaskEventRecoveredFresh:
				queued = false
			}
		}
	}
	return Checkpoints{
		Lapses:     countOf(lapses, submissions, computed(sourceHistory, submissions, submissions)),
		Violations: r.attested(MeasureCheckpointOrder, false),
	}
}
