package main

import (
	"encoding/json"
	"testing"
)

func TestOutcomeReasonSaysWhyAJobDidNotSucceed(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"rejection", `{"rejection":{"code":{"text":"precondition_failed"},"detail":{"text":"nothing to remove"}}}`, ": precondition_failed nothing to remove"},
		{"failed check", `{"verifications":{"items":[{"passed":true,"stderr_excerpt":{"text":"fine"}},{"passed":false,"stderr_excerpt":{"text":"still on disk"}}]}}`, ": still on disk"},
		{"nothing said", `{}`, ""},
	}
	for _, c := range cases {
		var ev jobEvidence
		if err := json.Unmarshal([]byte(c.body), &ev); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := outcomeReason(ev); got != c.want {
			t.Errorf("%s: outcomeReason = %q, want %q", c.name, got, c.want)
		}
	}
}
