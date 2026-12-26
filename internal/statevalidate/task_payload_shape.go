package statevalidate

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/pipeline"
	"github.com/liza-mas/liza/internal/statehygiene"
)

// Structural bounds for the rejection-RCA request payloads. Every bound below
// is evaluated from the request alone, so the preflight and mutation
// boundaries cannot disagree about a payload. A bound that needs task state —
// a rejection_index no higher than the task's durable rejection count — is a
// semantic precondition of the operation, never a structural diagnostic.
const (
	rejectionRCAMaxContributions = 32
	rejectionRCAMaxCategories    = 8
	rejectionRCAMaxCategoryBytes = 64
	rejectionRCAMaxEvidence      = 4
	rejectionRCAMaxEvidenceBytes = 256

	rejectionRCAMaxCommitments    = 8
	rejectionRCAMaxFindings       = 16
	rejectionRCAMaxStatementBytes = 512
	rejectionRCAMaxReasonBytes    = 1024
	// rejectionRCAMaxNameBytes bounds the short fields that name something: a
	// finding, an owning document, a correction reference.
	rejectionRCAMaxNameBytes = 256
)

// ValidateRejectionRCARequest reports the structural defects of a
// record-rejection-rca payload. A nil result means the payload is valid.
func ValidateRejectionRCARequest(request models.RejectionRCARequest) []models.FieldDiagnostic {
	diagnostics := validateRejectionRCASchemaVersion(request.SchemaVersion)
	diagnostics = append(diagnostics, validateRejectionRCAAnalysis(request, true)...)
	return models.NormalizeFieldDiagnostics(diagnostics)
}

// validateRejectionRCAAnalysis checks the summary, the classified contributions
// and, when asked, the commitments. Commitments are judged against sound
// contributions only, so one malformed contribution yields one diagnostic.
func validateRejectionRCAAnalysis(request models.RejectionRCARequest, withCommitments bool) []models.FieldDiagnostic {
	diagnostics := validateBoundedPayloadText("/summary", request.Summary, statehygiene.MaxStateTextBytes, true)
	contributions := validateRejectionRCAContributions(request.Contributions)
	diagnostics = append(diagnostics, contributions...)
	if withCommitments && len(contributions) == 0 {
		diagnostics = append(diagnostics, validateRejectionRCACommitments(request)...)
	}
	return diagnostics
}

// validateRejectionRCACommitments checks that product-defect rejections are
// traced to the commitments behind them. Each such rejection needs a finding
// that some commitment explains; otherwise one commitment could answer for one
// rejection and leave the others unquestioned. A finding may cite only those
// rejections, so an analysis without product defects names no commitment.
func validateRejectionRCACommitments(request models.RejectionRCARequest) []models.FieldDiagnostic {
	explained := map[int]bool{}
	for _, contribution := range request.Contributions {
		if contribution.HasCause(models.RejectionCauseProductDefect) {
			explained[contribution.RejectionIndex] = false
		}
	}
	switch {
	case len(request.Commitments) == 0 && len(explained) > 0:
		return []models.FieldDiagnostic{payloadDiagnostic("/commitments",
			"product_defect rejections require at least one commitment", models.FieldValueClassMissing)}
	case len(request.Commitments) > rejectionRCAMaxCommitments:
		return []models.FieldDiagnostic{payloadDiagnostic("/commitments",
			fmt.Sprintf("at most %d commitments are allowed", rejectionRCAMaxCommitments), models.FieldValueClassOutOfRange)}
	}

	var diagnostics []models.FieldDiagnostic
	for i, commitment := range request.Commitments {
		diagnostics = append(diagnostics, validateRejectionRCACommitment(fmt.Sprintf("/commitments/%d", i), commitment, explained)...)
	}
	if len(diagnostics) > 0 {
		return diagnostics
	}
	for i, contribution := range request.Contributions {
		if covered, required := explained[contribution.RejectionIndex]; required && !covered {
			diagnostics = append(diagnostics, payloadDiagnostic(fmt.Sprintf("/contributions/%d", i),
				"a product_defect rejection needs a finding that a commitment explains", models.FieldValueClassMissing))
		}
	}
	return diagnostics
}

// validateRejectionRCACommitment checks one commitment and marks in explained
// the rejections its findings cite.
func validateRejectionRCACommitment(prefix string, commitment models.RejectionRCACommitment, explained map[int]bool) []models.FieldDiagnostic {
	diagnostics := validatePayloadEnum(prefix+"/kind", commitment.Kind, models.IsCommitmentKind)
	diagnostics = append(diagnostics, validateBoundedPayloadText(prefix+"/statement", commitment.Statement, rejectionRCAMaxStatementBytes, true)...)
	diagnostics = append(diagnostics, validateBoundedPayloadText(prefix+"/owner_document", commitment.OwnerDocument, rejectionRCAMaxNameBytes, true)...)
	diagnostics = append(diagnostics, validatePayloadEnum(prefix+"/answer", commitment.Answer, models.IsCommitmentAnswer)...)
	diagnostics = append(diagnostics, validateBoundedPayloadText(prefix+"/reason", commitment.Reason, rejectionRCAMaxReasonBytes, true)...)

	switch {
	case len(commitment.Findings) == 0:
		diagnostics = append(diagnostics, payloadDiagnostic(prefix+"/findings",
			"at least one entry is required", models.FieldValueClassMissing))
	case len(commitment.Findings) > rejectionRCAMaxFindings:
		diagnostics = append(diagnostics, payloadDiagnostic(prefix+"/findings",
			fmt.Sprintf("at most %d entries are allowed", rejectionRCAMaxFindings), models.FieldValueClassOutOfRange))
	default:
		for i, finding := range commitment.Findings {
			field := fmt.Sprintf("%s/findings/%d", prefix, i)
			if _, ok := explained[finding.RejectionIndex]; ok {
				explained[finding.RejectionIndex] = true
			} else {
				diagnostics = append(diagnostics, payloadDiagnostic(field+"/rejection_index",
					"must cite a listed product_defect contribution", models.FieldValueClassConflict))
			}
			diagnostics = append(diagnostics, validateBoundedPayloadText(field+"/finding", finding.Finding, rejectionRCAMaxNameBytes, true)...)
		}
	}

	if correction := commitment.Correction; correction != nil {
		if commitment.Answer != models.CommitmentShouldChange {
			return append(diagnostics, payloadDiagnostic(prefix+"/correction",
				"is allowed only when the answer is should_change", models.FieldValueClassConflict))
		}
		diagnostics = append(diagnostics, validatePayloadEnum(prefix+"/correction/kind", correction.Kind, models.IsCommitmentCorrectionKind)...)
		diagnostics = append(diagnostics, validateBoundedPayloadText(prefix+"/correction/reference", correction.Reference, rejectionRCAMaxNameBytes, true)...)
	}
	return diagnostics
}

// validatePayloadEnum requires a value of a closed vocabulary.
func validatePayloadEnum[T ~string](field string, value T, known func(T) bool) []models.FieldDiagnostic {
	switch {
	case strings.TrimSpace(string(value)) == "":
		return []models.FieldDiagnostic{payloadDiagnostic(field, "a non-empty value is required", models.FieldValueClassMissing)}
	case !known(value):
		return []models.FieldDiagnostic{payloadDiagnostic(field, "must be a known value", models.FieldValueClassUnknownEnum)}
	}
	return nil
}

// validateStoredRejectionRCA checks a recorded analysis under the version it
// was recorded with: a record that predates commitments is not asked for them.
func validateStoredRejectionRCA(request models.RejectionRCARequest) []models.FieldDiagnostic {
	withCommitments := request.SchemaVersion != models.RejectionRCASchemaVersionWithoutCommitments
	return models.NormalizeFieldDiagnostics(validateRejectionRCAAnalysis(request, withCommitments))
}

// ValidateRejectionRCADispositionRequest reports the structural defects of a
// resume-rejection-rca payload. A nil result means the payload is valid.
func ValidateRejectionRCADispositionRequest(request models.RejectionRCADispositionRequest) []models.FieldDiagnostic {
	diagnostics := validateRejectionRCASchemaVersion(request.SchemaVersion)

	switch {
	case strings.TrimSpace(string(request.RecoveryPath)) == "":
		diagnostics = append(diagnostics, payloadDiagnostic("/recovery_path",
			"a non-empty value is required", models.FieldValueClassMissing))
	case !models.IsRecoveryPath(request.RecoveryPath):
		diagnostics = append(diagnostics, payloadDiagnostic("/recovery_path",
			"must name a known recovery path", models.FieldValueClassUnknownEnum))
	}

	diagnostics = append(diagnostics, validateBoundedPayloadText("/rationale", request.Rationale, statehygiene.MaxStateTextBytes,
		request.RecoveryPath == models.RecoveryHumanOverride)...)
	return models.NormalizeFieldDiagnostics(diagnostics)
}

// ValidateVerdictPayloadShape reports the structural defects of a
// submit-verdict payload, keyed by the command's flag names. An empty
// review_commit stays valid because the unauthenticated legacy call does not
// carry one; a supplied value must be the full immutable SHA reviewed.
func ValidateVerdictPayloadShape(taskID, verdict, reason, agentID string, impact pipeline.ReviewImpact, reviewCommit string) []models.FieldDiagnostic {
	var diagnostics []models.FieldDiagnostic

	if strings.TrimSpace(taskID) == "" {
		diagnostics = append(diagnostics, payloadDiagnostic("/task_id",
			"a non-empty value is required", models.FieldValueClassMissing))
	}
	if strings.TrimSpace(agentID) == "" {
		diagnostics = append(diagnostics, payloadDiagnostic("/agent_id",
			"a non-empty value is required", models.FieldValueClassMissing))
	}

	switch {
	case strings.TrimSpace(verdict) == "":
		diagnostics = append(diagnostics, payloadDiagnostic("/verdict",
			"a non-empty value is required", models.FieldValueClassMissing))
	case verdict != "APPROVED" && verdict != "REJECTED":
		diagnostics = append(diagnostics, payloadDiagnostic("/verdict",
			"must be APPROVED or REJECTED", models.FieldValueClassUnknownEnum))
	case verdict == "REJECTED":
		diagnostics = append(diagnostics, validateBoundedPayloadText("/reason", reason, statehygiene.MaxStateTextBytes, true)...)
	}

	if impact != "" && !isVerdictImpact(impact) {
		diagnostics = append(diagnostics, payloadDiagnostic("/impact",
			"must be standard, significant or architecture", models.FieldValueClassUnknownEnum))
	}
	if reviewCommit != "" && !models.IsFullReviewCommit(reviewCommit) {
		diagnostics = append(diagnostics, payloadDiagnostic("/review_commit",
			"must be the full immutable commit SHA reviewed", models.FieldValueClassMalformed))
	}

	return models.NormalizeFieldDiagnostics(diagnostics)
}

// isVerdictImpact reports whether impact is one of the impact classifications
// submit-verdict accepts. The ops package owns the ordering those values carry.
func isVerdictImpact(impact pipeline.ReviewImpact) bool {
	switch impact {
	case pipeline.ReviewImpactStandard, pipeline.ReviewImpactSignificant, pipeline.ReviewImpactArchitecture:
		return true
	}
	return false
}

func validateRejectionRCAContributions(contributions []models.RejectionRCAContribution) []models.FieldDiagnostic {
	switch {
	case len(contributions) == 0:
		return []models.FieldDiagnostic{payloadDiagnostic("/contributions",
			"at least one contribution is required", models.FieldValueClassMissing)}
	case len(contributions) > rejectionRCAMaxContributions:
		return []models.FieldDiagnostic{payloadDiagnostic("/contributions",
			fmt.Sprintf("at most %d contributions are allowed", rejectionRCAMaxContributions), models.FieldValueClassOutOfRange)}
	}
	var diagnostics []models.FieldDiagnostic
	seen := make(map[int]bool, len(contributions))

	for i, contribution := range contributions {
		prefix := fmt.Sprintf("/contributions/%d", i)
		diagnostics = append(diagnostics, validateRejectionIndex(prefix, contribution.RejectionIndex, seen)...)
		diagnostics = append(diagnostics, validateBoundedPayloadList(prefix+"/categories", contribution.Categories,
			rejectionRCAMaxCategories, rejectionRCAMaxCategoryBytes, true)...)
		diagnostics = append(diagnostics, validateBoundedPayloadList(prefix+"/evidence", contribution.Evidence,
			rejectionRCAMaxEvidence, rejectionRCAMaxEvidenceBytes, false)...)
	}

	return diagnostics
}

// validateRejectionIndex records each accepted index in seen, so a duplicate is
// reported on the later contribution rather than on the one that defined it.
func validateRejectionIndex(prefix string, index int, seen map[int]bool) []models.FieldDiagnostic {
	field := prefix + "/rejection_index"
	switch {
	case index < 1:
		return []models.FieldDiagnostic{payloadDiagnostic(field, "must be at least 1", models.FieldValueClassOutOfRange)}
	case seen[index]:
		return []models.FieldDiagnostic{payloadDiagnostic(field, "must be unique across contributions", models.FieldValueClassConflict)}
	}
	seen[index] = true
	return nil
}

// validateBoundedPayloadList enforces the cardinality of a string list and the
// bounds of each entry, reporting the cardinality defect alone when it applies
// so one malformed list yields one diagnostic.
func validateBoundedPayloadList[T ~string](field string, values []T, maxEntries, maxBytes int, required bool) []models.FieldDiagnostic {
	switch {
	case required && len(values) == 0:
		return []models.FieldDiagnostic{payloadDiagnostic(field,
			"at least one entry is required", models.FieldValueClassMissing)}
	case len(values) > maxEntries:
		return []models.FieldDiagnostic{payloadDiagnostic(field,
			fmt.Sprintf("at most %d entries are allowed", maxEntries), models.FieldValueClassOutOfRange)}
	}
	var diagnostics []models.FieldDiagnostic
	for i, value := range values {
		diagnostics = append(diagnostics, validateBoundedPayloadText(
			fmt.Sprintf("%s/%d", field, i), string(value), maxBytes, true)...)
	}
	return diagnostics
}

func validateRejectionRCASchemaVersion(version int) []models.FieldDiagnostic {
	if version == models.RejectionRCASchemaVersion {
		return nil
	}
	return []models.FieldDiagnostic{payloadDiagnostic("/schema_version",
		fmt.Sprintf("must be %d", models.RejectionRCASchemaVersion), models.FieldValueClassOutOfRange)}
}

// validateBoundedPayloadText enforces presence, a byte ceiling and UTF-8
// validity on one payload string, reporting the first defect only so a caller
// sees one diagnostic per field.
func validateBoundedPayloadText(field, value string, maxBytes int, required bool) []models.FieldDiagnostic {
	switch {
	case required && strings.TrimSpace(value) == "":
		return []models.FieldDiagnostic{payloadDiagnostic(field, "a non-empty value is required", models.FieldValueClassMissing)}
	case len(value) > maxBytes:
		return []models.FieldDiagnostic{payloadDiagnostic(field,
			fmt.Sprintf("must be at most %d bytes", maxBytes), models.FieldValueClassOversized)}
	case !utf8.ValidString(value):
		return []models.FieldDiagnostic{payloadDiagnostic(field, "must be valid UTF-8", models.FieldValueClassMalformed)}
	}
	return nil
}

// payloadDiagnostic names a rejected field without echoing its value. The
// schema version is stamped by the payload-schema registry, which knows which
// schema produced the diagnostic.
func payloadDiagnostic(field, constraint, valueClass string) models.FieldDiagnostic {
	return models.FieldDiagnostic{
		Field:      field,
		Constraint: constraint,
		ValueClass: valueClass,
		SafeAction: models.FieldDiagnosticCorrectInput,
	}
}
