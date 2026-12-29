package operatorclient

import (
	"encoding/json"
	"testing"
)

func TestAIPolicyStrictResponses(t *testing.T) {
	for _, raw := range []string{
		`{"machines":[],"extra":true}`,
		`{"machines":[],"machines":[]}`,
		`{"Machines":[]}`,
		`{"machines":[{"machine_id":"m","display_name":"m","effective":{"role":"","revision":0,"digest":"","source":"none","scope_id":"","assignment_revision":0},"delivered":{"state":"other"}}]}`,
		`{"machines":[{"machine_id":"m","display_name":"m","effective":{"role":"","revision":0,"digest":"","source":"none","scope_id":"","assignment_revision":0},"delivered":{"state":"none","extra":true}}]}`,
	} {
		if _, err := complianceClientServer(t, json.RawMessage(raw)).AIPolicyReport(t.Context(), ""); err == nil {
			t.Fatal("invalid policy report accepted")
		}
	}
	if _, err := complianceClientServer(t, json.RawMessage(`{"signing":{"state":"configured","public_key":"invalid"},"roles":[],"assignments":[]}`)).AIRoles(t.Context()); err == nil {
		t.Fatal("invalid signing state accepted")
	}
}
