package providersignal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/liza-mas/liza/internal/atomicfile"
	"github.com/liza-mas/liza/internal/paths"
)

// Shared crashes (#185, ADR-0263). When sessions of several agents on one
// provider fail the same way and no classifier recognises the failure, the
// provider is blocked through its quota signal file, with a cause line: every
// gate, the expiry and the coordinated recovery probe (#114) then apply as
// they do to an exhausted quota. The block states what was observed; the cause
// of the failure is not known.
//
// Evidence, block and lift are decided under the provider's lifecycle lock.
// None of them carries provider text, which may hold a secret or a user's
// path: a failure is named by an identifier.
const (
	crashEvidencePrefix = "provider-crashes-"

	// sharedCrashWindow is how far back crashes are correlated. Two supervisors
	// at their longest crash backoff (5 minutes) still meet in it.
	sharedCrashWindow = 15 * time.Minute
	// A block takes this many crashes, by this many agents, on this many work
	// items: one crash-looping supervisor or one bad task never makes one.
	sharedCrashMinCrashes = 3
	sharedCrashMinAgents  = 2
	sharedCrashMinWork    = 2
	// sharedCrashEvidenceCap bounds the evidence file.
	sharedCrashEvidenceCap = 64
	// sharedCrashNamesShown bounds the agent and task names a block lists.
	sharedCrashNamesShown = 5

	// The first hold is the shortest quota block. Each probe that fails the
	// same way doubles it, up to the block of a quota without announced reset.
	sharedCrashFirstHold = quotaMinBlock
	sharedCrashMaxHold   = quotaFallbackBlock

	failureIDLength = 12
	failureIDMasked = "#"

	recordKeyCause    = "cause"
	recordKeyFailure  = "failure"
	recordKeyRenewals = "renewals"

	// causeSharedCrashes is the cause of a shared-crash block; a quota block
	// has no cause line.
	causeSharedCrashes = "shared-crashes"
)

// SessionCrash is a provider session that failed by itself, as its backend
// reported it: not ended by a deadline, watchdog or cancellation, and not
// recognised by any classifier.
type SessionCrash struct {
	AgentID  string
	TaskID   string // empty for a session without a task
	ExitCode int
	// Diagnostic is the failure's last line. It identifies the failure and is
	// never stored or shown.
	Diagnostic string
	EndedAt    time.Time
}

// LastDiagnostic is the last provider diagnostic of a session's output, or
// empty when it printed none.
func LastDiagnostic(output string) string {
	for _, line := range slices.Backward(DiagnosticLines(output)) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// failureID names a failure by its exit code and diagnostic. Words holding a
// digit (request IDs, times, task IDs, paths of a worktree) differ between two
// occurrences of one failure and are left out.
func failureID(exitCode int, diagnostic string) string {
	words := strings.Fields(strings.ToLower(diagnostic))
	for i, word := range words {
		if strings.ContainsFunc(word, unicode.IsDigit) {
			words[i] = failureIDMasked
		}
	}
	sum := sha256.Sum256([]byte(strconv.Itoa(exitCode) + "\x00" + strings.Join(words, " ")))
	return hex.EncodeToString(sum[:])[:failureIDLength]
}

type crashEntry struct {
	Agent    string    `json:"agent"`
	Task     string    `json:"task,omitempty"`
	ExitCode int       `json:"exit_code"`
	Failure  string    `json:"failure"`
	At       time.Time `json:"at"`
}

// work is what the crashed session worked on: a session without a task is its
// agent's own work.
func (e crashEntry) work() string {
	if e.Task == "" {
		return "agent:" + e.Agent
	}
	return "task:" + e.Task
}

type crashEvidence struct {
	Provider string       `json:"provider"`
	Crashes  []crashEntry `json:"crashes"`
}

// CrashEvidencePath returns the path of a provider's crash evidence.
func CrashEvidencePath(projectRoot, provider string) string {
	return filepath.Join(paths.New(projectRoot).LizaDir(), crashEvidencePrefix+canonicalQuotaProvider(provider)+".json")
}

// readCrashEvidence returns the crashes recorded for provider. Evidence that
// cannot be parsed is dropped: it delays a block by a few crashes at most.
func readCrashEvidence(projectRoot, provider string) ([]crashEntry, error) {
	data, err := os.ReadFile(CrashEvidencePath(projectRoot, provider))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var evidence crashEvidence
	if json.Unmarshal(data, &evidence) != nil {
		return nil, nil
	}
	return evidence.Crashes, nil
}

func writeCrashEvidence(projectRoot, provider string, crashes []crashEntry) error {
	path := CrashEvidencePath(projectRoot, provider)
	if len(crashes) == 0 {
		return removeIfExists(path)
	}
	data, err := json.MarshalIndent(crashEvidence{Provider: canonicalQuotaProvider(provider), Crashes: crashes}, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'))
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// RecordSessionCrash records a crash on provider and blocks the provider once
// its crashes are shared. It reports whether the crash is a shared one, which
// is charged to no task: it raised or renewed the block, or ended under it.
// A block that still holds is never replaced. A recovery probe that failed the
// way the block's sessions did renews it for a longer hold and frees the probe;
// any other probe is left to ResolveQuotaProbe.
func RecordSessionCrash(projectRoot, provider string, crash SessionCrash) (shared bool, err error) {
	err = withQuotaLifecycleLock(projectRoot, provider, func() error {
		now := time.Now().UTC()
		failure := failureID(crash.ExitCode, crash.Diagnostic)
		signal := readQuotaSignalSnapshot(projectRoot, provider, now)
		if signal.blocking {
			shared = signal.sharedCrashes()
			return nil
		}
		if signal.sharedCrashes() && signal.fields[recordKeyFailure] == failure {
			shared = true
			return renewSharedCrashBlock(projectRoot, provider, signal, crash, now)
		}
		crashes, err := readCrashEvidence(projectRoot, provider)
		if err != nil {
			return err
		}
		crashes = slices.DeleteFunc(crashes, func(e crashEntry) bool { return e.At.Before(now.Add(-sharedCrashWindow)) })
		crashes = append(crashes, crashEntry{Agent: crash.AgentID, Task: crash.TaskID, ExitCode: crash.ExitCode, Failure: failure, At: crash.EndedAt.UTC()})
		crashes = crashes[max(0, len(crashes)-sharedCrashEvidenceCap):]
		alike := slices.DeleteFunc(slices.Clone(crashes), func(e crashEntry) bool { return e.Failure != failure })
		if !crashesAreShared(alike) {
			return writeCrashEvidence(projectRoot, provider, crashes)
		}
		shared, err = raiseSharedCrashBlock(projectRoot, provider, alike, crash, now)
		if shared {
			crashes = nil // they are in the block now
		}
		return errors.Join(err, writeCrashEvidence(projectRoot, provider, crashes))
	})
	return shared, err
}

func crashesAreShared(alike []crashEntry) bool {
	agents, work := map[string]bool{}, map[string]bool{}
	for _, e := range alike {
		agents[e.Agent], work[e.work()] = true, true
	}
	return len(alike) >= sharedCrashMinCrashes && len(agents) >= sharedCrashMinAgents && len(work) >= sharedCrashMinWork
}

// raiseSharedCrashBlock writes the block before it drops a spawn reservation,
// and leaves another agent's running probe, as a quota raise does. The provider
// is blocked once the signal is written, whether or not the alert could be.
func raiseSharedCrashBlock(projectRoot, provider string, alike []crashEntry, last SessionCrash, now time.Time) (raised bool, err error) {
	observed := describeSharedCrashes(alike, last)
	expires := now.Add(sharedCrashFirstHold)
	if err := writeSharedCrashSignal(projectRoot, provider, alike[0].Failure, observed, 0, now, expires); err != nil {
		return false, err
	}
	var leaseErr error
	if data, err := os.ReadFile(QuotaProbePath(projectRoot, provider)); err == nil {
		if lease, parsed := parseQuotaLease(data); parsed && (lease.Kind == quotaLeaseReservation || lease.holds(last.AgentID)) {
			leaseErr = removeQuotaLease(projectRoot, provider)
		}
	}
	return true, errors.Join(leaseErr, LogAlert(projectRoot, alertLevel, alertCategorySharedCrashes,
		fmt.Sprintf("%s: %s. New claims and starts on it wait until %s; then one session probes it: an answer lifts the block, the same failure renews it for up to %s. Delete %s to lift it now",
			canonicalQuotaProvider(provider), observed, expires.Format(time.RFC3339), sharedCrashMaxHold, QuotaSignalFile(provider))))
}

// renewSharedCrashBlock holds the provider longer after its probe failed the
// same way. A session that was already running when the block was raised holds
// no probe and renews nothing. A renewal is recorded, not alerted.
func renewSharedCrashBlock(projectRoot, provider string, signal quotaSignalSnapshot, crash SessionCrash, now time.Time) error {
	data, err := os.ReadFile(QuotaProbePath(projectRoot, provider))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if lease, parsed := parseQuotaLease(data); !parsed || !lease.holds(crash.AgentID) {
		return nil
	}
	hold := sharedCrashFirstHold
	if detected, err := time.Parse(time.RFC3339, signal.detected); err == nil {
		hold = min(max(2*signal.expires.Sub(detected), sharedCrashFirstHold), sharedCrashMaxHold)
	}
	renewals, _ := strconv.Atoi(signal.fields[recordKeyRenewals]) // absent reads as 0
	if err := writeSharedCrashSignal(projectRoot, provider, signal.fields[recordKeyFailure], signal.fields[recordKeyMessage], renewals+1, now, now.Add(hold)); err != nil {
		return err
	}
	return removeQuotaLease(projectRoot, provider)
}

func writeSharedCrashSignal(projectRoot, provider, failure, observed string, renewals int, detected, expires time.Time) error {
	return atomicfile.Write(QuotaSignalPath(projectRoot, provider), []byte(
		recordLine(recordKeyProvider, canonicalQuotaProvider(provider))+
			recordLine(recordKeyCause, causeSharedCrashes)+
			recordLine(recordKeyDetected, detected.Format(time.RFC3339))+
			recordLine(recordKeyMessage, observed)+
			recordLine(recordKeyFailure, failure)+
			recordLine(recordKeyRenewals, strconv.Itoa(renewals))+
			recordLine(recordKeyResetsAt, resetsAtUnannounced)+
			recordLine(recordKeyExpires, expires.Format(time.RFC3339))))
}

// describeSharedCrashes states the observation behind a block, without naming a
// cause or quoting the provider.
func describeSharedCrashes(alike []crashEntry, last SessionCrash) string {
	var agents, tasks []string
	first, latest := alike[0].At, alike[0].At
	for _, e := range alike {
		if !slices.Contains(agents, e.Agent) {
			agents = append(agents, e.Agent)
		}
		if e.Task != "" && !slices.Contains(tasks, e.Task) {
			tasks = append(tasks, e.Task)
		}
		if e.At.Before(first) {
			first = e.At
		}
		if e.At.After(latest) {
			latest = e.At
		}
	}
	work := "no task"
	if len(tasks) > 0 {
		work = boundedNames(tasks)
	}
	diagnostic, shownIn := "the same last diagnostic line", "these agents' logs in %s show it"
	if last.Diagnostic == "" {
		diagnostic, shownIn = "no diagnostic captured", "see these agents' logs in %s, or the terminal of an interactive agent"
	}
	return fmt.Sprintf("%d sessions of %s on %s failed alike (exit %d, %s, failure id %s) between %s and %s, and none was answered in between; no classifier recognises the failure, so its cause is not known (%s)",
		len(alike), boundedNames(agents), work, last.ExitCode, diagnostic, alike[0].Failure,
		first.Format(time.RFC3339), latest.Format(time.RFC3339), fmt.Sprintf(shownIn, filepath.Join(paths.ProjectDirName(), paths.AgentOutputsDirName)))
}

func boundedNames(names []string) string {
	if len(names) <= sharedCrashNamesShown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:sharedCrashNamesShown], ", "), len(names)-sharedCrashNamesShown)
}

// RecordSessionAnswer records that provider answered a session of agentID that
// ended at endedAt. The answer forgets the crashes before it, and lifts a
// shared-crash block detected before it, whoever holds its probe: it is the
// proof a probe would look for. The block's time has one-second resolution, and
// a tie does not lift, so an answer that ended before a renewal never undoes it.
// A quota block is left to its own probe.
func RecordSessionAnswer(projectRoot, provider, agentID string, endedAt time.Time) error {
	if _, err := os.Stat(CrashEvidencePath(projectRoot, provider)); os.IsNotExist(err) &&
		!readQuotaSignalSnapshot(projectRoot, provider, time.Now()).sharedCrashes() {
		return nil
	}
	return withQuotaLifecycleLock(projectRoot, provider, func() error {
		crashes, err := readCrashEvidence(projectRoot, provider)
		if err != nil {
			return err
		}
		if kept := slices.DeleteFunc(slices.Clone(crashes), func(e crashEntry) bool { return !e.At.After(endedAt) }); len(kept) != len(crashes) || len(crashes) == 0 {
			if err := writeCrashEvidence(projectRoot, provider, kept); err != nil {
				return err
			}
		}
		signal := readQuotaSignalSnapshot(projectRoot, provider, time.Now())
		if !signal.sharedCrashes() {
			return nil
		}
		if detected, err := time.Parse(time.RFC3339, signal.detected); err == nil && !endedAt.Truncate(time.Second).After(detected) {
			return nil
		}
		if err := removeIfExists(QuotaSignalPath(projectRoot, provider)); err != nil {
			return fmt.Errorf("lift shared-crash block: %w", err)
		}
		return errors.Join(removeQuotaLease(projectRoot, provider),
			LogAlert(projectRoot, alertLevel, alertCategorySharedCrashesLifted,
				fmt.Sprintf("%s: a session of %s was answered; the shared-crash block detected at %s (failure id %s, renewed %s time(s)) is lifted and starts are allowed",
					canonicalQuotaProvider(provider), agentID, signal.detectedText(), signal.fields[recordKeyFailure], signal.fields[recordKeyRenewals])))
	})
}

// SharedCrashBlock returns the observation behind provider's block, and whether
// that block was raised by shared crashes rather than by an exhausted quota.
func SharedCrashBlock(projectRoot, provider string) (observed string, ok bool) {
	signal := readQuotaSignalSnapshot(projectRoot, provider, time.Now())
	if !signal.sharedCrashes() {
		return "", false
	}
	return signal.fields[recordKeyMessage], true
}
