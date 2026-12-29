package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDeviceNameHTTPRefusal(t *testing.T) {
	for _, tc := range []struct{ label, name string }{
		{"utf8 over", strings.Repeat("機", 86)}, {"invalid utf8", "sample\xff"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			const route = "/v1/operator/enrollment-tokens"
			for _, op := range []struct{ method, path, key, fields, code string }{
				{http.MethodPost, route + "/preview", "", `,"ttl_seconds":3600`, store.OperatorCodeBadDisplayName},
				{http.MethodPost, route, "sample-create", `,"ttl_seconds":3600,"preview_digest":"stale","reason":"test"`, store.OperatorCodeBadDisplayName},
				{http.MethodPost, "/v1/operator/machines/{id}/display-name-preview", "", "", store.OperatorCodeMachineRenameInvalid},
				{http.MethodPut, "/v1/operator/machines/{id}/display-name", "sample-rename", `,"confirm_display_name":"sample-host-1","preview_digest":"stale","reason":"test"`, store.OperatorCodeMachineRenameInvalid},
			} {
				f := observedOperatorFixture(t)
				path := strings.Replace(op.path, "{id}", f.machine.id, 1)
				body := fmt.Sprintf(`{"display_name":"%s"%s}`, tc.name, op.fields)
				attempts := 1
				if op.key != "" {
					attempts = 2
				}
				for attempt := range attempts {
					r := operatorRequest(t, f.mux, op.method, path, op.key, body)
					if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), op.code) || !strings.Contains(r.Body.String(), "Enter a device name of up to 256 bytes without control or formatting characters or leading or trailing spaces.") {
						t.Errorf("%s attempt %d: HTTP %d, want 400 with %s and the byte limit", op.path, attempt+1, r.Code, op.code)
					}
				}
			}
		})
	}
}

func TestDeviceNameCLIUsesFullStoredName(t *testing.T) {
	for _, op := range []string{"rename", "notes"} {
		t.Run(op, func(t *testing.T) {
			f := observedOperatorFixture(t)
			name := strings.Repeat("機", 100)
			if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name=? WHERE machine_id=?", name, f.machine.id); err != nil {
				t.Fatal(err)
			}
			base, deps := reportCLIServer(t, f)
			run := runMachineRenameSubcommand
			if op == "notes" {
				run = runMachineNotesSubcommand
			}
			apply := func(confirm string) error {
				return run(t.Context(), []string{"--machine", f.machine.id, "--set", "sample-host-2", "--reason", "test", "--hub-url", base, "--confirm-name", confirm}, io.Discard, io.Discard, deps)
			}
			if err := apply(strings.Repeat("機", 85)); err == nil {
				t.Fatal("accepted shortened confirmation")
			}
			if err := apply(name); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeviceNameCLIEscapesStoredControls(t *testing.T) {
	f := observedOperatorFixture(t)
	name := "sample\x1b[31mhost"
	if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name=? WHERE machine_id=?", name, f.machine.id); err != nil {
		t.Fatal(err)
	}
	base, deps := reportCLIServer(t, f)
	args := []string{"--machine", f.machine.id, "--set", "sample-host-2", "--hub-url", base}
	for _, flags := range [][]string{{"--preview"}, {"--reason", "test", "--confirm-name", name}} {
		var out strings.Builder
		if err := runMachineRenameSubcommand(t.Context(), append(args, flags...), &out, io.Discard, deps); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "\x1b") || !strings.Contains(out.String(), terminalSafe(name)) {
			t.Error("stored name was not escaped for terminal output")
		}
	}
}

func TestDeviceNameEnrollmentCLI(t *testing.T) {
	for _, mode := range []string{"http", "db"} {
		for label, name := range map[string]string{"padded": " sample-host-1", "long": strings.Repeat("機", 86)} {
			t.Run(mode+"/"+label, func(t *testing.T) {
				var args []string
				var deps machineCommandDeps
				if mode == "http" {
					base, httpDeps := reportCLIServer(t, observedOperatorFixture(t))
					args, deps = []string{"--hub-url", base}, httpDeps
				} else {
					dir := t.TempDir()
					if err := os.Chmod(dir, 0o700); err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(dir, "sample.sqlite")
					st, err := store.Open(path)
					if err != nil {
						t.Fatal(err)
					}
					if err := st.Close(); err != nil {
						t.Fatal(err)
					}
					args, deps = []string{"--db", path}, productionMachineCommandDeps()
					deps.verifyHubStopped = func(context.Context, string) error { return nil }
				}
				err := runEnrollTokenCommandWithDeps(t.Context(), append(args, "--preview", name), io.Discard, io.Discard, deps)
				if err == nil || !strings.Contains(err.Error(), "256 bytes") {
					t.Errorf("expected the device name byte limit, got %v", err)
				}
			})
		}
	}
}
