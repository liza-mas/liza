package ops

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/git"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/shellwrite"
)

// SessionLaunchIDEnvSuffix names the variable that identifies one launch of a
// provider. It is random, and grants nothing.
const SessionLaunchIDEnvSuffix = "SESSION_LAUNCH_ID"

// directCheckRecord is one check a session was about to run. The pre-tool hook
// writes it, so it says what was attempted and on which files, never that the
// check ran or what it returned (ADR-0271).
type directCheckRecord struct {
	Launch string    `json:"launch"`
	Agent  string    `json:"agent"`
	Time   time.Time `json:"time"`
	// Command is masked for display; the digest is of the exact text.
	Command       string `json:"command"`
	CommandSHA256 string `json:"command_sha256"`
	// Checkout is the task whose worktree Directory is in, empty for the main
	// checkout.
	Checkout  string `json:"checkout,omitempty"`
	Directory string `json:"directory,omitempty"`
	// Refused marks a check the gate stopped because of its checkout.
	Refused bool `json:"refused,omitempty"`
	// Doubt says why the check cannot be tied to Content, if it cannot.
	Doubt   string             `json:"doubt,omitempty"`
	Content git.WorkingContent `json:"content"`
}

const (
	doubtDirectory = "the checkout it works in is uncertain"
	doubtPlacement = "it was not the first action of its command, so it may not have run, or have run on files changed before it"
	doubtWrites    = "its own command line writes to that checkout, so it may have run on other files"
	doubtContent   = "the files it would run on could not be identified"
)

// directCheckPathLimit bounds the uncommitted paths hashed for one attempt.
const directCheckPathLimit = 500

// record stores a command's checks before the gate decides. A refused command
// runs nothing, so only the checks that caused it are kept. A record that cannot
// be written is lost: it must not hold the tool call.
func (attempt DirectCheckAttempt) record(root, taskID string, checks []directCheck) {
	if attempt.LaunchID == "" {
		return
	}
	refused := slices.ContainsFunc(checks, func(check directCheck) bool { return check.wrong(taskID) })
	var lines []byte
	for _, check := range checks {
		if check.wrong(taskID) != refused || (check.dirKnown && !check.place.inside) {
			continue
		}
		entry := directCheckRecord{
			Launch: attempt.LaunchID, Agent: attempt.Authority.ID, Time: time.Now().UTC(),
			Command: attempt.masked(check.call), CommandSHA256: exactCheckDigest(check), Refused: refused,
		}
		switch {
		case !check.dirKnown:
			entry.Doubt = doubtDirectory
		default:
			entry.Checkout, entry.Directory = check.place.taskID, check.place.rel
			content, err := git.New(root).WorkingContent(check.place.path, directCheckPathLimit)
			entry.Content = content
			if refused {
				entry.Content = git.WorkingContent{Head: content.Head}
			} else if err != nil {
				entry.Doubt = doubtContent
			} else if !check.call.First {
				entry.Doubt = doubtPlacement
			} else if check.writesItsCheckout(root) {
				entry.Doubt = doubtWrites
			}
		}
		line, err := json.Marshal(entry)
		if err != nil {
			return
		}
		lines = append(append(lines, line...), '\n')
	}
	if len(lines) > 0 {
		_ = appendDirectChecks(directChecksPath(root, taskID), lines)
	}
}

// writesItsCheckout reports a write of the command line, such as a redirection,
// that may change the files the check runs on after they were identified.
func (c directCheck) writesItsCheckout(root string) bool {
	return c.call.WritesUnknown || slices.ContainsFunc(c.call.Writes, func(write shellwrite.Write) bool {
		return placeOf(root, write.Path).sameCheckout(c.place)
	})
}

// exactCheckDigest identifies the check beyond what masking keeps. Words that
// come from a variable or a substitution count with their value.
func exactCheckDigest(check directCheck) string {
	exact := check.call.Text
	if strings.ContainsAny(exact, "$`") {
		exact += "\n" + strings.Join(check.call.Args, "\x00")
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(exact)))
}

func directChecksPath(root, taskID string) string {
	return filepath.Join(paths.New(root).DirectChecksDir(), taskID+".jsonl")
}

// appendDirectChecks adds whole lines in one write, so two sessions of a task
// do not mix theirs.
func appendDirectChecks(path string, lines []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(lines)
	return errors.Join(err, file.Close())
}

// DirectCheckLabel says what an attempted check can be taken for, compared with
// one commit.
type DirectCheckLabel string

const (
	DirectCheckWrongCheckout DirectCheckLabel = "wrong_checkout"
	DirectCheckStale         DirectCheckLabel = "stale"
	DirectCheckUnverified    DirectCheckLabel = "unverified"
	// DirectCheckMatches is an attempt on exactly the commit's files. It does
	// not say that the check ran.
	DirectCheckMatches DirectCheckLabel = "matches"
)

// ExcludedCheck is a check whose result does not describe the commit. Attempts
// that differ in nothing but their time are one entry.
type ExcludedCheck struct {
	Label   DirectCheckLabel `json:"label"`
	Command string           `json:"command"`
	// CommandDigest tells apart commands that show the same text.
	CommandDigest string    `json:"command_digest,omitempty"`
	Directory     string    `json:"directory"`
	Reason        string    `json:"reason"`
	Checked       string    `json:"checked,omitempty"`
	Attempts      int       `json:"attempts"`
	Latest        time.Time `json:"latest"`
	// AlsoOnCommit reports another attempt at the same command, on the commit.
	AlsoOnCommit bool `json:"also_attempted_on_commit,omitempty"`
}

// DirectCheckReport compares the checks a session attempted itself with a
// commit. It informs; no gate reads it.
type DirectCheckReport struct {
	Commit string                   `json:"commit"`
	Counts map[DirectCheckLabel]int `json:"counts"`
	// Excluded lists every check that does not describe the commit, latest first.
	Excluded []ExcludedCheck `json:"excluded,omitempty"`
	// Problem says why the list may be incomplete.
	Problem string `json:"problem,omitempty"`
}

// sessionDirectChecks reports on the checks this process's session attempted for
// the task, or nil when it recorded none.
func sessionDirectChecks(projectRoot, taskID, agentID, commit string) *DirectCheckReport {
	launch := brand.LookupEnv(os.Getenv, SessionLaunchIDEnvSuffix).Value
	if launch == "" || commit == "" {
		return nil
	}
	records, problem := readDirectChecks(directChecksPath(projectRoot, taskID), launch, agentID)
	if len(records) == 0 && problem == "" {
		return nil
	}
	report := &DirectCheckReport{Commit: commit, Counts: map[DirectCheckLabel]int{}, Problem: problem}
	comparison := git.New(projectRoot).CompareContentWith(commit)
	onCommit := map[string]bool{}           // selections also attempted on the commit
	digests := map[string]map[string]bool{} // displayed command to the exact ones it stands for
	var excluded []ExcludedCheck
	entries := map[string]int{}
	selections := map[int]string{}
	for _, record := range records {
		if digests[record.Command] == nil {
			digests[record.Command] = map[string]bool{}
		}
		digests[record.Command][record.CommandSHA256] = true
		label, reason := record.label(comparison)
		report.Counts[label]++
		selection := record.CommandSHA256 + record.Directory
		if label == DirectCheckMatches {
			onCommit[selection] = true
			continue
		}
		key := strings.Join([]string{selection, record.where(), string(label), reason, record.Content.Identity()}, "\x00")
		at, seen := entries[key]
		if !seen {
			at = len(excluded)
			entries[key], selections[at] = at, selection
			excluded = append(excluded, ExcludedCheck{Label: label, Command: record.Command, CommandDigest: record.CommandSHA256[:min(commandDigestLength, len(record.CommandSHA256))],
				Directory: record.where(), Reason: reason, Checked: record.checked()})
		}
		excluded[at].Attempts++
		excluded[at].Latest = record.Time
	}
	for at := range excluded {
		excluded[at].AlsoOnCommit = onCommit[selections[at]]
		if len(digests[excluded[at].Command]) == 1 {
			excluded[at].CommandDigest = ""
		}
	}
	slices.SortStableFunc(excluded, func(a, b ExcludedCheck) int { return b.Latest.Compare(a.Latest) })
	report.Excluded = excluded
	return report
}

// commandDigestLength is enough to tell a task's commands apart.
const commandDigestLength = 12

// readDirectChecks returns the attempts of one launch and agent, in the order
// they were made, and what kept it from reading all of them.
func readDirectChecks(path, launch, agentID string) (records []directCheckRecord, problem string) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		return nil, "the record of direct checks cannot be read"
	}
	unreadable := 0
	for line := range strings.Lines(string(data)) {
		var record directCheckRecord
		if json.Unmarshal([]byte(line), &record) != nil {
			unreadable++
			continue
		}
		if record.Launch == launch && record.Agent == agentID {
			records = append(records, record)
		}
	}
	if unreadable > 0 {
		problem = fmt.Sprintf("%d entries of the record of direct checks cannot be read", unreadable)
	}
	return records, problem
}

// label compares an attempt with the commit. What makes it impossible to tie it
// to any files comes before how those files differ.
func (r directCheckRecord) label(comparison *git.ContentComparison) (DirectCheckLabel, string) {
	switch {
	case r.Refused:
		return DirectCheckWrongCheckout, "refused before it ran, in another checkout than the task's worktree"
	case r.Doubt != "":
		return DirectCheckUnverified, r.Doubt
	}
	difference, err := comparison.Difference(r.Content)
	switch {
	case err != nil:
		return DirectCheckUnverified, "its files can no longer be compared with the commit"
	case len(difference.Other) > 0:
		return DirectCheckStale, "other content than the commit's in " + namedPaths(difference.Other)
	case len(difference.Extra) > 0:
		return DirectCheckUnverified, "untracked files the commit does not hold: " + namedPaths(difference.Extra)
	}
	return DirectCheckMatches, ""
}

// namedPathsLimit bounds the paths a reason names.
const namedPathsLimit = 3

func namedPaths(paths []string) string {
	named := strings.Join(paths[:min(namedPathsLimit, len(paths))], ", ")
	if more := len(paths) - namedPathsLimit; more > 0 {
		named += fmt.Sprintf(" and %d more", more)
	}
	return named
}

// where names the directory the check works in.
func (r directCheckRecord) where() string {
	switch {
	case r.Directory == "":
		return "unknown"
	case r.Checkout == "":
		return "main checkout: " + r.Directory
	case r.Refused:
		return "worktree of " + r.Checkout + ": " + r.Directory
	}
	return r.Directory
}

func (r directCheckRecord) checked() string {
	if r.Content.Head == "" {
		return ""
	}
	return r.Content.String()
}

func (c ExcludedCheck) String() string {
	command := c.Command
	if c.CommandDigest != "" {
		command += " [" + c.CommandDigest + "]"
	}
	line := fmt.Sprintf("%s: `%s` in %s: %s", c.Label, command, c.Directory, c.Reason)
	if c.Checked != "" {
		line += "; files of " + c.Checked
	}
	if c.Attempts > 1 {
		line += fmt.Sprintf("; %d attempts, the latest", c.Attempts)
	} else {
		line += "; attempted"
	}
	line += " " + c.Latest.Format(time.RFC3339)
	if c.AlsoOnCommit {
		line += "; also attempted on this commit, but the engine did not see whether it ran"
	}
	return line
}

// Lines presents the report to a person: nothing when no check is excluded.
func (r *DirectCheckReport) Lines() []string {
	if r == nil || (len(r.Excluded) == 0 && r.Problem == "") {
		return nil
	}
	total := 0
	for _, count := range r.Counts {
		total += count
	}
	lines := []string{fmt.Sprintf("%d of the %d checks you started yourself do not describe commit %s. Do not rely on their results:", total-r.Counts[DirectCheckMatches], total, r.Commit)}
	for _, check := range r.Excluded {
		lines = append(lines, check.String())
	}
	if r.Problem != "" {
		lines = append(lines, r.Problem)
	}
	return lines
}

const (
	// directChecksExtraKey is the history Extra key of a verdict's report.
	directChecksExtraKey = "direct_checks"
	// The history keeps the latest exclusions only, and bounds each.
	directCheckHistoryLines = 10
	directCheckHistoryBytes = 300
)

// history is the report as a history entry keeps it.
func (r *DirectCheckReport) history() map[string]any {
	counts := map[string]any{}
	for label, count := range r.Counts {
		counts[string(label)] = count
	}
	kept := map[string]any{"counts": counts}
	if shown := r.Excluded[:min(directCheckHistoryLines, len(r.Excluded))]; len(shown) > 0 {
		lines := make([]string, len(shown))
		for i, check := range shown {
			lines[i] = boundedString(check.String(), directCheckHistoryBytes)
		}
		kept["excluded"] = lines
	}
	if omitted := len(r.Excluded) - directCheckHistoryLines; omitted > 0 {
		kept["excluded_omitted"] = omitted
	}
	if r.Problem != "" {
		kept["problem"] = r.Problem
	}
	return kept
}
