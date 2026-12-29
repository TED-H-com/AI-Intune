package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func TestCredentialFailureCLI(t *testing.T) {
	for _, tc := range []struct{ source, label string }{
		{"claude-automation", "Saved sign-in invalid"},
		{"provider", "Last request failed"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			f := observedOperatorFixture(t)
			id := f.machine.id
			if err := f.store.SaveFleetReadinessProfile(model.FleetReadinessProfile{ExpectedCLIs: []string{"claude"}}); err != nil {
				t.Fatal(err)
			}
			config, err := f.store.EffectiveReadinessConfig(id)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Add(-time.Second)
			no := false
			if err := f.store.RecordObservation(id, model.ObservationBatch{
				SchemaVersion: model.SchemaVersion, MeasuredAt: now,
				CLITools:    []model.CLITool{{Name: "claude"}},
				Credentials: []model.Credential{{Provider: "claude", Status: model.CredFailed, Source: tc.source}},
				AuthHealth:  []model.AuthHealth{{CLI: "claude", Slot: 1, Status: "unknown"}},
				Readiness:   &model.ReadinessFacts{Config: config, SignedIn: map[string]*bool{"claude": &no}},
			}, now); err != nil {
				t.Fatal(err)
			}
			ui, err := web.New(f.store, "")
			if err != nil {
				t.Fatal(err)
			}
			ui.Routes(f.mux)
			client, _ := operatorClientForMuxWithoutListener(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				f.mux.ServeHTTP(w, operatorauth.WithPrincipal(r, boundaryPrincipal(operatorauth.View)))
			}), "http://100.64.0.9:8787")
			var out bytes.Buffer
			check := func(name string, err error) {
				t.Helper()
				if err != nil || !strings.Contains(out.String(), tc.label) {
					t.Errorf("%s missing %q, err=%v", name, tc.label, err)
				}
				if tc.source == "claude-automation" && (strings.Contains(out.String(), "request failed") ||
					(name == "signins" || name == "machine readiness") && !strings.Contains(out.String(), operator.SavedSigninStep)) {
					t.Errorf("%s gave the wrong recovery guidance", name)
				}
				out.Reset()
			}
			evidence, err := client.MachineEvidence(t.Context(), id, 0)
			if err != nil {
				t.Fatal(err)
			}
			check("machines evidence", writeMachineEvidence(&out, evidence, false, "HTTP"))
			changes, err := client.Changes(t.Context(), operator.ChangeListRequest{MachineID: id, Kinds: []string{operator.ChangeKindCredential}})
			if err != nil {
				t.Fatal(err)
			}
			check("report changes", writeReportChanges(&out, changes, false, "HTTP"))
			groups, err := client.Signins(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			check("signins", writeSignins(&out, groups))
			readiness, err := client.MachineReadiness(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			check("machine readiness", writeMachineReadiness(&out, readiness))
			// Only the two saved-file sources leave the Hub.
			want := ""
			if tc.source == "claude-automation" {
				want = `"failure_source":"claude-automation"`
			}
			for _, path := range []string{"/v1/operator/machines/" + id + "/evidence", "/v1/operator/changes?kind=credential"} {
				rec := operatorRequest(t, f.mux, http.MethodGet, path, "", "")
				body := rec.Body.String()
				if rec.Code != http.StatusOK || want == "" && strings.Contains(body, `"failure_source"`) || want != "" && !strings.Contains(body, want) {
					t.Errorf("%s failure_source = %v, want %q", path, strings.Contains(body, `"failure_source"`), want)
				}
			}
		})
	}
}
