package store

import (
	"errors"
	"strings"
)

// Sentences several operator families write the same way.
const (
	idempotencyConflictDetail = "This key was used for another request. Send this request with a new Idempotency-Key."
	idempotencyConflictAudit  = "idempotency conflict: idempotency key was already used for a different operation or request body"
	replayedDecisionPrefix    = "original decision: "
	// idempotencyKeyRequiredDetail is what a write that needs a key says when
	// the key is missing or too long.
	idempotencyKeyRequiredDetail = "Idempotency-Key is required and must be at most 200 bytes."
)

// idempotencyKeyRequired and idempotencyConflict are the two answers every
// keyed write gives about its key, so a caller reads one code for each case
// whichever write it called: 400 IDEMPOTENCY_KEY_REQUIRED and 409
// IDEMPOTENCY_CONFLICT.
func idempotencyKeyRequired() error {
	return operatorError(OperatorCodeIdempotencyKeyRequired, idempotencyKeyRequiredDetail)
}

func idempotencyConflict() error {
	return operatorError(OperatorCodeIdempotencyConflict, idempotencyConflictDetail)
}

// rejectedWriteAudit is the audit detail of a refused write: the shared
// conflict sentence when the key was reused, otherwise the family's own words.
func rejectedWriteAudit(err error, family string) string {
	var rejection *OperatorRequestError
	if errors.As(err, &rejection) && rejection.Code == OperatorCodeIdempotencyConflict {
		return idempotencyConflictAudit
	}
	return family
}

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
