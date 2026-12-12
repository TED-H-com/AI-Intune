package store

import "strings"

// Sentences several operator families write the same way.
const (
	idempotencyConflictDetail = "idempotency key was already used for a different operation or request body"
	idempotencyConflictAudit  = "idempotency conflict: " + idempotencyConflictDetail
	replayedDecisionPrefix    = "original decision: "
)

// rejectionEvidence is how a family records a rejection in its audit row and,
// in some families, its idempotency receipt: the family prefix, the code, then
// the sentence the caller read.
func rejectionEvidence(prefix, code, detail string) string {
	return truncAudit(prefix+code+"; "+detail, auditMaxReason)
}

// storedRejectionEvidence returns the audit evidence a replay expects for a
// receipt that stored the bare sentence: the current sentence, or the one the
// Store wrote for the same decision before its sentences were English.
func storedRejectionEvidence(stored, prefix, code, canonical string) (string, bool) {
	switch {
	case stored == canonical:
		return rejectionEvidence(prefix, code, canonical), true
	case storedSentenceIs(stored, canonical):
		return truncAudit(prefix+code+legacyCodeSeparator+stored, auditMaxReason), true
	}
	return "", false
}

// isRejectionEvidence reports whether stored is the evidence rejectionEvidence
// writes for code and canonical, or the evidence the Store wrote for the same
// decision before its sentences were English.
func isRejectionEvidence(stored, prefix, code, canonical string) bool {
	if stored == rejectionEvidence(prefix, code, canonical) {
		return true
	}
	legacy, ok := legacyText[canonical]
	return ok && stored == legacyTruncAudit(prefix+code+legacyCodeSeparator+legacy, auditMaxReason)
}

// storedSentenceIs reports whether a stored sentence is canonical, or the
// sentence the Store wrote for the same decision before.
func storedSentenceIs(stored, canonical string) bool {
	legacy, ok := legacyText[canonical]
	return stored == canonical || (ok && stored == legacy)
}

// rejectionEvidenceNamesCode reports whether evidence written by
// rejectionEvidence, or by the Store before its sentences were English, names
// code.
func rejectionEvidenceNamesCode(raw, prefix, code string) bool {
	return strings.HasPrefix(raw, prefix+code+"; ") || strings.HasPrefix(raw, prefix+code+legacyCodeSeparator)
}
