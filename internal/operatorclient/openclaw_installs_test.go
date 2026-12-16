package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func openClawInstallsFixture(now time.Time) operator.OpenClawInstallsResult {
	version, node, channel, found := "2026.9.8", "24.15.0", "canary", true
	received, measured, finished := now.Add(-time.Minute), now.Add(-2*time.Minute), now.Add(-time.Hour)
	return operator.OpenClawInstallsResult{
		SchemaVersion: operator.OpenClawInstallsSchemaVersion,
		EvaluatedAt:   now, ActiveMachines: 2, VersionKnown: 1, ManagedReleases: 1,
		Versions: []operator.OpenClawVersionCount{{Version: version, Machines: 1}},
		Items: []operator.OpenClawInstallRecord{
			{
				MachineID: "m-1", DisplayName: "Studio Mac", Channel: &channel, State: operator.OpenClawInstallReported,
				GatewayUnitFound: &found, Version: &version, Release: operator.OpenClawReleaseAIIntune, NodeVersion: &node,
				MeasuredAt: &measured, ReceivedAt: &received,
				LastSucceededJob: &operator.OpenClawSucceededJob{JobID: "job-1", FinishedAt: &finished},
			},
			{MachineID: "m-2", DisplayName: "Lab PC", State: operator.OpenClawInstallNoReport, Release: operator.OpenClawReleaseUnknown},
		},
	}
}

func openClawInstallsClientRead(t *testing.T, body []byte, cacheControl string) (operator.OpenClawInstallsResult, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/operator/openclaw-installs" || r.URL.RawQuery != "" {
			t.Errorf("request=%s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		if cacheControl != "" {
			w.Header().Set("Cache-Control", cacheControl)
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()
	return operatorClientForServer(t, server).OpenClawInstalls(t.Context())
}

func TestOpenClawInstallsClientReadsWhatTheHubSends(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	body, err := json.Marshal(openClawInstallsFixture(now))
	if err != nil {
		t.Fatal(err)
	}
	got, err := openClawInstallsClientRead(t, body, "no-store")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 || got.Items[0].LastSucceededJob == nil || got.Items[0].LastSucceededJob.JobID != "job-1" ||
		*got.Items[0].Version != "2026.9.8" || got.Items[1].ReceivedAt != nil || !got.EvaluatedAt.Equal(now) {
		t.Fatalf("got=%+v", got)
	}
}

func TestOpenClawInstallsClientRefusesAnAnswerItCannotTrust(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	other := "2026.1.1"
	empty := ""
	missing := false
	cases := map[string]func(*operator.OpenClawInstallsResult){
		"another schema":                      func(r *operator.OpenClawInstallsResult) { r.SchemaVersion = 2 },
		"null item list":                      func(r *operator.OpenClawInstallsResult) { r.Items = nil; r.ActiveMachines = 0 },
		"null version list":                   func(r *operator.OpenClawInstallsResult) { r.Versions = nil },
		"machine count that does not match":   func(r *operator.OpenClawInstallsResult) { r.ActiveMachines = 3 },
		"unknown state":                       func(r *operator.OpenClawInstallsResult) { r.Items[0].State = "maybe" },
		"unknown release":                     func(r *operator.OpenClawInstallsResult) { r.Items[0].Release = "vendor" },
		"no report with a version":            func(r *operator.OpenClawInstallsResult) { r.Items[1].Version = &other },
		"reported without gateway_unit_found": func(r *operator.OpenClawInstallsResult) { r.Items[0].GatewayUnitFound = nil },
		"no report with gateway_unit_found":   func(r *operator.OpenClawInstallsResult) { r.Items[1].GatewayUnitFound = &missing },
		"no report with a received time":      func(r *operator.OpenClawInstallsResult) { r.Items[1].ReceivedAt = &now },
		"reported without a received time":    func(r *operator.OpenClawInstallsResult) { r.Items[0].ReceivedAt = nil },
		"empty version":                       func(r *operator.OpenClawInstallsResult) { r.Items[0].Version = &empty },
		"version count off":                   func(r *operator.OpenClawInstallsResult) { r.VersionKnown = 2 },
		"managed count off":                   func(r *operator.OpenClawInstallsResult) { r.ManagedReleases = 0 },
		"per-version count off":               func(r *operator.OpenClawInstallsResult) { r.Versions[0].Machines = 2 },
		"job without an id":                   func(r *operator.OpenClawInstallsResult) { r.Items[0].LastSucceededJob.JobID = "" },
		"machine without an id":               func(r *operator.OpenClawInstallsResult) { r.Items[0].MachineID = "" },
		"evaluation time outside UTC": func(r *operator.OpenClawInstallsResult) {
			r.EvaluatedAt = now.In(time.FixedZone("x", 3600))
		},
		"received time outside UTC": func(r *operator.OpenClawInstallsResult) {
			local := now.In(time.FixedZone("x", -7200))
			r.Items[0].ReceivedAt = &local
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			result := openClawInstallsFixture(now)
			mutate(&result)
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := openClawInstallsClientRead(t, body, "no-store"); err == nil {
				t.Fatal("the client accepted an answer that contradicts itself")
			}
		})
	}
	body, _ := json.Marshal(openClawInstallsFixture(now))
	if _, err := openClawInstallsClientRead(t, body, ""); err == nil {
		t.Fatal("the client accepted an OpenClaw installs answer that a cache may keep")
	}
	extra := strings.Replace(string(body), `"schema_version":1`, `"schema_version":1,"surprise":true`, 1)
	if _, err := openClawInstallsClientRead(t, []byte(extra), "no-store"); err == nil ||
		!strings.Contains(err.Error(), "older than the Hub") {
		t.Fatalf("unknown field err=%v", err)
	}
}
