package providersignal

import (
	"os"
	"strings"

	"github.com/liza-mas/liza/internal/alerts"
)

// Signal record vocabulary. A signal file is "key: value" lines; the writers
// and readers below share these spellings with the files already on disk.
const (
	recordSeparator     = ": "
	recordKeyProvider   = "provider"
	recordKeyTool       = "tool"
	recordKeyDetected   = "detected"
	recordKeyMessage    = "message"
	recordKeyResetsAt   = "resets_at"
	recordKeyExpires    = "expires"
	resetsAtUnannounced = "unknown"
)

// signalFileMode is the permission of signal files and the alerts log.
const signalFileMode os.FileMode = 0o644

// alertLevel is the level of every alert this package raises.
const alertLevel = string(alerts.AlertLevelCritical)

// Alert categories this package writes, spelled as they appear in alerts.log.
const (
	alertCategoryQuotaExhausted         = "PROVIDER QUOTA EXHAUSTED"
	alertCategoryQuotaSpawnBlocked      = "PROVIDER QUOTA SPAWN BLOCKED"
	alertCategoryQuotaRecovered         = "PROVIDER QUOTA RECOVERED"
	alertCategoryQuotaProbeSuperseded   = "PROVIDER QUOTA PROBE SUPERSEDED"
	alertCategoryQuotaProbeInconclusive = "PROVIDER QUOTA PROBE INCONCLUSIVE"
	alertCategoryUnavailable            = "PROVIDER UNAVAILABLE"

	alertCategorySharedCrashes                  = "PROVIDER SHARED CRASHES"
	alertCategorySharedCrashesLifted            = "PROVIDER SHARED CRASHES LIFTED"
	alertCategorySharedCrashesSpawnBlocked      = "PROVIDER SHARED CRASHES SPAWN BLOCKED"
	alertCategorySharedCrashesProbeSuperseded   = "PROVIDER SHARED CRASHES PROBE SUPERSEDED"
	alertCategorySharedCrashesProbeInconclusive = "PROVIDER SHARED CRASHES PROBE INCONCLUSIVE"

	alertCategoryUnavailableSpawnBlocked = "PROVIDER UNAVAILABLE SPAWN BLOCKED"
)

// Provider stream-event vocabulary the detectors read. These are the providers'
// own spellings, not ours.
const (
	eventTypeError          = "error"
	eventTypeTurnFailed     = "turn.failed"
	eventTypeResult         = "result"
	eventTypeRateLimit      = "rate_limit_event"
	rateLimitStatusRejected = "rejected"
	// rateLimitedAPIStatus is the API status of a throttled request.
	rateLimitedAPIStatus = 429
)

// Leading characters that mark a provider output line as a JSON object or array
// event rather than plain text.
const (
	jsonObjectLinePrefix = "{"
	jsonArrayLinePrefix  = "["
)

// recordLine is one "key: value" line of a signal record.
func recordLine(key, value string) string {
	return key + recordSeparator + value + "\n"
}

// parseRecord reads the "key: value" lines of a signal record; the first
// occurrence of a key wins.
func parseRecord(content string) map[string]string {
	fields := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		if key, value, found := strings.Cut(line, recordSeparator); found {
			if _, seen := fields[key]; !seen {
				fields[key] = strings.TrimSpace(value)
			}
		}
	}
	return fields
}
