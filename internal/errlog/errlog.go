// Package errlog defines the fleet error record, the redaction every copy of
// it goes through before it is written, uploaded or stored, and the limits of
// uploads and Hub storage.
package errlog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Record is one JSON Lines error record shared by fleet components.
// TS is encoded as RFC3339 by encoding/json. Count includes repeated occurrences.
type Record struct {
	TS          time.Time      `json:"ts"`
	MachineID   string         `json:"machine_id"`
	Component   string         `json:"component"`
	Version     string         `json:"version"`
	Level       string         `json:"level"`
	Code        string         `json:"code"`
	Msg         string         `json:"msg"`
	Fingerprint string         `json:"fingerprint"`
	Count       int            `json:"count"`
	Context     map[string]any `json:"context"`
}

// Upload and storage limits.
const (
	MaxFingerprintBytes = 128
	MaxBatchRecords     = 200
	MaxBatchBytes       = 256 << 10
	// MaxCount is the most occurrences one record may stand for.
	MaxCount = 1_000_000
	// MaxMachineRecordsPerHour bounds new records per machine in a rolling hour.
	MaxMachineRecordsPerHour = 240
)

// Valid reports whether the record meets the Hub's upload requirements.
func (r Record) Valid() bool { return r.Problem() == "" }

// Problem describes the first invalid field without including any submitted
// values. It returns an empty string for a valid record.
func (r Record) Problem() string {
	switch {
	case r.TS.IsZero():
		return "ts is required"
	case r.Component == "":
		return "component is required"
	case r.Code == "":
		return "code is required"
	case strings.TrimSpace(r.Fingerprint) == "":
		return "fingerprint is required"
	case len(r.Fingerprint) > MaxFingerprintBytes:
		return fmt.Sprintf("fingerprint must be 1 to %d bytes", MaxFingerprintBytes)
	case r.Level != "warn" && r.Level != "error":
		return "level must be warn or error"
	case r.Count < 1 || r.Count > MaxCount:
		return fmt.Sprintf("count must be 1 to %d", MaxCount)
	default:
		return ""
	}
}

// Sanitized returns the copy of r that the Agent may upload and the Hub may
// store. Every string the record serializes to is redacted, nested context
// included. A context entry whose key names a credential, or is one, loses
// both key and value. ok is false when the redacted record still shows a
// secret shape anywhere in its JSON; the caller drops such a record.
func (r Record) Sanitized() (safe Record, ok bool) {
	safe, text, err := r.redactedCopy(true)
	return safe, err == nil && !ContainsSecret(text)
}

// redactedCopy redacts r through its JSON form, so that redaction reaches
// exactly the strings that would be written, and returns the decoded copy
// with the JSON it was decoded from. The copy shares no map with r.
func (r Record) redactedCopy(hideKeys bool) (Record, string, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return Record{}, "", err
	}
	var fields any
	if err = json.Unmarshal(b, &fields); err != nil {
		return Record{}, "", err
	}
	if b, err = json.Marshal(redactValue(fields, hideKeys)); err != nil {
		return Record{}, "", err
	}
	var copied Record
	if err = json.Unmarshal(b, &copied); err != nil {
		return Record{}, "", err
	}
	return copied, string(b), nil
}

// redactValue redacts every string in a decoded JSON value. An object key that
// names a credential ("password", "api_key") or contains a secret has its
// value replaced whatever the value looks like: an unlabelled credential has no
// shape to detect. hideKeys also replaces the key: that is the form that is
// uploaded and stored. The local file keeps a credential label, so its reader
// can see which setting was involved.
func redactValue(v any, hideKeys bool) any {
	switch x := v.(type) {
	case string:
		return Redact(x)
	case []any:
		for i := range x {
			x[i] = redactValue(x[i], hideKeys)
		}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			switch {
			case !ContainsSecret(k + "=value"):
				out[Redact(k)] = redactValue(val, hideKeys)
			case hideKeys:
				out[redacted] = redacted
			default:
				out[Redact(k)] = redacted
			}
		}
		return out
	}
	return v
}

const redacted = "[REDACTED]"

// Keep detection and replacement on the same patterns so ingest can apply the
// same policy as writers. Patterns intentionally accept short synthetic tokens.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----.*?(?:-----END (?:[A-Z0-9]+ )*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`(?i)\bAuthorization["']?\s*[:=]\s*["']?(?:(?:Bearer|Basic|Digest|Token)\s+)?[^\s"'<>;,}\]]+`),
	regexp.MustCompile(`(?i)\bBearer\s+[^\s"'<>;,}\]]+`),
	regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9_]*_)?(?:token|password|secret|api_key|apikey)["']?\s*[:=]\s*(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s&;,"'<>}\]]+)`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@]+@`),
	regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_)[A-Za-z0-9_]+`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`),
	regexp.MustCompile(`\btskey-[A-Za-z0-9_-]+`),
	regexp.MustCompile(`\b[A-Za-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?\.[A-Za-z]{2,}\b`),
}

// Redact removes recognizable credentials and email addresses from text.
// It is idempotent; redacted markers do not themselves match secret patterns.
func Redact(s string) string {
	for _, pattern := range secretPatterns {
		s = pattern.ReplaceAllString(s, redacted)
	}
	return s
}

// ContainsSecret reports whether text contains a shape covered by Redact.
// Opaque credentials without a recognizable shape or label cannot be detected.
func ContainsSecret(s string) bool {
	for _, pattern := range secretPatterns {
		if pattern.MatchString(s) {
			return true
		}
	}
	return false
}

var normalizations = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`), "<uuid>"},
	{regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b|\b[0-9a-f]{8,}\b`), "<hex>"},
	{regexp.MustCompile(`(?:[A-Za-z]:\\|\\\\|/|\./|\.\./|~/)[^\s"'<>),;\]}]+`), "<path>"},
	// A wait as Go prints it ("1.67s", "812ms", "1m30s"). The number rule
	// stops at the unit and would leave "<num>.67s", different for every wait.
	{regexp.MustCompile(`\b(?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+\b`), "<duration>"},
	{regexp.MustCompile(`:\d+\b`), ":<port>"},
	{regexp.MustCompile(`\b\d+(?:\.\d+)*\b`), "<num>"},
}

// Normalize replaces variable UUIDs, hex values (0x-prefixed or at least eight
// hex digits), paths, durations, ports and numbers, then collapses whitespace.
// Case and other wording are preserved so distinct failures remain
// distinguishable.
func Normalize(msg string) string {
	for _, rule := range normalizations {
		msg = rule.pattern.ReplaceAllString(msg, rule.replacement)
	}
	return strings.Join(strings.Fields(msg), " ")
}

// Fingerprint returns the first 16 hex characters of the normalized record hash.
func Fingerprint(component, code, msg string) string {
	sum := sha256.Sum256([]byte(component + "|" + code + "|" + Normalize(msg)))
	return hex.EncodeToString(sum[:8])
}
