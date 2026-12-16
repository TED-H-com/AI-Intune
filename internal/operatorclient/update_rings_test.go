package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func updateRingsFixture(now time.Time) operator.UpdateRingsResult {
	soak, version, checkin := 1, "2026.9.8", now.Add(-time.Minute)
	paused := now.Add(-time.Hour)
	active, latest := deploymentClientTestSummary(), deploymentClientTestSummary()
	return operator.UpdateRingsResult{
		SchemaVersion: operator.UpdateRingsSchemaVersion, Consistency: operator.UpdateReadConsistencyLive, EvaluatedAt: now,
		Rings: []operator.UpdateRingSummary{
			{
				Ring: "canary", Ordinal: 0, Paused: true, Revision: 2, UpdatedAt: paused, MemberCount: 1, ReportingCount: 1,
				Pause:             &operator.UpdateRingPause{PausedAt: paused, PausedBy: "admin", Reason: "gateway restarts"},
				ActiveDeployments: []operator.DeploymentSummary{active},
				LatestDeployment:  &latest,
			},
			{
				Ring: "stable", Ordinal: 1, SoakBusinessDays: &soak, Revision: 1, UpdatedAt: now.Add(-24 * time.Hour),
				ActiveDeployments: []operator.DeploymentSummary{},
			},
		},
		NoRing: []operator.UpdateRingMember{{
			MachineID: "m-2", DisplayName: "Lab PC", State: state.Online, Reporting: true,
			LastCheckinReceivedAt: &checkin, OpenClawVersion: &version, OpenClawReportedAt: &checkin,
		}},
	}
}

func updateRingFixture(now time.Time) operator.UpdateRingResult {
	rings := updateRingsFixture(now)
	return operator.UpdateRingResult{
		SchemaVersion: rings.SchemaVersion, Consistency: rings.Consistency, EvaluatedAt: now, Ring: rings.Rings[0],
		Members:           []operator.UpdateRingMember{{MachineID: "m-1", DisplayName: "Studio Mac", State: state.Online, Reporting: true}},
		RecentDeployments: []operator.DeploymentSummary{deploymentClientTestSummary()},
		NoRingCount:       1,
	}
}

func updateRingsClientRead(t *testing.T, path string, body []byte, cacheControl string, read func(*Client) error) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path || r.URL.RawQuery != "" {
			t.Errorf("request=%s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		if cacheControl != "" {
			w.Header().Set("Cache-Control", cacheControl)
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()
	return read(operatorClientForServer(t, server))
}

func TestUpdateRingsClientReadsWhatTheHubSends(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	body, err := json.Marshal(updateRingsFixture(now))
	if err != nil {
		t.Fatal(err)
	}
	var got operator.UpdateRingsResult
	if err := updateRingsClientRead(t, "/v1/operator/update-rings", body, "no-store", func(c *Client) (err error) {
		got, err = c.UpdateRings(t.Context())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(got.Rings) != 2 || got.Rings[0].Pause == nil || got.Rings[0].Pause.Reason != "gateway restarts" ||
		*got.Rings[1].SoakBusinessDays != 1 || len(got.NoRing) != 1 || *got.NoRing[0].OpenClawVersion != "2026.9.8" {
		t.Fatalf("got=%+v", got)
	}

	body, err = json.Marshal(updateRingFixture(now))
	if err != nil {
		t.Fatal(err)
	}
	var ring operator.UpdateRingResult
	if err := updateRingsClientRead(t, "/v1/operator/update-rings/canary", body, "no-store", func(c *Client) (err error) {
		ring, err = c.UpdateRing(t.Context(), "canary")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ring.Ring.Ring != "canary" || len(ring.Members) != 1 || ring.RecentDeployments[0].DeploymentID != "deployment-1" || ring.NoRingCount != 1 {
		t.Fatalf("ring=%+v", ring)
	}
	if _, err := (&Client{}).UpdateRing(t.Context(), "beta"); err == nil {
		t.Fatal("the client asked for a ring that does not exist")
	}
}

func TestUpdateRingsClientRefusesAnAnswerItCannotTrust(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	eleven, empty := 11, ""
	cases := map[string]func(*operator.UpdateRingsResult){
		"another schema":                  func(r *operator.UpdateRingsResult) { r.SchemaVersion = 2 },
		"another consistency":             func(r *operator.UpdateRingsResult) { r.Consistency = "cached" },
		"one ring":                        func(r *operator.UpdateRingsResult) { r.Rings = r.Rings[:1] },
		"rings out of order":              func(r *operator.UpdateRingsResult) { r.Rings[0], r.Rings[1] = r.Rings[1], r.Rings[0] },
		"null no_ring":                    func(r *operator.UpdateRingsResult) { r.NoRing = nil },
		"wrong ordinal":                   func(r *operator.UpdateRingsResult) { r.Rings[1].Ordinal = 2 },
		"soak on canary":                  func(r *operator.UpdateRingsResult) { r.Rings[0].SoakBusinessDays = r.Rings[1].SoakBusinessDays },
		"stable without soak":             func(r *operator.UpdateRingsResult) { r.Rings[1].SoakBusinessDays = nil },
		"soak out of range":               func(r *operator.UpdateRingsResult) { r.Rings[1].SoakBusinessDays = &eleven },
		"paused without a pause":          func(r *operator.UpdateRingsResult) { r.Rings[0].Pause = nil },
		"pause without paused":            func(r *operator.UpdateRingsResult) { r.Rings[0].Paused = false },
		"pause without a reason":          func(r *operator.UpdateRingsResult) { r.Rings[0].Pause.Reason = "" },
		"more reporting than members":     func(r *operator.UpdateRingsResult) { r.Rings[0].ReportingCount = 2 },
		"null active deployments":         func(r *operator.UpdateRingsResult) { r.Rings[1].ActiveDeployments = nil },
		"another ring's deployment":       func(r *operator.UpdateRingsResult) { r.Rings[0].ActiveDeployments[0].Channel = "stable" },
		"another ring's latest":           func(r *operator.UpdateRingsResult) { r.Rings[0].LatestDeployment.Channel = "stable" },
		"deployment without an id":        func(r *operator.UpdateRingsResult) { r.Rings[0].ActiveDeployments[0].DeploymentID = "" },
		"revision zero":                   func(r *operator.UpdateRingsResult) { r.Rings[0].Revision = 0 },
		"machine without an id":           func(r *operator.UpdateRingsResult) { r.NoRing[0].MachineID = "" },
		"machine listed twice":            func(r *operator.UpdateRingsResult) { r.NoRing = append(r.NoRing, r.NoRing[0]) },
		"empty OpenClaw version":          func(r *operator.UpdateRingsResult) { r.NoRing[0].OpenClawVersion = &empty },
		"OpenClaw version without report": func(r *operator.UpdateRingsResult) { r.NoRing[0].OpenClawReportedAt = nil },
		"evaluation time outside UTC": func(r *operator.UpdateRingsResult) {
			r.EvaluatedAt = now.In(time.FixedZone("x", 3600))
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			result := updateRingsFixture(now)
			mutate(&result)
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if err := updateRingsClientRead(t, "/v1/operator/update-rings", body, "no-store", func(c *Client) error {
				_, err := c.UpdateRings(t.Context())
				return err
			}); err == nil {
				t.Fatal("the client accepted an answer that contradicts itself")
			}
		})
	}
	ringCases := map[string]func(*operator.UpdateRingResult){
		"another ring":                func(r *operator.UpdateRingResult) { r.Ring.Ring = "stable" },
		"member count off":            func(r *operator.UpdateRingResult) { r.Ring.MemberCount = 2 },
		"null members":                func(r *operator.UpdateRingResult) { r.Members = nil; r.Ring.MemberCount = 0; r.Ring.ReportingCount = 0 },
		"null recent deployments":     func(r *operator.UpdateRingResult) { r.RecentDeployments = nil },
		"another ring's past rollout": func(r *operator.UpdateRingResult) { r.RecentDeployments[0].Channel = "stable" },
		"negative no-ring count":      func(r *operator.UpdateRingResult) { r.NoRingCount = -1 },
	}
	for name, mutate := range ringCases {
		t.Run("ring "+name, func(t *testing.T) {
			result := updateRingFixture(now)
			mutate(&result)
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if err := updateRingsClientRead(t, "/v1/operator/update-rings/canary", body, "no-store", func(c *Client) error {
				_, err := c.UpdateRing(t.Context(), "canary")
				return err
			}); err == nil {
				t.Fatal("the client accepted a ring answer that contradicts itself")
			}
		})
	}
	body, _ := json.Marshal(updateRingsFixture(now))
	if err := updateRingsClientRead(t, "/v1/operator/update-rings", body, "", func(c *Client) error {
		_, err := c.UpdateRings(t.Context())
		return err
	}); err == nil {
		t.Fatal("the client accepted an update rings answer that a cache may keep")
	}
	extra := strings.Replace(string(body), `"schema_version":1`, `"schema_version":1,"surprise":true`, 1)
	if err := updateRingsClientRead(t, "/v1/operator/update-rings", []byte(extra), "no-store", func(c *Client) error {
		_, err := c.UpdateRings(t.Context())
		return err
	}); err == nil || !strings.Contains(err.Error(), "older than the Hub") {
		t.Fatalf("unknown field err=%v", err)
	}
}
