package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAIPolicyReportValid(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	other := "sha256:" + strings.Repeat("b", 64)
	cases := []struct {
		name string
		r    AIPolicyReport
		want bool
	}{
		{"none", AIPolicyReport{State: AIPolicyStateNone}, true},
		{"active", AIPolicyReport{Digest: d, State: AIPolicyStateActive}, true},
		{"monitor only", AIPolicyReport{Digest: d, State: AIPolicyStateMonitorOnly}, true},
		{"expired", AIPolicyReport{Digest: d, State: AIPolicyStateExpired}, true},
		{"revoked", AIPolicyReport{Digest: d, State: AIPolicyStateRevoked}, true},
		{"rejected", AIPolicyReport{Digest: d, State: AIPolicyStateRejected, Error: "signature_invalid", RejectedDigest: other}, true},
		{"rejected without a previous envelope", AIPolicyReport{State: AIPolicyStateRejected, Error: "key_mismatch", RejectedDigest: other}, true},
		{"empty state", AIPolicyReport{}, false},
		{"unknown state", AIPolicyReport{State: "applied"}, false},
		{"active with error", AIPolicyReport{Digest: d, State: AIPolicyStateActive, Error: "expired"}, false},
		{"active with rejected digest", AIPolicyReport{Digest: d, State: AIPolicyStateActive, RejectedDigest: other}, false},
		{"rejected without code", AIPolicyReport{State: AIPolicyStateRejected, RejectedDigest: other}, false},
		{"rejected with unknown code", AIPolicyReport{State: AIPolicyStateRejected, Error: "boom", RejectedDigest: other}, false},
		{"rejected without digest", AIPolicyReport{State: AIPolicyStateRejected, Error: "expired"}, false},
		{"digest without prefix", AIPolicyReport{Digest: strings.Repeat("a", 64), State: AIPolicyStateActive}, false},
		{"digest upper case", AIPolicyReport{Digest: "sha256:" + strings.Repeat("A", 64), State: AIPolicyStateActive}, false},
		{"rejected digest short", AIPolicyReport{State: AIPolicyStateRejected, Error: "expired", RejectedDigest: "sha256:abc"}, false},
	}
	for _, c := range cases {
		if got := c.r.Valid(); got != c.want {
			t.Errorf("%s: Valid() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAIPolicyFieldsAreOmittedWhenUnset(t *testing.T) {
	b, err := json.Marshal(Checkin{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "ai_policy") {
		t.Fatalf("a check-in without AI policy fields carries them: %s", b)
	}
	b, err = json.Marshal(CheckinResponse{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "ai_policy") {
		t.Fatalf("a check-in response without an envelope carries one: %s", b)
	}
	b, err = json.Marshal(Checkin{AIPolicyV1: true, AIPolicy: &AIPolicyReport{State: AIPolicyStateNone}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"ai_policy_v1":true`) || !strings.Contains(string(b), `"ai_policy":{"state":"none"}`) {
		t.Fatalf("check-in AI policy fields: %s", b)
	}
}
