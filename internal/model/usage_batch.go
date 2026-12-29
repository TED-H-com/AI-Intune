package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

const (
	UsageReceiverOff         = "off"
	UsageReceiverListening   = "listening"
	UsageReceiverUnavailable = "unavailable"
)

func ValidUsageReceiver(s string) bool {
	return s == UsageReceiverOff || s == UsageReceiverListening || s == UsageReceiverUnavailable
}

const (
	UsageBatchSchema      = "usage-batch/v1"
	UsageSourceClaudeCode = "claude-code-otel"
	UsageBatchMaxRecords  = 500
	UsageBatchMaxBytes    = 256 << 10
	UsageCountMax         = 1_000_000_000_000
)

// API codes of the usage batch route.
const (
	ErrUsageSchemaUnsupported = "SCHEMA_UNSUPPORTED"
	ErrUsageBatchTooLarge     = "BATCH_TOO_LARGE"
	ErrUsageWindowInvalid     = "WINDOW_INVALID"
	ErrUsageDigestConflict    = "DIGEST_CONFLICT"
)

const UsageBatchSizeMessage = "Send at most 500 records and 256 KiB in one batch."

// UsageBatch is one upload of closed usage windows from one source.
type UsageBatch struct {
	Schema   string        `json:"schema"`
	Source   string        `json:"source"`
	BatchSeq int64         `json:"batch_seq"`
	Records  []UsageWindow `json:"records"`
}

// UsageWindow is the token count of one model and session in one UTC minute.
type UsageWindow struct {
	WindowStart   string `json:"window_start"`
	Model         string `json:"model"`
	SessionRef    string `json:"session_ref"`
	InputUncached int64  `json:"input_uncached"`
	CacheRead     int64  `json:"cache_read"`
	CacheWrite    int64  `json:"cache_write"`
	Output        int64  `json:"output"`
}

// UsageBatchReceipt is the Hub's answer to a stored or replayed batch.
type UsageBatchReceipt struct {
	BatchSeq   int64  `json:"batch_seq"`
	Records    int    `json:"records"`
	ReceivedAt string `json:"received_at"`
}

// UsageBatchError is a refused batch with its API code.
type UsageBatchError struct{ Code, Message string }

func (e *UsageBatchError) Error() string { return e.Code + ": " + e.Message }

// Digest is "sha256:" and the hex SHA-256 of json.Marshal(b).
func (b UsageBatch) Digest() string {
	raw, _ := json.Marshal(b)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

// CheckShape checks everything except the records' contents.
func (b UsageBatch) CheckShape() error {
	switch {
	case b.Schema != UsageBatchSchema || b.Source != UsageSourceClaudeCode:
		return &UsageBatchError{ErrUsageSchemaUnsupported, "Send schema usage-batch/v1 with source claude-code-otel."}
	case len(b.Records) == 0:
		return &UsageBatchError{ErrUsageWindowInvalid, "Send at least one record."}
	case len(b.Records) > UsageBatchMaxRecords:
		return &UsageBatchError{ErrUsageBatchTooLarge, UsageBatchSizeMessage}
	case b.BatchSeq < 1:
		return &UsageBatchError{"BAD_REQUEST", "Set batch_seq to a positive integer."}
	}
	return nil
}

// CheckRecords checks each record against the Hub clock.
func (b UsageBatch) CheckRecords(now time.Time) error {
	type windowKey struct{ start, model, session string }
	seen := make(map[windowKey]int, len(b.Records))
	for i, r := range b.Records {
		invalid := func(reason string) error {
			return &UsageBatchError{ErrUsageWindowInvalid, fmt.Sprintf("records[%d]: %s.", i, reason)}
		}
		t, err := time.Parse(time.RFC3339, r.WindowStart)
		switch {
		case err != nil || t.UTC().Format(time.RFC3339) != r.WindowStart || t.Second() != 0 || t.Nanosecond() != 0:
			return invalid("window_start must be a UTC minute such as 2026-01-01T00:00:00Z")
		case t.After(now.Add(5 * time.Minute)):
			return invalid("window_start is more than 5 minutes after the Hub clock")
		case t.Before(now.Add(-8 * 24 * time.Hour)):
			return invalid("window_start is more than 8 days before the Hub clock")
		}
		for _, count := range [...]int64{r.InputUncached, r.CacheRead, r.CacheWrite, r.Output} {
			if count < 0 || count > UsageCountMax {
				return invalid("each token count must be from 0 to 1000000000000")
			}
		}
		switch {
		case r.InputUncached == 0 && r.CacheRead == 0 && r.CacheWrite == 0 && r.Output == 0:
			return invalid("at least one token count must be above 0")
		case !aipolicy.ValidUsageModel(r.Model):
			return invalid("model must be a Claude model identifier or other")
		case !aipolicy.ValidUsageSessionRef(r.SessionRef):
			return invalid("session_ref must be empty or hmac: and 32 lower-case hex digits")
		}
		key := windowKey{r.WindowStart, r.Model, r.SessionRef}
		if j, ok := seen[key]; ok {
			return invalid(fmt.Sprintf("repeats the window_start, model and session_ref of records[%d]", j))
		}
		seen[key] = i
	}
	return nil
}
