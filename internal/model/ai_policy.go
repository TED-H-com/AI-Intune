package model

import (
	"encoding/json"
	"regexp"
	"slices"
)

// AI policy envelope states an Agent reports in its check-in.
const (
	AIPolicyStateNone        = "none"
	AIPolicyStateActive      = "active"
	AIPolicyStateMonitorOnly = "monitor_only"
	AIPolicyStateExpired     = "expired"
	AIPolicyStateRevoked     = "revoked"
	AIPolicyStateRejected    = "rejected"
)

// AIPolicyRejectCodes are the codes an Agent may report for a rejected
// envelope. They match the envelope codes of internal/aipolicy.
var AIPolicyRejectCodes = []string{
	"bundle_invalid", "signature_invalid", "key_mismatch", "machine_mismatch",
	"revision_rollback", "not_yet_valid", "expired", "role_invalid",
}

// AIHelperRejectCode reports whether code is a rejection code of the policy
// helper: an envelope code, config_invalid, or inbox_unsafe for an inbox
// path the helper does not read.
func AIHelperRejectCode(code string) bool {
	return code == "config_invalid" || code == "inbox_unsafe" || slices.Contains(AIPolicyRejectCodes, code)
}

var aiPolicyDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// AIPolicyReport is what the Agent reports about the AI policy envelope it
// holds: the digest of the envelope it accepted, its state, and for a
// rejection the code and the digest of the rejected envelope.
type AIPolicyReport struct {
	Digest         string `json:"digest,omitempty"`
	State          string `json:"state"`
	Error          string `json:"error,omitempty"`
	RejectedDigest string `json:"rejected_digest,omitempty"`
}

// Valid reports whether every field holds a value of its closed set. The
// Hub keeps the previous report when a check-in carries an invalid one.
func (r AIPolicyReport) Valid() bool {
	if r.Digest != "" && !aiPolicyDigestPattern.MatchString(r.Digest) {
		return false
	}
	if r.RejectedDigest != "" && !aiPolicyDigestPattern.MatchString(r.RejectedDigest) {
		return false
	}
	switch r.State {
	case AIPolicyStateNone, AIPolicyStateActive, AIPolicyStateMonitorOnly,
		AIPolicyStateExpired, AIPolicyStateRevoked:
		return r.Error == "" && r.RejectedDigest == ""
	case AIPolicyStateRejected:
		if r.RejectedDigest == "" {
			return false
		}
		for _, code := range AIPolicyRejectCodes {
			if r.Error == code {
				return true
			}
		}
	}
	return false
}

// AIPolicyDelivery carries the latest signed envelope the Hub issued for the
// machine, as an ai-policy-bundle/v1 document, with the Hub's public key in
// the form "ed25519:<base64url>". The Hub sends it only when Digest differs
// from both digests the Agent reported.
type AIPolicyDelivery struct {
	Digest    string          `json:"digest"`
	PublicKey string          `json:"public_key"`
	Bundle    json.RawMessage `json:"bundle"`
}
