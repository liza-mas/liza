package models

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// RejectionRCASchemaVersion is the only accepted version of both rejection-RCA
// request payloads, and the version a new gate seeds.
const RejectionRCASchemaVersion = 2

// RejectionRCASchemaVersionWithoutCommitments is the version records stored
// before commitments existed carry. Such a record stays valid state, but no
// request may use it (ADR-0261).
const RejectionRCASchemaVersionWithoutCommitments = 1

// RejectionCause classifies why a rejection happened. The set is open on read:
// unrecognized values are stored verbatim and reported under "unknown" by
// telemetry; they are never silently dropped.
type RejectionCause string

// Rejection cause vocabulary.
const (
	RejectionCauseProductDefect     RejectionCause = "product_defect"
	RejectionCauseCapabilityFailure RejectionCause = "capability_failure"
	RejectionCauseLifecycleRetry    RejectionCause = "lifecycle_retry"
	RejectionCauseUnknown           RejectionCause = "unknown"
)

// IsKnownRejectionCause reports whether a cause is one this vocabulary names.
func IsKnownRejectionCause(cause RejectionCause) bool {
	switch cause {
	case RejectionCauseProductDefect, RejectionCauseCapabilityFailure,
		RejectionCauseLifecycleRetry, RejectionCauseUnknown:
		return true
	}
	return false
}

// CommitmentKind says what the work was held to. It is a closed enum, like the
// other two commitment vocabularies below: each one is answered, not described.
type CommitmentKind string

// Commitment kinds.
const (
	CommitmentRequirement   CommitmentKind = "requirement"
	CommitmentDesignChoice  CommitmentKind = "design_choice"
	CommitmentDemandedProof CommitmentKind = "demanded_proof"
)

// IsCommitmentKind reports whether kind is one this vocabulary names.
func IsCommitmentKind(kind CommitmentKind) bool {
	switch kind {
	case CommitmentRequirement, CommitmentDesignChoice, CommitmentDemandedProof:
		return true
	}
	return false
}

// CommitmentAnswer says whether a commitment still holds, given what it has
// cost so far.
type CommitmentAnswer string

// Commitment answers.
const (
	CommitmentHolds        CommitmentAnswer = "holds"
	CommitmentShouldChange CommitmentAnswer = "should_change"
	CommitmentOwnerDecides CommitmentAnswer = "owner_decides"
)

// IsCommitmentAnswer reports whether answer is one this vocabulary names.
func IsCommitmentAnswer(answer CommitmentAnswer) bool {
	switch answer {
	case CommitmentHolds, CommitmentShouldChange, CommitmentOwnerDecides:
		return true
	}
	return false
}

// CommitmentCorrectionKind says what replaced a commitment that should change.
type CommitmentCorrectionKind string

// Commitment correction kinds. A reviewed correction references the merged task
// that corrected the owning document, which the engine checks. An authorized
// replacement references the human decision, which it records and does not look
// up.
const (
	CorrectionReviewed    CommitmentCorrectionKind = "reviewed_correction"
	CorrectionReplacement CommitmentCorrectionKind = "authorized_replacement"
)

// IsCommitmentCorrectionKind reports whether kind is one this vocabulary names.
func IsCommitmentCorrectionKind(kind CommitmentCorrectionKind) bool {
	return kind == CorrectionReviewed || kind == CorrectionReplacement
}

// RecoveryPath names how a gated task is recovered. Unlike causes this is a
// closed enum: an unrecognized path cannot be mapped to a restore form and is
// invalid input.
type RecoveryPath string

// Recovery vocabulary.
const (
	RecoveryImplementationCorrection RecoveryPath = "implementation_correction"
	RecoveryCommitmentCorrection     RecoveryPath = "commitment_correction"
	RecoveryCapabilityReroute        RecoveryPath = "capability_reroute"
	RecoveryLifecycleRepair          RecoveryPath = "lifecycle_repair"
	RecoveryRescope                  RecoveryPath = "rescope"
	RecoveryHumanOverride            RecoveryPath = "human_override"
)

// RestoreMode is the restore form a recorded disposition authorizes for
// unblock-task.
type RestoreMode string

// Restore modes a recorded disposition authorizes for unblock-task.
const (
	RestoreModeAssign    RestoreMode = "assign"
	RestoreModeClaimable RestoreMode = "claimable"
	RestoreModeNone      RestoreMode = "none"
)

// restoreModeByRecoveryPath backs both IsRecoveryPath and
// RejectionRCARestoreMode so the closed enum and the restore mapping cannot
// drift apart. "assign" is the non-incrementing restore, which is how
// capability and lifecycle causes avoid consuming a product iteration.
var restoreModeByRecoveryPath = map[RecoveryPath]RestoreMode{
	RecoveryCapabilityReroute:        RestoreModeAssign,
	RecoveryLifecycleRepair:          RestoreModeAssign,
	RecoveryImplementationCorrection: RestoreModeClaimable,
	RecoveryCommitmentCorrection:     RestoreModeClaimable,
	RecoveryHumanOverride:            RestoreModeClaimable,
	RecoveryRescope:                  RestoreModeNone,
}

// IsRecoveryPath reports whether a recovery path is one this vocabulary names.
func IsRecoveryPath(path RecoveryPath) bool {
	_, ok := restoreModeByRecoveryPath[path]
	return ok
}

// RejectionRCARestoreMode returns the restore form a recovery path authorizes,
// or an empty mode for an unknown path.
func RejectionRCARestoreMode(path RecoveryPath) RestoreMode {
	return restoreModeByRecoveryPath[path]
}

// BlockedReasonRejectionRCARequired prefixes the prose blocked_reason of a
// gated task and names its blocked_class in history. Gate state is decided by
// RejectionRCAGateOpen, never by matching this string.
const BlockedReasonRejectionRCARequired = "rejection_rca_required"

// RejectionRCAContribution links one durable rejection to bounded evidence and
// to the causes it exhibited. Categories is a set: gh-161 classifies a
// contribution as one or more causes, so mixed cases need no other encoding.
type RejectionRCAContribution struct {
	RejectionIndex int              `yaml:"rejection_index" json:"rejection_index"`
	Categories     []RejectionCause `yaml:"categories" json:"categories"`
	Evidence       []string         `yaml:"evidence,omitempty" json:"evidence,omitempty"`
}

// HasCause reports whether the contribution exhibited cause. It reads a category
// as normalization will store it, so a request classifies the same before and
// after.
func (c RejectionRCAContribution) HasCause(cause RejectionCause) bool {
	return slices.ContainsFunc(c.Categories, func(category RejectionCause) bool {
		return collapseRejectionRCAText(string(category)) == string(cause)
	})
}

// RejectionRCAFinding names one finding of one rejection. A rejection can hold
// several unrelated blockers, so its index alone does not say which of them a
// commitment explains.
type RejectionRCAFinding struct {
	RejectionIndex int    `yaml:"rejection_index" json:"rejection_index"`
	Finding        string `yaml:"finding" json:"finding"`
}

// CommitmentCorrection records what a commitment that should change was
// replaced by: a merged correction task's ID or a human decision's reference.
type CommitmentCorrection struct {
	Kind      CommitmentCorrectionKind `yaml:"kind" json:"kind"`
	Reference string                   `yaml:"reference" json:"reference"`
}

// RejectionRCACommitment is one requirement, design choice or demanded proof
// behind product-defect rejections, with the answer to whether it still holds.
type RejectionRCACommitment struct {
	Kind          CommitmentKind        `yaml:"kind" json:"kind"`
	Statement     string                `yaml:"statement" json:"statement"`
	OwnerDocument string                `yaml:"owner_document" json:"owner_document"`
	Findings      []RejectionRCAFinding `yaml:"findings" json:"findings"`
	Answer        CommitmentAnswer      `yaml:"answer" json:"answer"`
	Reason        string                `yaml:"reason" json:"reason"`
	Correction    *CommitmentCorrection `yaml:"correction,omitempty" json:"correction,omitempty"`
}

// RejectionRCARequest is the complete set of fields a caller of
// record-rejection-rca may send. Every other field of the stored record is
// seeded by the gate or derived inside the operation, so none can be spoofed.
type RejectionRCARequest struct {
	SchemaVersion int                        `yaml:"schema_version" json:"schema_version"`
	Summary       string                     `yaml:"summary" json:"summary"`
	Contributions []RejectionRCAContribution `yaml:"contributions" json:"contributions"`
	Commitments   []RejectionRCACommitment   `yaml:"commitments,omitempty" json:"commitments,omitempty"`
}

// RejectionRCADispositionRequest is the complete set of fields a caller of
// resume-rejection-rca may send.
type RejectionRCADispositionRequest struct {
	SchemaVersion int          `yaml:"schema_version" json:"schema_version"`
	RecoveryPath  RecoveryPath `yaml:"recovery_path" json:"recovery_path"`
	Rationale     string       `yaml:"rationale,omitempty" json:"rationale,omitempty"`
}

// RejectionRCADisposition records the authorized decision that closed a gate.
// Only RecoveryPath and Rationale come from the caller; the rest is derived
// from the invocation and the transaction clock.
type RejectionRCADisposition struct {
	RecoveryPath     RecoveryPath `yaml:"recovery_path" json:"recovery_path"`
	RestoreMode      RestoreMode  `yaml:"restore_mode" json:"restore_mode"`
	Actor            string       `yaml:"actor" json:"actor"`
	LifecycleVersion uint64       `yaml:"lifecycle_version,omitempty" json:"lifecycle_version,omitempty"`
	DecidedAt        time.Time    `yaml:"decided_at" json:"decided_at"`
	Rationale        string       `yaml:"rationale,omitempty" json:"rationale,omitempty"`
	IterationExempt  bool         `yaml:"iteration_exempt,omitempty" json:"iteration_exempt,omitempty"`
}

// RejectionRCARecord is the durable classified root-cause analysis of one
// high-churn cycle. SchemaVersion, Threshold, RejectionCount, GatedAt and
// GatingCommit are seeded when the gate fires; the caller fields stay empty
// until an RCA is recorded, and Disposition until the gate is closed. The
// record always describes the current cycle — earlier cycles survive in task
// history, which is what telemetry reads.
type RejectionRCARecord struct {
	SchemaVersion  int                        `yaml:"schema_version" json:"schema_version"`
	Threshold      int                        `yaml:"threshold" json:"threshold"`
	RejectionCount int                        `yaml:"rejection_count" json:"rejection_count"`
	GatedAt        time.Time                  `yaml:"gated_at" json:"gated_at"`
	GatingCommit   string                     `yaml:"gating_commit,omitempty" json:"gating_commit,omitempty"`
	Fingerprint    string                     `yaml:"fingerprint,omitempty" json:"fingerprint,omitempty"`
	RecordedAt     *time.Time                 `yaml:"recorded_at,omitempty" json:"recorded_at,omitempty"`
	RecordedBy     string                     `yaml:"recorded_by,omitempty" json:"recorded_by,omitempty"`
	Summary        string                     `yaml:"summary,omitempty" json:"summary,omitempty"`
	Contributions  []RejectionRCAContribution `yaml:"contributions,omitempty" json:"contributions,omitempty"`
	Commitments    []RejectionRCACommitment   `yaml:"commitments,omitempty" json:"commitments,omitempty"`
	Disposition    *RejectionRCADisposition   `yaml:"disposition,omitempty" json:"disposition,omitempty"`
}

// Request projects the caller-supplied fields of a stored record back onto the
// request payload that produced them, leaving every seeded field out. It is
// what makes a stored record checkable by the same structural validator, and
// its fingerprint reproducible from the request file alone.
func (r RejectionRCARecord) Request() RejectionRCARequest {
	return RejectionRCARequest{
		SchemaVersion: r.SchemaVersion,
		Summary:       r.Summary,
		Contributions: r.Contributions,
		Commitments:   r.Commitments,
	}
}

// OwnerDecisionPending reports whether the recorded analysis leaves a
// commitment to its owner.
func (r *RejectionRCARecord) OwnerDecisionPending() bool {
	return r != nil && slices.ContainsFunc(r.Commitments, func(c RejectionRCACommitment) bool {
		return c.Answer == CommitmentOwnerDecides
	})
}

// ChangedCommitments returns the commitments the recorded analysis says should
// change, corrected or not.
func (r *RejectionRCARecord) ChangedCommitments() []RejectionRCACommitment {
	if r == nil {
		return nil
	}
	var changed []RejectionRCACommitment
	for _, commitment := range r.Commitments {
		if commitment.Answer == CommitmentShouldChange {
			changed = append(changed, commitment)
		}
	}
	return changed
}

// RecoveryRefusal says why the recorded analysis does not allow a recovery
// path, or "" when it does. Human override is always allowed: its rationale is
// the authorization. Every other path that returns the task to its doer needs
// every commitment answered for; rescoping only waits for the owner, because
// superseding the task would drop the question.
func (r *RejectionRCARecord) RecoveryRefusal(path RecoveryPath) string {
	if path == RecoveryHumanOverride {
		return ""
	}
	if r.OwnerDecisionPending() {
		return "a commitment waits for its owner's decision; the task stays on hold until a new analysis records the answer"
	}
	if path == RecoveryRescope {
		return ""
	}
	productDefect := slices.ContainsFunc(r.Contributions, func(c RejectionRCAContribution) bool {
		return c.HasCause(RejectionCauseProductDefect)
	})
	if productDefect && len(r.Commitments) == 0 {
		return "the recorded analysis predates commitments; record a new analysis that names the commitments behind its product defects"
	}
	changed := r.ChangedCommitments()
	if path == RecoveryCommitmentCorrection {
		if len(changed) == 0 {
			return "no recorded commitment should change; use the path that matches the recorded causes"
		}
		if slices.ContainsFunc(changed, func(c RejectionRCACommitment) bool { return c.Correction == nil }) {
			return "a commitment that should change has no recorded correction; record a new analysis that names the reviewed correction or the authorized replacement"
		}
		return ""
	}
	if len(changed) > 0 {
		return "a commitment should change; correct its owning document, record the correction in a new analysis, then resume with " + string(RecoveryCommitmentCorrection)
	}
	return ""
}

// DispositionRefusal says why the stored disposition contradicts the recorded
// analysis, or "" when they agree or the gate is open. Resuming never writes
// such a pair, so one can only come from an edited state. A record that predates
// commitments was closed under the rules of its time and stays valid.
func (r *RejectionRCARecord) DispositionRefusal() string {
	if r == nil || r.Disposition == nil {
		return ""
	}
	path := r.Disposition.RecoveryPath
	if r.SchemaVersion == RejectionRCASchemaVersionWithoutCommitments && len(r.Commitments) == 0 && path != RecoveryCommitmentCorrection {
		return ""
	}
	return r.RecoveryRefusal(path)
}

// CorrectedCommitments returns the changed commitments a closed gate resumes
// against, each with its correction, or nil when the task was recovered another
// way.
func (r *RejectionRCARecord) CorrectedCommitments() []RejectionRCACommitment {
	if r == nil || r.Disposition == nil || r.Disposition.RecoveryPath != RecoveryCommitmentCorrection || r.DispositionRefusal() != "" {
		return nil
	}
	return r.ChangedCommitments()
}

// NormalizeRejectionRCARequest returns the structurally canonical form of a
// request: trimmed text with collapsed internal whitespace, category sets
// sorted and deduplicated, contributions ordered by rejection index, and each
// commitment's findings ordered the same way. The input is not modified.
func NormalizeRejectionRCARequest(request RejectionRCARequest) RejectionRCARequest {
	normalized := RejectionRCARequest{
		SchemaVersion: request.SchemaVersion,
		Summary:       collapseRejectionRCAText(request.Summary),
	}
	normalized.Commitments = normalizeRejectionRCACommitments(request.Commitments)
	if len(request.Contributions) == 0 {
		return normalized
	}
	normalized.Contributions = make([]RejectionRCAContribution, 0, len(request.Contributions))
	for _, contribution := range request.Contributions {
		normalized.Contributions = append(normalized.Contributions, RejectionRCAContribution{
			RejectionIndex: contribution.RejectionIndex,
			Categories:     normalizeRejectionRCASet(contribution.Categories),
			Evidence:       normalizeRejectionRCAList(contribution.Evidence),
		})
	}
	slices.SortStableFunc(normalized.Contributions, func(a, b RejectionRCAContribution) int {
		return cmp.Compare(a.RejectionIndex, b.RejectionIndex)
	})
	return normalized
}

// normalizeRejectionRCACommitments collapses the text of each commitment and
// keeps the caller's order, which carries no meaning the engine relies on.
func normalizeRejectionRCACommitments(commitments []RejectionRCACommitment) []RejectionRCACommitment {
	var normalized []RejectionRCACommitment
	for _, commitment := range commitments {
		entry := RejectionRCACommitment{
			Kind:          commitment.Kind,
			Statement:     collapseRejectionRCAText(commitment.Statement),
			OwnerDocument: collapseRejectionRCAText(commitment.OwnerDocument),
			Answer:        commitment.Answer,
			Reason:        collapseRejectionRCAText(commitment.Reason),
		}
		for _, finding := range commitment.Findings {
			entry.Findings = append(entry.Findings, RejectionRCAFinding{
				RejectionIndex: finding.RejectionIndex,
				Finding:        collapseRejectionRCAText(finding.Finding),
			})
		}
		slices.SortStableFunc(entry.Findings, func(a, b RejectionRCAFinding) int {
			return cmp.Compare(a.RejectionIndex, b.RejectionIndex)
		})
		if commitment.Correction != nil {
			entry.Correction = &CommitmentCorrection{
				Kind:      commitment.Correction.Kind,
				Reference: collapseRejectionRCAText(commitment.Correction.Reference),
			}
		}
		normalized = append(normalized, entry)
	}
	return normalized
}

// RejectionRCAFingerprint is the structural identity of a caller request: a
// sha256 over the normalized schema version, summary, contributions and
// commitments and nothing else. No seeded field, timestamp or disposition
// enters it, so a resubmitted request file reproduces the stored digest exactly.
func RejectionRCAFingerprint(request RejectionRCARequest) string {
	// Fixed scalars and strings only; no unmarshalable payloads.
	data, _ := json.Marshal(NormalizeRejectionRCARequest(request))
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// collapseRejectionRCAText trims and collapses internal whitespace so prose
// volume alone never creates a new RCA identity.
func collapseRejectionRCAText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// normalizeRejectionRCAList collapses each entry and drops empty ones,
// preserving order.
func normalizeRejectionRCAList[T ~string](values []T) []T {
	var normalized []T
	for _, value := range values {
		if collapsed := collapseRejectionRCAText(string(value)); collapsed != "" {
			normalized = append(normalized, T(collapsed))
		}
	}
	return normalized
}

// normalizeRejectionRCASet additionally sorts and deduplicates, because a
// category list is a set: neither its order nor a repetition carries meaning.
func normalizeRejectionRCASet(values []RejectionCause) []RejectionCause {
	normalized := normalizeRejectionRCAList(values)
	if len(normalized) == 0 {
		return nil
	}
	slices.Sort(normalized)
	return slices.Compact(normalized)
}

// RejectionRCAGateOpen reports whether a task is gated on a classified RCA and
// its disposition. It is the carrier every consumer uses to distinguish a
// gated blocker from an ordinary one; no consumer parses blocked_reason.
func (t *Task) RejectionRCAGateOpen() bool {
	return t != nil && t.RejectionRCA != nil && t.RejectionRCA.Disposition == nil
}

// RejectionRCAGateDue reports whether a rejection crossing the threshold must
// gate the task. The predicate is cycle-relative: an open gate never re-fires,
// and a resumed task needs a further threshold rejections beyond the count its
// record captured, because ReviewCyclesTotal never resets. A non-positive
// threshold disables the gate rather than firing on every rejection.
func (t *Task) RejectionRCAGateDue(threshold int) bool {
	if t == nil || threshold <= 0 || t.RejectionRCAGateOpen() {
		return false
	}
	baseline := 0
	if t.RejectionRCA != nil {
		baseline = t.RejectionRCA.RejectionCount
	}
	return t.DurableRejectionCount() >= baseline+threshold
}

// DurableRejectionCount counts rejections that survive an attempt reset:
// ReviewCyclesTotal, falling back when it is zero to the rejection events in
// history. The fallback reproduces the rule analysis.checkPlanningReviewChurn
// applies, so the gate and that backstop cannot disagree.
func (t *Task) DurableRejectionCount() int {
	if t == nil {
		return 0
	}
	if t.ReviewCyclesTotal > 0 {
		return t.ReviewCyclesTotal
	}
	count := 0
	for _, entry := range t.History {
		if entry.Time.IsZero() {
			continue
		}
		if entry.Event == TaskEventRejected || entry.Event == TaskEventReviewVerdictRejected {
			count++
		}
	}
	return count
}
