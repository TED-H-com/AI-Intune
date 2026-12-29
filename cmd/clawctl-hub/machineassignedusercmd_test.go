package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
)

func TestMachineAssignedUserLocalAccount(t *testing.T) {
	f := newJobsFixture(t, "Alpha")
	account, err := f.store.CreateFirstAdmin("sample-user", usersPassword)
	if err != nil {
		t.Fatal(err)
	}
	(&hub{store: f.store}).operatorRoutes(f.mux)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		permission := operatorauth.View
		if r.Method == http.MethodPut {
			permission = operatorauth.Admin
		}
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, permission))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	deps.discoverHubURL = func() (string, error) { return base, nil }
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"assigned-user", "--machine", "Alpha", "--user", "local:" + account.AccountID, "--confirm-name", "Alpha"}, `"Alpha": assigned user "sample-user"; revision=1;`},
		{[]string{"show", "Alpha"}, `assigned user: "sample-user" (revision 1)`},
		{[]string{"assigned-user", "--machine", "Alpha", "--user", "none", "--confirm-name", "Alpha"}, `"Alpha": assigned user unassigned; revision=2;`},
		{[]string{"show", "Alpha"}, "assigned user: unassigned (revision 2)"},
	} {
		var out bytes.Buffer
		if err := runMachineCommandWithDeps(t.Context(), tc.args, &out, io.Discard, deps); err != nil {
			t.Fatalf("%s: %v", tc.args[0], err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Fatalf("missing %q in %q", tc.want, out.String())
		}
	}
}

func TestMachineAssignedUserRejectsInvalidLocalID(t *testing.T) {
	id := strings.Repeat("a", 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/operator/machines/"+id+"/assigned-user" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("ETag", `"assigned-user-revision-1"`)
		writeJSON(w, http.StatusOK, operatorclient.MachineAssignedUserResponse{
			MachineID: id, DisplayName: "Alpha", Revision: 1,
			PreviousUserID: "local:invalid", PreviousUserLogin: "sample-user",
			UserID: "local:invalid", UserLogin: "sample-user",
		})
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	var out bytes.Buffer
	args := []string{"assigned-user", "--hub-url", base, "--machine", id, "--user", "none", "--confirm-name", "Alpha"}
	err := runMachineCommandWithDeps(t.Context(), args, &out, io.Discard, deps)
	if err == nil || !strings.Contains(err.Error(), "assigned user response content mismatch") || out.Len() != 0 {
		t.Fatalf("invalid assignment: output=%q err=%v", out.String(), err)
	}
}

func TestMachineAssignedUserCLIInputValidation(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing required flags",
			args: []string{},
			want: "--machine, --user, and --confirm-name are required",
		},
		{
			name: "missing user",
			args: []string{"--machine", "m-123", "--confirm-name", "cnode"},
			want: "--machine, --user, and --confirm-name are required",
		},
		{
			name: "missing confirm-name",
			args: []string{"--machine", "m-123", "--user", "u-456"},
			want: "--machine, --user, and --confirm-name are required",
		},
		{
			name: "positional arguments",
			args: []string{"--machine", "m-123", "--user", "u-456", "--confirm-name", "cnode", "extra"},
			want: "positional arguments not accepted",
		},
		{
			name: "hub-url and db together",
			args: []string{"--machine", "m-123", "--user", "u-456", "--confirm-name", "cnode", "--hub-url", "http://hub.local", "--db", "/tmp/test.db"},
			want: "--hub-url and --db cannot be provided together",
		},
		{
			name: "idempotency key without expected revision",
			args: []string{"--machine", "m-123", "--user", "u-456", "--confirm-name", "cnode", "--idempotency-key", "key1"},
			want: "non-empty --idempotency-key and --expected-revision must be provided together",
		},
		{
			name: "empty idempotency key with expected revision",
			args: []string{"--machine", "m-123", "--user", "u-456", "--confirm-name", "cnode", "--idempotency-key", "", "--expected-revision", "1"},
			want: "non-empty --idempotency-key and --expected-revision must be provided together",
		},
		{
			name: "empty db path",
			args: []string{"--machine", "m-123", "--user", "u-456", "--confirm-name", "cnode", "--db", ""},
			want: "URL and database path cannot be empty",
		},
		{
			name: "empty hub-url path",
			args: []string{"--machine", "m-123", "--user", "u-456", "--confirm-name", "cnode", "--hub-url", ""},
			want: "URL and database path cannot be empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := machineCommandDeps{
				discoverHubURL: func() (string, error) {
					t.Fatal("invalid inputs reached discovery")
					return "", nil
				},
				newOperatorClient: func(string) (*operatorclient.Client, error) {
					t.Fatal("invalid inputs constructed client")
					return nil, nil
				},
			}
			var out, errOut bytes.Buffer
			err := runMachineAssignedUserSubcommand(t.Context(), tt.args, &out, &errOut, deps)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %q does not contain expected %q", err.Error(), tt.want)
			}
			if out.Len() != 0 {
				t.Fatalf("expected empty stdout, got %q", out.String())
			}
		})
	}
}
