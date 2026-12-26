package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Exercise each parser and the real View-only list. Stop at the first device
// operation so that even write commands can prove their target without applying.
func TestMachineCommandsResolveExactNames(t *testing.T) {
	for _, args := range [][]string{
		{"lifecycle"}, {"assigned-user", "--user", "none", "--confirm-name", "sample-host-1"},
		{"channel", "--set", "stable", "--confirm-name", "sample-host-1"},
		{"identity", "--preview"}, {"notes", "--set", "sample", "--preview"}, {"rename", "--set", "sample-host-2", "--preview"},
		{"actions"}, {"credential"}, {"credential", "--rotate", "--preview"}, {"credential", "--revoke", "--preview"},
		{"readiness"}, {"timeline"}, {"data"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := identityHub(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/operator/machines" && r.Method == "GET" {
					f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.View))
					return
				}
				if !strings.HasPrefix(r.URL.Path, "/v1/operator/machines/"+f.machine.id+"/") {
					t.Errorf("unresolved target in %s", r.URL.Path)
				}
				writeErr(w, http.StatusConflict, "TARGET_CHECK", "Target checked.")
			}))
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			err := runMachineCommandWithDeps(t.Context(), append(args, "--machine", "sample-host-1", "--hub-url", base), io.Discard, io.Discard, deps)
			var api *operatorclient.APIError
			if !errors.As(err, &api) || api.Code != "TARGET_CHECK" {
				t.Errorf("device route not reached: %v", err)
			}
		})
	}
}

func TestMachineTargetRefusals(t *testing.T) {
	for _, mode := range []string{"http", "db"} {
		t.Run(mode, func(t *testing.T) {
			path, _ := directDBFixture(t)
			st, err := openExisting(path)
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{}
			for i := 0; i < operator.MaxMachineReadLimit+1; i++ {
				id := fmt.Sprintf("sample-id-%03d", i)
				if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: "sample-host-1", OS: "linux", CreatedAt: time.Now().UTC()}); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
			if err := st.RetireMachine(ids[1], time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			deps := productionMachineCommandDeps()
			flags := []string{"--db", path}
			if mode == "db" {
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				deps.verifyHubStopped = func(context.Context, string) error { return nil }
			} else {
				defer st.Close()
				mux := http.NewServeMux()
				(&hub{store: st}).operatorRoutes(mux)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/v1/operator/machines" {
						t.Errorf("unexpected operation %s", r.URL.Path)
					}
					mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.View))
				}))
				defer server.Close()
				var base string
				base, deps = machineHTTPTestDeps(t, server)
				flags = []string{"--hub-url", base}
			}
			for _, cmd := range [][]string{
				{"lifecycle", "--machine", "sample-host-1"},
				{"identity", "--preview", "--machine", "sample-host-1"},
				{"lifecycle", "--machine", "Sample-host-1"},
				{"lifecycle", "--machine", "sample-host"},
			} {
				target := cmd[len(cmd)-1]
				err := runMachineCommandWithDeps(t.Context(), append(cmd, flags...), io.Discard, io.Discard, deps)
				if err == nil {
					t.Fatal("accepted ambiguous or missing machine")
				}
				if target == "sample-host-1" {
					for _, id := range ids {
						if !strings.Contains(err.Error(), id) {
							t.Errorf("%s missing %s in ambiguous name refusal", cmd[0], id)
							break
						}
					}
				} else if !strings.Contains(err.Error(), "clawctl-hub machines list") {
					t.Errorf("missing device list command: %v", err)
				}
			}
		})
	}
}

func TestMachineTargetIDsAndNames(t *testing.T) {
	for _, tc := range []struct {
		name, target, want string
	}{
		{"unknown ID", strings.Repeat("a", 32), ""},
		{"name shaped like an ID", strings.Repeat("b", 32), "sample-id-1"},
		{"ID matching another name", "sample-id-1", "sample-id-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := identityHub(t)
			for _, m := range []store.Machine{
				{MachineID: "sample-id-1", DisplayName: strings.Repeat("b", 32)},
				{MachineID: "sample-id-2", DisplayName: "sample-id-1"},
			} {
				m.OS, m.CreatedAt = "linux", time.Now().UTC()
				if err := f.store.UpsertMachine(m); err != nil {
					t.Fatal(err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.View))
			}))
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			var out strings.Builder
			err := runMachineCommandWithDeps(t.Context(), []string{"lifecycle", "--machine", tc.target, "--hub-url", base}, &out, io.Discard, deps)
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), "clawctl-hub machines list") {
					t.Errorf("missing device list command: %v", err)
				}
			} else if err != nil || !strings.Contains(out.String(), "("+terminalSafe(tc.want)+")") {
				t.Errorf("expected %s, got %q, %v", tc.want, out.String(), err)
			}
		})
	}
}
