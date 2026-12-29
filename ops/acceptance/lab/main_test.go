package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCDPFrames(t *testing.T) {
	var wire bytes.Buffer
	values := []string{"left\x00right", strings.Repeat("x", 8192)}
	for _, s := range values {
		if err := writeFrame(&wire, map[string]string{"value": s}); err != nil {
			t.Fatal(err)
		}
	}
	if bytes.Count(wire.Bytes(), []byte{0}) != 2 || !bytes.HasPrefix(wire.Bytes(), []byte(`{"value":"left\u0000right"}`+"\x00")) {
		t.Fatal("expected one trailing NUL per JSON document")
	}
	r := bufio.NewReaderSize(&wire, 64)
	for _, s := range values {
		var got struct{ Value string }
		if err := readFrame(r, &got); err != nil || got.Value != s {
			t.Fatalf("round trip length=%d err=%v", len(got.Value), err)
		}
	}
	var v any
	if err := readFrame(bufio.NewReader(strings.NewReader("{}")), &v); !errors.Is(err, io.EOF) {
		t.Fatalf("unterminated frame: %v", err)
	}
}

func TestOTLPDeltaInput(t *testing.T) {
	const fixture = `{"resourceMetrics":[{
 "resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},
 "scopeMetrics":[{"metrics":[{"name":"claude_code.token.usage","sum":{
 "aggregationTemporality":1,"dataPoints":[{"attributes":[
 {"key":"type","value":{"stringValue":"input"}},
 {"key":"model","value":{"stringValue":"claude-sonnet-5"}},
 {"key":"session.id","value":{"stringValue":"12345678-1234-4234-8234-123456789abc"}}],
 "timeUnixNano":"1800000000123456789","asInt":"100"}]}}]}]}]}`
	var want, got any
	if err := json.Unmarshal([]byte(fixture), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(otlp(time.Unix(1800000000, 123456789)), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected OTLP export %v", got)
	}
}

func TestNotificationRecords(t *testing.T) {
	raise := "sample-host-1 (id) used 1300 AI tokens in the last 15 minutes. Rate threshold: 1000."
	recovery := "sample-host-1 (id) AI token rate stayed below 80% of 1000 for 30 minutes."
	stall := "sample-host-1 (id) OpenClaw job job-6c011ee8: the last 3 runs used tokens and the last 3 failed, with no successful run in 6 hours."
	ok := "sample-host-1 (id) OpenClaw job job-6c011ee8 succeeded again."
	log := ""
	for _, line := range []string{raise, stall, ok, raise, recovery, "unrelated\n" + raise} {
		log += line + "\n\u2192 https://hub.example.test/machines/id\n\n---\n"
	}
	log += raise + "\n"
	if !slices.Equal(notifications(log, rateRaise), []string{raise, raise}) ||
		!slices.Equal(notifications(log, rateRecovery), []string{recovery}) ||
		!slices.Equal(notifications(log, stallRaise), []string{stall}) ||
		!slices.Equal(notifications(log, stallRecovery), []string{ok}) {
		t.Fatal("incorrect notification kind, duplicate count or incomplete record")
	}
}

func TestSecretScan(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "screens")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	secrets := []string{"example-password", "example-otp", "example-setup", "example-token", ""}
	path := filepath.Join(dir, "page.png")
	for _, secret := range secrets {
		if err := os.WriteFile(path, []byte("\xff\x00"+secret+"\x00"), 0600); err != nil {
			t.Fatal(err)
		}
		err := scanSecrets(root, secrets)
		if secret == "" {
			if err != nil {
				t.Fatal("empty unused credential matched")
			}
		} else if err == nil || !strings.Contains(err.Error(), "page.png") || strings.Contains(err.Error(), secret) {
			t.Fatal("expected a nested binary hit with filename only")
		}
	}
	if err := scanSecrets(filepath.Join(root, "missing"), secrets); err == nil {
		t.Fatal("scan ignored missing directory")
	}
}

func TestTable(t *testing.T) {
	var buf bytes.Buffer
	rows := []*row{{id: "E1", status: "PASS", elapsed: 1200 * time.Millisecond}, {id: "E10", status: "CI"}, {id: "E9", status: "SKIPPED"}}
	if table(&buf, rows) != 0 {
		t.Fatal("non-failing table must exit zero")
	}
	if strings.Join(strings.Fields(buf.String()), " ") != "Scenario Result Seconds First failure E1 PASS 1.2 E10 CI 0.0 E9 SKIPPED 0.0" {
		t.Fatal(buf.String())
	}
	for _, state := range []string{"FAIL", "BLOCKED"} {
		buf.Reset()
		if table(&buf, []*row{{id: "E3", status: state, failure: "missing grant"}}) != 1 || !strings.Contains(buf.String(), state) || !strings.Contains(buf.String(), "missing grant") {
			t.Fatalf("%s: %s", state, buf.String())
		}
	}
}

func TestCheckAndStepFailures(t *testing.T) {
	var buf bytes.Buffer
	r := &row{id: "E2", status: "SKIPPED"}
	l := &lab{results: map[string]*row{"E2": r}, log: &buf}
	if l.step("E2", func() {
		l.check(false, "missing link")
		l.fact("continued")
		require(false, "missing form")
		t.Fatal("failed step did not stop")
	}) {
		t.Fatal("step completed")
	}
	if !l.step("E2", func() { l.check(false, "deferred failure") }) {
		t.Fatal("check interrupted step")
	}
	if r.status != "FAIL" || r.failure != "missing link" || !strings.Contains(buf.String(), "continued") || !strings.Contains(buf.String(), "missing form") {
		t.Fatal(buf.String())
	}
}

func TestUsageJobReference(t *testing.T) {
	if jobRef("m-1", "nightly") != "job-6c011ee8" || jobRef("m-2", "nightly") == jobRef("m-1", "nightly") {
		t.Fatal("expected machine-bound job reference")
	}
}

func TestPrerequisiteFailure(t *testing.T) {
	l := &lab{results: map[string]*row{
		"Helper":  {status: "PASS"},
		"Role":    {status: "FAIL", failure: "assignment"},
		"E1":      {status: "SKIPPED"},
		"E6":      {status: "PASS"}, // Only the pre-role control ran.
		"E7":      {status: "SKIPPED"},
		"E10":     {status: "CI"},
		"secrets": {status: "SKIPPED"},
	}}
	l.blockDependents("Role", func(id string) bool { return id == "E1" || id == "E6" })
	for _, id := range []string{"E1", "E6"} {
		if r := l.results[id]; r.status != "BLOCKED" || r.failure != "Role failed" {
			t.Errorf("%s: %+v", id, r)
		}
	}
	for id, want := range map[string]string{"Helper": "PASS", "Role": "FAIL", "E7": "SKIPPED", "E10": "CI", "secrets": "SKIPPED"} {
		if got := l.results[id].status; got != want {
			t.Errorf("%s = %s want %s", id, got, want)
		}
	}
}
