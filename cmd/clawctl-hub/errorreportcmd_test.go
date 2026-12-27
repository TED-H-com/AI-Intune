package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestErrorReportCLI(t *testing.T) {
	for _, tc := range []struct {
		command, want string
		rows          int
	}{{"top", "sample.failure", 1}, {"devices", "sample-host-1", 1}, {"limits", "sample-host-1", 1}, {"show", "second��", 50}} {
		t.Run(tc.command, func(t *testing.T) {
			f := errorReportFixture(t, true)
			base, deps := reportCLIServer(t, f)
			deps.discoverHubURL = func() (string, error) { return base, nil }
			args := []string{tc.command, "--since", "7d", "--machine", f.machine.id}
			if tc.command != "limits" {
				args = append(args, "--component", "agent")
			}
			if tc.command == "show" {
				args = append(args, "--fingerprint", errorTestFP)
			}
			var out, errOut bytes.Buffer
			if err := runErrorReportCommandWithDeps(t.Context(), args, &out, &errOut, deps); err != nil || !strings.Contains(out.String(), tc.want) || strings.ContainsAny(out.String(), "\u202e\x1b") {
				t.Fatalf("text output err %v", err)
			}
			out.Reset()
			if err := runErrorReportCommandWithDeps(t.Context(), append(args, "--hub-url", base, "--json"), &out, &errOut, deps); err != nil {
				t.Fatal(err)
			}
			var result struct {
				Rows []json.RawMessage `json:"rows"`
				Next string            `json:"next_cursor"`
			}
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || len(result.Rows) != tc.rows || (tc.command == "show") != (result.Next != "") {
				t.Fatal("JSON shape", err)
			}
			if tc.command == "top" {
				var row operator.ErrorSummaryRow
				if err := json.Unmarshal(result.Rows[0], &row); err != nil || row.Fingerprint.Text != errorTestFP || row.Records != 240 || row.Occurrences != 720 {
					t.Fatal("summary totals")
				}
			}
		})
	}
}
func TestErrorReportCLIOffOnlyForTypedCode(t *testing.T) {
	base, deps := reportCLIServer(t, errorReportFixture(t, false))
	var out, errOut bytes.Buffer
	err := runErrorReportCommandWithDeps(t.Context(), []string{"top", "--hub-url", base}, &out, &errOut, deps)
	if err == nil || err.Error() != "Error records are off on this Hub. Set ERROR_INGEST_ENABLED=1 in the Hub's environment and restart the Hub." {
		t.Fatalf("off %v", err)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, 404, "NOT_FOUND", "Error records are off on this Hub.")
	}))
	defer other.Close()
	base, deps = machineHTTPTestDeps(t, other)
	err = runErrorReportCommandWithDeps(t.Context(), []string{"top", "--hub-url", base}, &out, &errOut, deps)
	if err == nil || strings.Contains(err.Error(), "Error records are off") || strings.Contains(out.String()+errOut.String(), "Error records are off") {
		t.Error("unrelated 404 reported as off")
	}
}

func TestErrorReportCLISinceBeforeTransport(t *testing.T) {
	for _, command := range []string{"top", "devices", "show", "limits"} {
		for _, value := range []string{"", "1d", "維護"} {
			t.Run(command+"/"+value, func(t *testing.T) {
				deps := productionMachineCommandDeps()
				deps.discoverHubURL = func() (string, error) {
					t.Fatal("invalid period reached transport")
					return "", nil
				}
				var out, errOut bytes.Buffer
				args := []string{command, "--since", value}
				if command == "show" {
					args = append(args, "--fingerprint", "sample")
				}
				err := runErrorReportCommandWithDeps(t.Context(), args, &out, &errOut, deps)
				if err == nil || err.Error() != "Set --since to 24h, 7d or 30d." || out.Len() != 0 || errOut.Len() != 0 {
					t.Fatalf("want one --since instruction, got %v and %d output bytes", err, out.Len()+errOut.Len())
				}
			})
		}
	}
}

func TestErrorReportCLIRecordFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing", []string{"--fingerprint"}, "Use --fingerprint to select error records."},
		{"blank", []string{"--fingerprint", " \t\u3000"}, "Use --fingerprint to select error records."},
		{"long", []string{"--fingerprint", strings.Repeat("é", errlog.MaxFingerprintBytes/2) + "x"}, "Set --fingerprint to at most 128 bytes."},
		{"empty cursor", []string{"--fingerprint", "sample", "--cursor="}, cursorCLIMessage},
		{"missing cursor value", []string{"--fingerprint", "sample", "--cursor"}, cursorCLIMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := productionMachineCommandDeps()
			deps.discoverHubURL = func() (string, error) {
				t.Fatal("invalid record selection reached transport")
				return "", nil
			}
			var out bytes.Buffer
			err := runErrorReportCommandWithDeps(t.Context(), append([]string{"show"}, tc.args...), &out, &out, deps)
			if err == nil || err.Error() != tc.want || out.Len() != 0 {
				t.Errorf("want %q, got %v and %d output bytes", tc.want, err, out.Len())
			}
		})
	}
}

func TestErrorReportLimitsCLINoneRefused(t *testing.T) {
	var out bytes.Buffer
	if err := writeErrorReport(&out, operator.ErrorLimits{}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "No records were refused in this window.\n" {
		t.Errorf("empty limits = %q", got)
	}
}
