package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestFindingsCLI(t *testing.T) {
	base, deps := reportCLIServer(t, findingsHub(t))
	run := func(args ...string) string {
		t.Helper()
		if !slices.Contains(args, "--hub-url") {
			args = append(args, "--hub-url", base)
		}
		var out bytes.Buffer
		if err := runFindingsCommandWithDeps(t.Context(), args, &out, &out, deps); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := run("list", "--machine", "sample-host-1"); !strings.Contains(out, "sample-host-1") || strings.Contains(out, "sample-host-2") {
		t.Fatalf("list %q", out)
	}
	ack := []string{"acknowledge", "--item", "1,2", "--until", "24h", "--reason", "review"}
	out := run(append(ack, "--preview")...)
	if !strings.Contains(out, "Preview") || !strings.Contains(out, "review") {
		t.Fatalf("preview %q", out)
	}
	check := func(n int) {
		t.Helper()
		var page struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal([]byte(run("list", "--status", "quiet", "--json")), &page); err != nil || len(page.Items) != n {
			t.Fatalf("quiet count=%d, want %d: %v", len(page.Items), n, err)
		}
	}
	check(0)
	run(findingConfirmArgs(t, out)...)
	check(2)
	reopen := run("reopen", "--item", "1,2", "--reason", "verify", "--preview")
	check(2)
	run(findingConfirmArgs(t, reopen)...)
	check(0)
	run(findingConfirmArgs(t, run("defer", "--item", "3", "--until", "7d", "--reason", "review", "--preview"))...)
	check(1)
	run("acknowledge", "--item", "1", "--until", time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339), "--reason", "review", "--preview")
	for _, args := range [][]string{{"list", "--db", "ignored"}, {"reopen", "--item", "1", "--reason", "review"}, {"defer", "--item", "1", "--until", "bad", "--confirm", "--reason", "review"}, {"reopen", "--item", "1", "--reason", "review", "--preview", "--confirm"}} {
		var out bytes.Buffer
		if err := runFindingsCommandWithDeps(t.Context(), append(args, "--hub-url", base), &out, &out, deps); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestFindingsCLIDuration(t *testing.T) {
	f := findingsHub(t)
	var previews, applies atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(data))
		if strings.HasSuffix(r.URL.Path, "preview") && (!bytes.Contains(data, []byte(`"for_seconds":3600`)) || bytes.Contains(data, []byte(`"until"`))) {
			t.Error("relative deadline sent as absolute")
		}
		switch r.URL.Path {
		case "/v1/operator/findings/decision-preview":
			previews.Add(1)
		case "/v1/operator/findings/decisions":
			applies.Add(1)
		}
		f.mux.ServeHTTP(w, grantedOperatorRequest(r, true, true))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	const reason = "sample team's inspection"
	var out bytes.Buffer
	if err := runFindingsCommandWithDeps(t.Context(), []string{"acknowledge", "--until", "1h", "--reason", reason, "--item", "1", "--preview", "--hub-url", base}, &out, io.Discard, deps); err != nil {
		t.Fatal(err)
	}
	args := findingConfirmArgs(t, out.String())
	if !strings.Contains(out.String(), `--reason 'sample team'\''s inspection'`) || !slices.Contains(args, reason) || !slices.Contains(args, base) || !slices.Contains(args, "--idempotency-key") {
		t.Fatal("incomplete shell command")
	}
	deadline := strings.Fields(out.String())[3]
	var first string
	for i := range 2 {
		out.Reset()
		if err := runFindingsCommandWithDeps(t.Context(), args, &out, io.Discard, deps); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = out.String()
		}
		if !strings.Contains(first, "Applied  acknowledge until "+deadline) {
			t.Fatal("confirm changed the deadline")
		}
		if i == 1 {
			_, rest, ok := strings.Cut(out.String(), "Decision already recorded at ")
			stamp, tail, _ := strings.Cut(rest, "  ")
			if _, err := time.Parse(time.RFC3339, stamp); err != nil || !ok || first != "Applied  "+tail {
				t.Fatal("replay changed the decision or omitted its original time")
			}
		}
	}
	var until, why string
	var count int
	if err := f.store.DB().QueryRow("SELECT count(*),until,reason FROM finding_decisions").Scan(&count, &until, &why); err != nil || count != 1 || until != deadline || why != reason || previews.Load() != 1 || applies.Load() != 2 {
		t.Fatalf("rows=%d previews=%d applies=%d: %v", count, previews.Load(), applies.Load(), err)
	}
}

func findingConfirmArgs(t *testing.T, preview string) []string {
	t.Helper()
	return printedCommandArgs(t, preview, "To apply exactly this decision, run:\n  clawctl-hub findings ")
}

func printedCommandArgs(t *testing.T, preview, prefix string) []string {
	t.Helper()
	_, line, ok := strings.Cut(preview, prefix)
	if !ok || strings.Contains(strings.TrimSpace(line), "\n") {
		t.Fatal("missing single confirm command")
	}
	// Parse only the test fixture's arguments, without invoking the Hub binary.
	raw, err := exec.Command("sh", "-c", "set -- "+strings.TrimSpace(line)+`; printf '%s\0' "$@"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

func TestFindingsCLIStale(t *testing.T) {
	f := findingsHub(t)
	if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name='Dune' WHERE machine_id=(SELECT machine_id FROM finding_items WHERE item_id=1)"); err != nil {
		t.Fatal(err)
	}
	base, deps := reportCLIServer(t, f)
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := runFindingsCommandWithDeps(t.Context(), args, &out, io.Discard, deps); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	preview := func(verb, deadline, reason string) string {
		t.Helper()
		return run(verb, "--item", "1", "--until", deadline, "--reason", reason, "--preview", "--hub-url", base)
	}
	a := findingConfirmArgs(t, preview("acknowledge", "1h", "inspection"))
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = grantedOperatorRequest(r, true, true)
		p, _ := operatorauth.PrincipalFromContext(r.Context())
		p.TailnetUserID = "84"
		f.mux.ServeHTTP(w, operatorauth.WithPrincipal(r, p))
	}))
	defer other.Close()
	otherBase, otherDeps := machineHTTPTestDeps(t, other)
	var out bytes.Buffer
	b := []string{"defer", "--item", "1", "--until", "2d", "--reason", "waiting for service", "--preview", "--hub-url", otherBase}
	if err := runFindingsCommandWithDeps(t.Context(), b, &out, io.Discard, otherDeps); err != nil {
		t.Fatal(err)
	}
	if err := runFindingsCommandWithDeps(t.Context(), findingConfirmArgs(t, out.String()), io.Discard, io.Discard, otherDeps); err != nil {
		t.Fatal(err)
	}
	decision := func() store.FindingDecision {
		t.Helper()
		var page operator.FindingPage
		if err := json.Unmarshal([]byte(run("list", "--status", "quiet", "--json", "--hub-url", base)), &page); err != nil || len(page.Items) != 1 || page.Items[0].Decision == nil {
			t.Fatal("missing decision", err)
		}
		return *page.Items[0].Decision
	}
	before := decision()
	err := runFindingsCommandWithDeps(t.Context(), a, io.Discard, io.Discard, deps)
	want := "Nothing changed. These items changed since the preview:\n" +
		"ID  DEVICE  FINDING          CURRENT STATE\n" +
		"1   Dune    No check-in yet  Deferred until " + before.Until.UTC().Format("2006-01-02 15:04 MST") + "\n" +
		"Run clawctl-hub findings list, then preview again."
	if err == nil || err.Error() != want || strings.Contains(err.Error(), "operator API HTTP") {
		t.Errorf("stale confirm: %v", err)
	}
	if after := decision(); before.Actor != "tailscale-user:84" || before.DecisionID <= 0 || before.Decision != "deferred" || before.Reason != "waiting for service" || before != after {
		t.Fatal("intervening decision changed")
	}
	replacement := preview("acknowledge", time.Now().UTC().Add(10*time.Minute).Format(time.RFC3339), "new plan")
	for _, output := range []string{replacement, run(findingConfirmArgs(t, replacement)...)} {
		if !strings.Contains(output, "    replaces: deferred until "+before.Until.Format(time.RFC3339)+" by "+before.Actor+": "+before.Reason) {
			t.Error("missing replacement details")
		}
	}
	ack := decision()
	reopen := run("reopen", "--item", "1", "--reason", "verify", "--preview", "--hub-url", base)
	for _, output := range []string{reopen, run(findingConfirmArgs(t, reopen)...)} {
		if !strings.Contains(output, "    ends: acknowledged until "+ack.Until.Format(time.RFC3339)+" by "+ack.ActorName+": new plan") || strings.Contains(output, "replaces:") {
			t.Errorf("reopen details: %q", output)
		}
	}
}

func TestFindingsCLIRetired(t *testing.T) {
	f := findingsHub(t)
	if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name='Dune' WHERE machine_id=?", f.machine.id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB().Exec("UPDATE finding_items SET item_id=8,code='reachability.unreachable',finding_key='reachability|reachability.unreachable|' WHERE machine_id=?", f.machine.id); err != nil {
		t.Fatal(err)
	}
	base, deps := reportCLIServer(t, f)
	args := []string{"acknowledge", "--item", "8", "--until", "1h", "--reason", "review", "--hub-url", base, "--preview"}
	var out bytes.Buffer
	if err := runFindingsCommandWithDeps(t.Context(), args, &out, io.Discard, deps); err != nil {
		t.Fatal(err)
	}
	confirm := findingConfirmArgs(t, out.String())
	if err := f.store.RetireMachine(f.machine.id, f.store.Now()); err != nil {
		t.Fatal(err)
	}
	const want = "Nothing changed. These items changed since the preview:\n" +
		"ID  DEVICE  FINDING             CURRENT STATE\n" +
		"8   Dune    Device unreachable  Device retired\n" +
		"Run clawctl-hub findings list, then preview again."
	for _, tc := range []struct {
		request []string
		message string
	}{
		{confirm, want},
		{args, "Nothing changed. Item 8 is unavailable. Run clawctl-hub findings list to see current items."},
	} {
		out.Reset()
		err := runFindingsCommandWithDeps(t.Context(), tc.request, &out, io.Discard, deps)
		if err == nil || err.Error() != tc.message || strings.Contains(err.Error(), "operator API HTTP") || out.Len() != 0 {
			t.Errorf("retired device: %v, stdout %q", err, out.String())
		}
	}
}

func TestFindingsCLIFilters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("bad status sent a request")
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	args := []string{"list", "--status", "open", "--hub-url", base}
	if err := runFindingsCommandWithDeps(t.Context(), args, io.Discard, io.Discard, deps); err == nil || err.Error() != "set --status to needs-action, quiet or resolved" {
		t.Errorf("status: %v", err)
	}
	base, deps = reportCLIServer(t, findingsHub(t))
	args = []string{"list", "--cursor", "bad", "--hub-url", base}
	if err := runFindingsCommandWithDeps(t.Context(), args, io.Discard, io.Discard, deps); err == nil || err.Error() != "Run the command again without --cursor, or with the --cursor value printed by the previous page." {
		t.Errorf("cursor: %v", err)
	}
}

func TestFindingsCLIMissingArguments(t *testing.T) {
	const (
		mode   = "Choose --preview or --confirm."
		item   = "Set --item to 1 to 200 comma-separated item IDs from findings list."
		reason = "Set --reason to 1 to 200 characters."
	)
	for _, verb := range []string{"acknowledge", "defer", "reopen"} {
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{"neither", nil, mode},
			{"both", []string{"--preview", "--confirm"}, mode},
			{"missing item and reason", []string{"--preview"}, item},
			{"empty item", []string{"--preview", "--item", "", "--reason", "review"}, item},
			{"blank item", []string{"--confirm", "--item", "  ", "--reason", "review"}, item},
			{"empty reason", []string{"--preview", "--item", "5", "--reason", ""}, reason},
			{"blank reason", []string{"--confirm", "--item", "5", "--reason", "  "}, reason},
		} {
			t.Run(verb+"/"+tc.name, func(t *testing.T) {
				var out bytes.Buffer
				args := append([]string{verb}, tc.args...)
				err := runFindingsCommandWithDeps(t.Context(), args, &out, &out, machineCommandDeps{})
				if err == nil || err.Error() != tc.want || out.Len() != 0 {
					t.Fatalf("got %v and output %q, want only %q", err, out.String(), tc.want)
				}
			})
		}
	}
}

func TestFindingsCLIUsage(t *testing.T) {
	for _, tc := range []struct {
		name, verb, deadline string
		confirm, digest      bool
		want                 string
	}{
		{"duration confirm", "acknowledge", "1h", true, true, ""},
		{"missing digest", "defer", time.Now().Add(2 * time.Hour).Format(time.RFC3339), true, false, ""},
		{"missing deadline", "defer", "", true, true, ""},
		{"missing reopen digest", "reopen", "", true, false, ""},
		{"short", "acknowledge", "59m", false, false, "Choose a duration from 1 hour to 7 days."},
		{"long", "acknowledge", "8d", false, false, "Choose a duration from 1 hour to 7 days."},
		{"too long", "defer", "31d", false, false, "Choose a duration from 1 hour to 30 days."},
		{"past", "defer", time.Now().Add(-time.Minute).Format(time.RFC3339), false, false, "Choose a future deadline within 30 days."},
		{"late", "acknowledge", time.Now().Add(8 * 24 * time.Hour).Format(time.RFC3339), false, false, "Choose a future deadline within 7 days."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") }))
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			args := []string{tc.verb, "--item", "1", "--reason", "review", "--hub-url", base}
			if tc.deadline != "" {
				args = append(args, "--until", tc.deadline)
			}
			want := tc.want
			if tc.confirm {
				want = "Run the command with --preview first, then run the confirm line it prints."
				args = append(args, "--confirm", "--idempotency-key", parityKey)
			} else {
				args = append(args, "--preview")
			}
			if tc.digest {
				args = append(args, "--preview-digest", parityDigest)
			}
			if err := runFindingsCommandWithDeps(t.Context(), args, io.Discard, io.Discard, deps); err == nil || err.Error() != want {
				t.Fatalf("usage: got %v, want %s", err, want)
			}
		})
	}
}

func TestFindingsCLIListAndHelp(t *testing.T) {
	const machineHelp = "--machine takes a device ID or exact name; a name shared by several devices includes all of them."
	var out bytes.Buffer
	if err := runFindingsCommand(t.Context(), []string{"--help"}, io.Discard, &out); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	for _, part := range []string{
		"clawctl-hub findings list [--status needs-action|quiet|resolved] [--machine ID|NAME] [--code CODE] [--limit 1-100] [--cursor TOKEN] [--json] [--hub-url URL]",
		machineHelp, "--preview-digest", "--idempotency-key",
		"acknowledge: --until DURATION from 1h to 7d, or a future RFC 3339 deadline within 7 days",
		"defer: --until DURATION from 1h to 30d, or a future RFC 3339 deadline within 30 days",
	} {
		if !strings.Contains(out.String(), part) {
			t.Error("missing usage", part)
		}
	}
	out.Reset()
	if err := runFindingsCommand(t.Context(), []string{"list", "--help"}, io.Discard, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), machineHelp) {
		t.Fatalf("findings list help: %v, %s", err, out.String())
	}
	f := findingsHub(t)
	base, deps := reportCLIServer(t, f)
	stamp := f.store.Now().UTC().Truncate(time.Second)
	if _, err := f.store.DB().Exec("INSERT INTO hub_accounts(account_id,username,password_hash,created_at) VALUES('sample-id','sample-operator','',?)", stamp.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	for i, kind := range []string{"acknowledged", "deferred"} {
		until := stamp.Add(time.Hour)
		r := store.FindingRequest{Decision: kind, ItemIDs: []int64{int64(i + 1)}, Until: &until, Reason: "inspection"}
		p, err := f.store.PreviewFindings(r)
		if err != nil {
			t.Fatal(err)
		}
		r.PreviewDigest = p.PreviewDigest
		if _, err := f.store.ApplyFindings(r, kind, store.AuditEntry{AuthSubject: "local-user:sample-id"}); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err := runFindingsCommandWithDeps(t.Context(), []string{"list", "--hub-url", base}, &out, io.Discard, deps); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strings.Fields(out.String()), " "), "ID DEVICE STATUS SEVERITY CODE UNTIL LAST CONTACT FINDING") || strings.Contains(out.String(), "quiet") || !strings.Contains(out.String(), "needs-action") {
		t.Error("list heading or status")
	}
	// tabwriter measures columns in runes, including the middle dot before the ID.
	header, _, _ := strings.Cut(out.String(), "CODE")
	for _, line := range strings.Split(out.String(), "\n") {
		beforeCode, _, found := strings.Cut(line, "reachability.never-reported")
		if strings.Contains(line, "sample-host-") && (!found || utf8.RuneCountInString(beforeCode) != utf8.RuneCountInString(header)) {
			t.Error("decision line shifted the CODE column")
		}
	}
	for _, kind := range []string{"acknowledged", "deferred"} {
		if !strings.Contains(out.String(), "    "+kind+" by sample-operator until "+stamp.Add(time.Hour).Format(time.RFC3339)+": inspection") {
			t.Error("missing decision line", kind)
		}
	}
	// Reconciliation assigns item IDs independently of enrollment order.
	var machine string
	if err := f.store.DB().QueryRow("SELECT machine_id FROM finding_items WHERE item_id=1").Scan(&machine); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runFindingsCommandWithDeps(t.Context(), []string{"list", "--hub-url", base, "--machine", machine, "--json"}, &out, io.Discard, deps); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Counts store.FindingCounts `json:"counts"`
		Fleet  store.FindingCounts `json:"fleet_counts"`
	}
	if err := json.Unmarshal(out.Bytes(), &page); err != nil || page.Fleet.Quiet != 2 || page.Counts.Quiet != 1 {
		t.Error("missing filtered or fleet JSON counts")
	}
	evidence := stamp.In(time.FixedZone("offset", 3600))
	out.Reset()
	rows := []operator.FindingItem{
		{FindingItem: store.FindingItem{ItemID: 2, Status: "quiet", LastContactAt: &evidence}},
		{FindingItem: store.FindingItem{ItemID: 1, Status: "resolved", Severity: 3, LastDecision: &store.FindingDecision{Reason: "previous"}}},
	}
	if err := printFindings(&out, operator.FindingPage{Items: rows}, operator.FindingQuery{}); err != nil || !strings.Contains(out.String(), "Critical") || !strings.Contains(out.String(), stamp.Format(time.RFC3339)) || strings.Contains(out.String(), "previous") {
		t.Error("resolved row severity, open contact or history")
	}
}

func TestFindingsCLITracking(t *testing.T) {
	start := time.Date(2026, 1, 2, 13, 0, 0, 0, time.FixedZone("offset", 3600))
	clear := start.Add(5 * time.Minute)
	for _, tc := range []struct {
		message, subject, state string
		absent, after, contact  *time.Time
		want                    string
	}{
		{"Missing output", "worker", "current", nil, nil, nil, "Missing output · worker"},
		{"", "worker\x1fout", "clearing", &start, &clear, nil, "Workload output problem · worker / out\n    Absent since 2026-01-02 12:00 UTC. Clears after 2026-01-02 12:05 UTC if it stays absent."},
		{"", "", "clearing", nil, nil, nil, "Workload output problem\n    Absent now. Clears after five minutes of absence."},
		{"", "", "not-reporting", nil, nil, &start, "Workload output problem\n    The device is not reporting. Last report: 2026-01-02 12:00 UTC."},
		{"", "", "not-reporting", nil, nil, nil, "Workload output problem\n    The device is not reporting."},
		{"", "out", "not-evaluated", nil, nil, nil, "Workload output problem · out\n    Not evaluated while the device has an identity conflict."},
		{"", "out", "", nil, nil, nil, "Workload output problem · out"},
	} {
		var out bytes.Buffer
		row := operator.FindingItem{FindingItem: store.FindingItem{
			Status: "needs-action", Code: "workload.artifact", Message: tc.message, Subject: tc.subject,
			EvidenceState: tc.state, AbsentSince: tc.absent, ClearsAfter: tc.after, LastContactAt: tc.contact,
		}}
		if err := printFindings(&out, operator.FindingPage{Items: []operator.FindingItem{row}}, operator.FindingQuery{}); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out.String(), "  "+tc.want+"\n") {
			t.Errorf("want %q in %q", tc.want, out.String())
		}
		for _, suffix := range []string{" (clearing)", " (device not reporting)", " (not evaluated)"} {
			if strings.Contains(out.String(), suffix) {
				t.Errorf("unexpected suffix %q", suffix)
			}
		}
	}
}

func TestFindingsCLIAIFileRestore(t *testing.T) {
	const sync = "    Next: clawctl-hub job create --kind device-sync --machine 'sample host' --preview\n"
	const restore = "    Next: clawctl-hub ai-policy restore --machine 'sample host' --file "
	for _, tc := range []struct {
		op, file    string
		unavailable bool
		want        string
	}{
		{"restore", "claude-code/managed-settings", false, sync + restore + "claude-code/managed-settings\n"},
		{"takeover", "clawctl/ai-role", false, sync + restore + "clawctl/ai-role\n"},
		{"recreate", "clawctl/ai-role", false, sync + restore + "clawctl/ai-role\n"},
		{"", "clawctl/ai-role", false, sync},
		{"restore", "odd file'\n", false, sync + restore + `'odd file'\'' '` + "\n"},
		{"restore", "clawctl/ai-role", true, "    Next steps unavailable.\n"},
	} {
		code := "config.ai-file-drifted"
		if tc.op == "takeover" {
			code = "config.ai-file-takeover"
		}
		item := operator.FindingItem{
			FindingItem:        store.FindingItem{MachineID: "sample host", Code: code, Subject: tc.file, Status: "needs-action"},
			ActionKinds:        []operator.MachineActionKind{operator.MachineActionDeviceSync},
			AIFileRestore:      tc.op,
			ActionsUnavailable: tc.unavailable,
		}
		var out bytes.Buffer
		if err := printFindingRows(&out, operator.FindingPage{Items: []operator.FindingItem{item}}, operator.FindingQuery{}); err != nil {
			t.Fatal(err)
		}
		if lines := strings.SplitN(out.String(), "\n", 3); len(lines) != 3 || lines[2] != tc.want {
			t.Errorf("operation %q: got %q, want steps %q", tc.op, out.String(), tc.want)
		}
	}
}

func TestFindingsCLIItemLimit(t *testing.T) {
	var out bytes.Buffer
	if err := runFindingsCommand(t.Context(), []string{"defer", "--help"}, io.Discard, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "One to 200 comma-separated item IDs") {
		t.Error("missing 200-item limit in flag help")
	}
}

func TestFindingsConfirmingFooter(t *testing.T) {
	at := time.Date(2026, 1, 2, 13, 5, 46, 0, time.FixedZone("UTC+1", 3600))
	one := "1 finding is being confirmed. If it is still present, it joins Needs action between 12:05:46 UTC and 12:06:16 UTC.\n"
	row := operator.FindingItem{FindingItem: store.FindingItem{Status: "needs-action", Code: "workload.artifact", Subject: "out"}}
	for _, tc := range []struct {
		count  int
		status string
		rows   []operator.FindingItem
		want   string
	}{
		{0, "", nil, "The findings queue is empty.\n"},
		{1, "", nil, "The findings queue is empty.\n" + one},
		{3, "", nil, "The findings queue is empty.\n3 findings are being confirmed. If the first is still present, it joins Needs action between 12:05:46 UTC and 12:06:16 UTC.\n"},
		{1, "needs-action", nil, "No matching items. status=needs-action\n" + one},
		{1, "quiet", nil, "No matching items. status=quiet\n"},
		{1, "resolved", nil, "No matching items. status=resolved\n"},
		{1, "", []operator.FindingItem{row}, "  Workload output problem · out\n" + one},
		{0, "", []operator.FindingItem{row}, "  Workload output problem · out\n"},
	} {
		page := operator.FindingPage{Items: tc.rows, Counts: store.FindingCounts{Confirming: tc.count}}
		if tc.count > 0 {
			page.Counts.ConfirmingAt = &at
		}
		var out bytes.Buffer
		if err := printFindings(&out, page, operator.FindingQuery{Status: tc.status}); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); tc.rows == nil && got != tc.want || !strings.HasSuffix(got, tc.want) {
			t.Errorf("count %d status %q rows %d: got %q, want it to end with %q", tc.count, tc.status, len(tc.rows), got, tc.want)
		}
	}
}

func TestFindingsCLIPreviewRefusals(t *testing.T) {
	base, deps := reportCLIServer(t, findingsHub(t))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"acknowledge", "--item", "999999", "--until", "1h"}, "Nothing changed. Item 999999 is unavailable. Run clawctl-hub findings list to see current items."},
		{[]string{"reopen", "--item", "2"}, "Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action. Run clawctl-hub findings list --status quiet."},
		{[]string{"reopen", "--item", "999999,2"}, "Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action. Item 999999 is unavailable. Run clawctl-hub findings list --status quiet."},
	} {
		var out bytes.Buffer
		args := append(tc.args, "--reason", "audit", "--preview", "--hub-url", base)
		err := runFindingsCommandWithDeps(t.Context(), args, &out, io.Discard, deps)
		if err == nil || err.Error() != tc.want || out.Len() != 0 {
			t.Errorf("%v: error %v, stdout %q", tc.args, err, out.String())
		}
	}
}
