package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/liza-mas/liza/internal/atomicfile"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/roles"
)

// The provider switch record says since when each reviewer selection runs the
// provider models.yaml names, and what is proven about it. models.yaml stays
// the only selection an agent start reads: the record is what lets a watcher
// see that it changed, whether switch-provider or an editor changed it.
//
// One lock covers every write of the record and switch-provider's write of
// models.yaml. Its holder reads both files inside it. A switch is published in
// three steps (pending, models.yaml, current), so whoever takes the lock after a
// crash can tell from models.yaml whether the switch happened.

// providerSwitchRecordFile names the record in the project directory.
const providerSwitchRecordFile = "reviewer-providers.json"

// providerSwitchLockTimeout bounds a watch tick's wait on the record. Past it
// the tick is skipped. A variable only so tests can shorten it.
var providerSwitchLockTimeout = 2 * time.Second

// switchedEntry is one selection's provider and what is known of it.
type switchedEntry struct {
	CLI   string `json:"cli"`
	Model string `json:"model,omitempty"`
	// Since is when the switch was made; for a baseline, when it was first seen.
	Since time.Time `json:"since"`
	// Baseline marks the entry found when the record was started: nobody is
	// known to have switched to it.
	Baseline bool `json:"baseline,omitempty"`
	// PreflightedAt is when switch-provider's preflight passed; zero when
	// models.yaml was edited without one.
	PreflightedAt time.Time `json:"preflighted_at,omitzero"`
	// ClaimedAt and AnsweredAt are the first proof found that its reviewers
	// claim, and that its sessions start.
	ClaimedAt  time.Time `json:"claimed_at,omitzero"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
	// PreviousCLI and PreviousModel are what the switch replaced.
	PreviousCLI   string `json:"previous_cli,omitempty"`
	PreviousModel string `json:"previous_model,omitempty"`
}

func (e switchedEntry) entry() rolemodels.Entry {
	return rolemodels.Entry{CLI: e.CLI, Model: e.Model}
}

// unproven reports a switch that still leaves a question open.
func (e switchedEntry) unproven() bool {
	return !e.Baseline && e.CLI != "" && (e.ClaimedAt.IsZero() || e.AnsweredAt.IsZero())
}

// pendingSwitch is a switch being published. Since is fixed before models.yaml
// changes, so a claim made on the published file counts even when the switch is
// finalized later, by someone else.
type pendingSwitch struct {
	CLI           string    `json:"cli"`
	Model         string    `json:"model,omitempty"`
	Since         time.Time `json:"since"`
	PreflightedAt time.Time `json:"preflighted_at,omitzero"`
}

// switchedSelection is the record of one reviewer role and list item (0 for a
// single entry).
type switchedSelection struct {
	Role    string         `json:"role"`
	Item    int            `json:"item,omitempty"`
	Current switchedEntry  `json:"current"`
	Pending *pendingSwitch `json:"pending,omitempty"`
}

type providerSwitchRecord struct {
	Selections []switchedSelection `json:"selections"`
}

func providerSwitchRecordPath(projectRoot string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), providerSwitchRecordFile)
}

func readProviderSwitchRecord(projectRoot string) (providerSwitchRecord, error) {
	data, err := os.ReadFile(providerSwitchRecordPath(projectRoot))
	if os.IsNotExist(err) {
		return providerSwitchRecord{}, nil
	}
	if err != nil {
		return providerSwitchRecord{}, err
	}
	var record providerSwitchRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return providerSwitchRecord{}, fmt.Errorf("parse %s: %w", providerSwitchRecordFile, err)
	}
	return record, nil
}

func (r providerSwitchRecord) write(projectRoot string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(providerSwitchRecordPath(projectRoot), append(data, '\n'))
}

func withProviderSwitchLock(projectRoot string, fn func() error) error {
	return filelock.New(providerSwitchRecordPath(projectRoot)).WithTimeout(providerSwitchLockTimeout).WithLockOperation("provider-switch", fn)
}

// reviewerRoles returns the pipeline's reviewer roles, sorted.
func reviewerRoles(pr models.PipelineResolver) []string {
	var names []string
	for _, role := range pr.AllRoleNames() {
		if roleType, err := pr.RoleType(role); err == nil && roleType == roles.RoleTypeReviewer {
			names = append(names, role)
		}
	}
	slices.Sort(names)
	return names
}

// reviewerEntries returns the entries models.yaml gives a reviewer role, and
// whether they are a list. A role it does not cover has the zero Entry.
func reviewerEntries(file rolemodels.File, role string) (entries []rolemodels.Entry, list bool) {
	selection, covered := file.For(role, roles.RoleTypeReviewer)
	if !covered {
		return []rolemodels.Entry{{}}, false
	}
	return selection.Items, selection.List
}

// reconciled returns the record for what models.yaml holds now. fileTime is
// when models.yaml was last written. A role without a record starts at a
// baseline. Otherwise an entry that differs from the recorded one is a switch:
// the pending one when it matches, at the time that one recorded, else an edit
// nobody preflighted.
func (r providerSwitchRecord) reconciled(file rolemodels.File, reviewers []string, fileTime, now time.Time) providerSwitchRecord {
	var next providerSwitchRecord
	for _, role := range reviewers {
		entries, list := reviewerEntries(file, role)
		for i, entry := range entries {
			item := 0
			if list {
				item = i + 1
			}
			next.Selections = append(next.Selections, r.reconciledSelection(role, item, entry, fileTime, now))
		}
	}
	return next
}

func (r providerSwitchRecord) reconciledSelection(role string, item int, entry rolemodels.Entry, fileTime, now time.Time) switchedSelection {
	next := switchedSelection{Role: role, Item: item, Current: switchedEntry{CLI: entry.CLI, Model: entry.Model, Since: now}}
	recorded, known := r.covering(role, item)
	if !known {
		next.Current.Baseline = true
		return next
	}
	previous := recorded.Current
	if previous.entry() == entry {
		next.Current = previous
		return next
	}
	next.Current.PreviousCLI, next.Current.PreviousModel = previous.CLI, previous.Model
	if pending := recorded.Pending; pending != nil && (rolemodels.Entry{CLI: pending.CLI, Model: pending.Model}) == entry {
		next.Current.Since, next.Current.PreflightedAt = pending.Since, pending.PreflightedAt
		return next
	}
	// An edit is dated by the file, so a claim made before this check counts.
	// A file time older than the entry it replaced (a restored copy) is no date.
	if fileTime.After(previous.Since) && fileTime.Before(now) {
		next.Current.Since = fileTime.UTC()
	}
	return next
}

// covering returns the selection that reviews at item until now: the same item,
// or, when the role changed between a single entry and a list or the list grew,
// the one that covered that review slot (its last item covers all later ones).
func (r providerSwitchRecord) covering(role string, item int) (switchedSelection, bool) {
	var last switchedSelection
	found := false
	for _, selection := range r.Selections {
		if selection.Role != role || (found && selection.Item > max(item, 1)) {
			continue
		}
		last, found = selection, true
	}
	return last, found
}

// unchanged reports whether nothing needs writing.
func (r providerSwitchRecord) unchanged(next providerSwitchRecord) bool {
	return slices.EqualFunc(r.Selections, next.Selections, func(a, b switchedSelection) bool {
		return a.Role == b.Role && a.Item == b.Item && a.Pending == nil && b.Pending == nil && a.Current.equal(b.Current)
	})
}

func (e switchedEntry) equal(o switchedEntry) bool {
	return e.CLI == o.CLI && e.Model == o.Model && e.Baseline == o.Baseline && e.Since.Equal(o.Since) &&
		e.PreflightedAt.Equal(o.PreflightedAt) && e.ClaimedAt.Equal(o.ClaimedAt) && e.AnsweredAt.Equal(o.AnsweredAt)
}

// currentSwitchRecord reads models.yaml and the record and reconciles them.
// Only a holder of the lock may write what it returns.
func currentSwitchRecord(projectRoot string, reviewers []string, now time.Time) (record, next providerSwitchRecord, file rolemodels.File, err error) {
	if record, err = readProviderSwitchRecord(projectRoot); err != nil {
		return record, next, file, err
	}
	if file, err = rolemodels.Load(projectRoot); err != nil {
		return record, next, file, err
	}
	fileTime := now
	if info, statErr := os.Stat(paths.New(projectRoot).ModelsPath()); statErr == nil {
		fileTime = info.ModTime()
	}
	return record, record.reconciled(file, reviewers, fileTime, now), file, nil
}
