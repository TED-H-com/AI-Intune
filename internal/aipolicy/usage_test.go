package aipolicy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUsageProjectionEndpoint(t *testing.T) {
	var role Role
	role.Requirements.Usage.ClaudeCodeMetrics = true
	raw := ClaudeTarget(&role).Values["env.OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"]
	var endpoint string
	if err := json.Unmarshal(raw, &endpoint); err != nil || endpoint != "http://"+UsageReceiverAddr+UsageReceiverPath {
		t.Fatalf("unexpected metrics endpoint %s", raw)
	}
}

func TestUsageModelNormalization(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"claude-opus-5-5", "claude-opus-5-5"},
		{"Claude-Opus-5-5", "claude-opus-5-5"},
		{"claude-fable-5-2", "claude-fable-5-2"},
		{"claude-sonnet-4-5-20250929", "claude-sonnet-4-5-20250929"},
		{"claude-opus-4-6[1m]", "claude-opus-4-6[1m]"},
		{"claude-opus-4-6[1M]", "claude-opus-4-6[1m]"},
		{"claude-3-5-sonnet-20241022", "claude-3-5-sonnet-20241022"},
		{"claude-3-opus-20240229", "claude-3-opus-20240229"},
		{"claude-10-12-haiku", "claude-10-12-haiku"},
		{"claude-5-fable", "claude-5-fable"},
		{"us.anthropic.claude-sonnet-4-5-20250929-v1:0", "claude-sonnet-4-5-20250929"},
		{"global.anthropic.claude-haiku-4-5-v1:0", "claude-haiku-4-5"},
		{"anthropic.claude-3-5-sonnet-20241022-v2:0", "claude-3-5-sonnet-20241022"},
		{"claude-sonnet-4-5@20250929", "claude-sonnet-4-5-20250929"},
		{"EU.ANTHROPIC.CLAUDE-OPUS-5", "claude-opus-5"},
		{"apac.anthropic.claude-fable-5@20261229-v123:456", "claude-fable-5-20261229"},
		{"claude-opus-5-5-v2:0", "claude-opus-5-5"},
		{"", "other"},
		{"other", "other"},
		{"gpt-5", "other"},
		{"claude-instant-1", "other"},
		{"claude-opus", "other"},
		{"claude-opus-123", "other"},
		{"claude-opus-5-5-2025", "other"},
		{"claude-opus-5-5 ", "other"},
		{"xx.anthropic.claude-opus-5-5", "other"},
		{"claude-opus-5-5[2m]", "other"},
		{"claude-3-5-sonnet-v2@20241022", "other"},
		{"claude-3-opus[1m]", "other"},
		{"claude-haiku-4-v1234:0", "other"},
		{strings.Repeat("x", 300), "other"},
		{"claude-\u043epus-5-5", "other"},
	} {
		got := NormalizeUsageModel(tc.raw)
		if got != tc.want || !ValidUsageModel(got) || NormalizeUsageModel(got) != got {
			t.Errorf("NormalizeUsageModel(%q) = %q, want stable valid %q", tc.raw, got, tc.want)
		}
		if ValidUsageModel(tc.raw) != (tc.raw == tc.want) {
			t.Errorf("unexpected raw validity for %q", tc.raw)
		}
	}
}

func TestUsageSessionRef(t *testing.T) {
	const digits = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		ref  string
		want bool
	}{
		{"", true},
		{"hmac:" + digits, true},
		{"hmac:" + strings.ToUpper(digits), false},
		{"hmac:" + digits[:31], false},
		{"hmac:" + digits + "0", false},
		{"sha256:" + digits, false},
		{"hmac:" + digits[:31] + "g", false},
	} {
		if ValidUsageSessionRef(tc.ref) != tc.want {
			t.Errorf("ValidUsageSessionRef(%q) should be %t", tc.ref, tc.want)
		}
	}
}
