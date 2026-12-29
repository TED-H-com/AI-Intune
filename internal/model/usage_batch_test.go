package model

import (
	"fmt"
	"testing"
	"time"
)

func TestValidUsageReceiver(t *testing.T) {
	for s, want := range map[string]bool{
		"off": true, "listening": true, "unavailable": true,
		"": false, "Listening": false, "on": false,
	} {
		if ValidUsageReceiver(s) != want {
			t.Errorf("ValidUsageReceiver(%q) should be %t", s, want)
		}
	}
}

func TestUsageBatchDigest(t *testing.T) {
	b := UsageBatch{
		Schema: UsageBatchSchema, Source: UsageSourceClaudeCode, BatchSeq: 1767000000123,
		Records: []UsageWindow{{
			WindowStart: "2026-12-29T07:00:00Z", Model: "claude-opus-5-5",
			SessionRef:    "hmac:00000000000000000000000000000000",
			InputUncached: 100, CacheRead: 40, CacheWrite: 10, Output: 25,
		}},
	}
	const want = "sha256:18741324b74875a4b5a25a4f7c397a2dd4178a65747421ad7655cb8feec32c4e"
	if got := b.Digest(); got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
	b.Records = append(b.Records, UsageWindow{WindowStart: "2026-12-29T07:01:00Z", Model: "other", Output: 1})
	before := b.Digest()
	b.Records[0], b.Records[1] = b.Records[1], b.Records[0]
	if b.Digest() == before {
		t.Fatal("digest ignored record order")
	}
}

func checkUsageError(t *testing.T, err error, code, message string) {
	t.Helper()
	got, ok := err.(*UsageBatchError)
	if !ok || got.Code != code || got.Message != message {
		t.Errorf("got %v, want %s: %s", err, code, message)
	}
}

func TestUsageBatchCheckShape(t *testing.T) {
	const schemaMessage = "Send schema usage-batch/v1 with source claude-code-otel."
	const sizeMessage = "Send at most 500 records and 256 KiB in one batch."
	for _, tc := range []struct {
		schema, source string
		seq            int64
		n              int
		code, message  string
	}{
		{"wrong", UsageSourceClaudeCode, 1, 501, "SCHEMA_UNSUPPORTED", schemaMessage},
		{UsageBatchSchema, "wrong", 1, 1, "SCHEMA_UNSUPPORTED", schemaMessage},
		{UsageBatchSchema, UsageSourceClaudeCode, 0, 0, "WINDOW_INVALID", "Send at least one record."},
		{UsageBatchSchema, UsageSourceClaudeCode, 1, 501, "BATCH_TOO_LARGE", sizeMessage},
		{UsageBatchSchema, UsageSourceClaudeCode, 0, 501, "BATCH_TOO_LARGE", sizeMessage},
		{UsageBatchSchema, UsageSourceClaudeCode, 0, 1, "BAD_REQUEST", "Set batch_seq to a positive integer."},
		{UsageBatchSchema, UsageSourceClaudeCode, -1, 1, "BAD_REQUEST", "Set batch_seq to a positive integer."},
	} {
		b := UsageBatch{Schema: tc.schema, Source: tc.source, BatchSeq: tc.seq, Records: make([]UsageWindow, tc.n)}
		checkUsageError(t, b.CheckShape(), tc.code, tc.message)
	}
	b := UsageBatch{Schema: UsageBatchSchema, Source: UsageSourceClaudeCode, BatchSeq: 1, Records: make([]UsageWindow, 500)}
	if err := b.CheckShape(); err != nil {
		t.Fatal(err)
	}
}

func TestUsageBatchCheckRecords(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	first := UsageWindow{WindowStart: "2026-12-29T12:00:00Z", Model: "claude-opus-5-5", Output: 1}
	second := first
	second.SessionRef = "hmac:0123456789abcdef0123456789abcdef"
	third := first
	third.Model = "other"
	b := UsageBatch{Records: []UsageWindow{first, second, third}}
	if err := b.CheckRecords(now); err != nil {
		t.Fatal(err)
	}

	const minute = "window_start must be a UTC minute such as 2026-01-01T00:00:00Z"
	for _, tc := range []struct{ start, reason string }{
		{"invalid-time", minute},
		{"2026-12-29T12:00:00+00:00", minute},
		{"2026-12-29T12:00:00.000Z", minute},
		{"2026-12-29T12:00:00.1Z", minute},
		{"2026-12-29T12:00:30Z", minute},
		{"2026-12-29T12:05:00Z", ""},
		{"2026-12-29T12:06:00Z", "window_start is more than 5 minutes after the Hub clock"},
		{"2026-12-21T12:00:00Z", ""},
		{"2026-12-21T11:59:00Z", "window_start is more than 8 days before the Hub clock"},
	} {
		r := second
		r.WindowStart = tc.start
		err := (UsageBatch{Records: []UsageWindow{first, r}}).CheckRecords(now)
		if tc.reason == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.start, err)
			}
		} else {
			checkUsageError(t, err, "WINDOW_INVALID", "records[1]: "+tc.reason+".")
		}
	}

	for i := range 4 {
		for _, n := range []int64{-1, 0, 1_000_000_000_000, 1_000_000_000_001} {
			r := second
			r.Output = 0
			counts := []*int64{&r.InputUncached, &r.CacheRead, &r.CacheWrite, &r.Output}
			*counts[i] = n
			err := (UsageBatch{Records: []UsageWindow{first, r}}).CheckRecords(now)
			switch n {
			case 0:
				checkUsageError(t, err, "WINDOW_INVALID", "records[1]: at least one token count must be above 0.")
			case 1_000_000_000_000:
				if err != nil {
					t.Errorf("count %d: %v", i, err)
				}
			default:
				checkUsageError(t, err, "WINDOW_INVALID", "records[1]: each token count must be from 0 to 1000000000000.")
			}
		}
	}

	bad := second
	bad.Model, bad.SessionRef = "submitted-model", "submitted-session"
	b.Records = []UsageWindow{first, bad, {}}
	checkUsageError(t, b.CheckRecords(now), "WINDOW_INVALID", "records[1]: model must be a Claude model identifier or other.")
	b.Records[1].Model = second.Model
	checkUsageError(t, b.CheckRecords(now), "WINDOW_INVALID", "records[1]: session_ref must be empty or hmac: and 32 lower-case hex digits.")

	for i, r := range []UsageWindow{first, second} {
		r.Output++
		b.Records = []UsageWindow{first, second, third, r}
		checkUsageError(t, b.CheckRecords(now), "WINDOW_INVALID",
			fmt.Sprintf("records[3]: repeats the window_start, model and session_ref of records[%d].", i))
	}
}
