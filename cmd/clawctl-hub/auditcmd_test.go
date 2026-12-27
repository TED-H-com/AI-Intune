package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAuditCLIUsesHTTPFirstWithCanonicalFiltersAndNoMutation(t *testing.T) {
	f := observedOperatorFixture(t)
	at := time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)
	if err := f.store.RecordAudit(store.AuditEntry{
		At: at, Action: store.AuditMachineChannel, MachineID: f.machine.id,
		Subject: "cnode-operator", Reason: "planned", IdempotencyKey: "audit-cli-key",
		RequestDigest: "sha256:audit-cli", SourceAddr: "100.64.0.7", WhoUser: "owner@example.com",
		AuthSubject: "tailscale-user:42", AuthCapability: "example.com/cap/clawctl-view",
		SourceKind: "operator-api", OK: false,
	}); err != nil {
		t.Fatal(err)
	}
	before := auditAPIRowCount(t, f.store)
	type observedRequest struct {
		method, path, userAgent string
		query                   url.Values
	}
	var mu sync.Mutex
	var calls []observedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, observedRequest{r.Method, r.URL.Path, r.UserAgent(), r.URL.Query()})
		mu.Unlock()
		f.mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	deps.discoverHubURL = func() (string, error) { return base, nil }
	deps.validateDirectPath = func(string) error {
		t.Fatal("normal audit read inspected a direct DB")
		return nil
	}
	deps.verifyHubStopped = func(context.Context, string) error {
		t.Fatal("normal audit read checked the local Hub unit")
		return nil
	}
	missingDB := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
	t.Setenv("CLAWCTL_DB", missingDB)

	var out, errOut bytes.Buffer
	err := runAuditCommandWithDeps(t.Context(), []string{
		"list", "--json", "--machine", f.machine.id, "--action", "machine-channel",
		"--outcome", "failed", "--principal", "tailscale-user:42",
		"--capability", "example.com/cap/clawctl-view", "--source-kind", "operator-api",
		"--correlation", "audit-cli-key", "--from", "2026-09-08T08:00:00-04:00",
		"--to", "2026-09-08T12:00:00Z", "--denials", "all", "--limit", "1",
	}, &out, &errOut, deps)
	if err != nil {
		t.Fatalf("HTTP audit list: %v; stderr=%s", err, errOut.String())
	}
	var result operator.AuditListResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("decode audit CLI JSON: %v; body=%s", err, out.String())
	}
	if result.SchemaVersion != operator.AuditReadSchemaVersion || result.Consistency != operator.AuditReadConsistency || result.CreationCeiling <= 0 ||
		result.Total != 1 || len(result.Items) != 1 || result.Items[0].AuditID <= 0 ||
		result.Items[0].Outcome == nil || *result.Items[0].Outcome != store.AuditOutcomeFailed {
		t.Fatalf("audit CLI envelope=%+v", result)
	}
	if after := auditAPIRowCount(t, f.store); after != before {
		t.Fatalf("audit CLI GET mutated ledger: %d -> %d", before, after)
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HTTP audit read touched default DB: %v", err)
	}

	mu.Lock()
	gotCalls := append([]observedRequest(nil), calls...)
	mu.Unlock()
	if len(gotCalls) != 1 || gotCalls[0].method != http.MethodGet ||
		gotCalls[0].path != "/v1/operator/audit-events" || gotCalls[0].userAgent != operatorclient.UserAgent {
		t.Fatalf("audit HTTP calls=%+v", gotCalls)
	}
	query := gotCalls[0].query
	if query.Get("machine_id") != f.machine.id || query.Get("outcome") != "failed" ||
		query.Get("principal") != "tailscale-user:42" || query.Get("capability") != "example.com/cap/clawctl-view" ||
		query.Get("source_kind") != "operator-api" || query.Get("correlation") != "audit-cli-key" ||
		query.Get("from") != "2026-09-08T12:00:00Z" || query.Get("to") != "2026-09-08T12:00:00Z" ||
		query.Get("denials") != "all" || query.Get("limit") != "1" ||
		len(query["action"]) != 1 || query["action"][0] != "machine-channel" {
		t.Fatalf("audit query=%v", query)
	}
}

func TestAuditCLIExplicitDBUsesFencedOperatorService(t *testing.T) {
	dbPath, machineID := directDBFixture(t)
	st, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordAudit(store.AuditEntry{
		Action: store.AuditRetire, MachineID: machineID, Subject: "direct-machine",
		SourceAddr: "local-test", OK: true,
	}); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("explicit --db invoked Hub discovery")
		return "", nil
	}
	deps.newOperatorClient = func(string) (*operatorclient.Client, error) {
		t.Fatal("explicit --db constructed HTTP client")
		return nil, nil
	}
	stoppedChecks := 0
	deps.verifyHubStopped = func(_ context.Context, gotPath string) error {
		stoppedChecks++
		if gotPath != dbPath {
			t.Fatalf("stopped-service proof path=%q want=%q", gotPath, dbPath)
		}
		return nil
	}
	var out, errOut bytes.Buffer
	if err := runAuditCommandWithDeps(t.Context(), []string{
		"--db", dbPath, "--machine", "direct-machine", "--action", "retire", "--denials", "all", "--json",
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("direct audit list: %v; stderr=%s", err, errOut.String())
	}
	var result operator.AuditListResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Total != 1 ||
		len(result.Items) != 1 || result.Items[0].MachineID == nil || *result.Items[0].MachineID != machineID {
		t.Fatalf("direct audit result=%+v err=%v body=%s", result, err, out.String())
	}
	if stoppedChecks != 1 {
		t.Fatalf("stopped-service checks=%d want=1", stoppedChecks)
	}
}

func TestAuditCLINeverImplicitlyFallsBackToDB(t *testing.T) {
	missingDB := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
	t.Setenv("CLAWCTL_DB", missingDB)
	deps := machineCommandDeps{
		discoverHubURL: func() (string, error) { return "", errors.New("discovery unavailable") },
		validateDirectPath: func(string) error {
			t.Fatal("discovery failure inspected direct DB")
			return nil
		},
		verifyHubStopped: func(context.Context, string) error {
			t.Fatal("discovery failure checked local Hub")
			return nil
		},
	}
	var out, errOut bytes.Buffer
	err := runAuditCommandWithDeps(t.Context(), nil, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "discovery unavailable") ||
		out.Len() != 0 {
		t.Fatalf("error=%v stdout=%q stderr=%q", err, out.String(), errOut.String())
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed discovery created fallback DB: %v", err)
	}
}

func TestAuditCLIRejectsInvalidArgumentsBeforeIO(t *testing.T) {
	var calls atomic.Int32
	deps := machineCommandDeps{
		discoverHubURL: func() (string, error) {
			calls.Add(1)
			return "http://100.64.0.9:8787", nil
		},
		newOperatorClient: func(string) (*operatorclient.Client, error) {
			calls.Add(1)
			return nil, errors.New("must not construct client")
		},
		validateDirectPath: func(string) error {
			calls.Add(1)
			return errors.New("must not inspect DB")
		},
	}
	for _, test := range []struct {
		name string
		args []string
	}{
		{"positional", []string{"show"}},
		{"empty ID", []string{"--audit-id="}},
		{"zero ID", []string{"--audit-id", "0"}},
		{"repeated ID", []string{"--audit-id", "1", "--audit-id", "2"}},
		{"oversized ID", []string{"--audit-id", "9223372036854775808"}},
		{"unknown action", []string{"--action", "future-action"}},
		{"duplicate action", []string{"--action", "retire", "--action", "retire"}},
		{"bad outcome", []string{"--outcome", "maybe"}},
		{"bad denial mode", []string{"--denials", "none"}},
		{"zero limit", []string{"--limit", "0"}},
		{"oversized limit", []string{"--limit", "101"}},
		{"empty machine", []string{"--machine="}},
		{"padded principal", []string{"--principal", " user"}},
		{"control capability", []string{"--capability", "cap\nability"}},
		{"bad from", []string{"--from", "2026-09-08"}},
		{"fractional from", []string{"--from", "2026-09-08T12:00:00.1Z"}},
		{"reverse window", []string{"--from", "2026-09-09T00:00:00Z", "--to", "2026-09-08T00:00:00Z"}},
		{"oversized cursor", []string{"--cursor", strings.Repeat("a", 2049)}},
		{"mixed transport", []string{"--hub-url", "http://100.64.0.9:8787", "--db", "/tmp/not-used"}},
		{"duplicate scalar", []string{"--outcome", "ok", "--outcome", "failed"}},
		{"duplicate boolean", []string{"--json", "--json"}},
		{"unknown flag", []string{"--raw"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if err := runAuditCommandWithDeps(t.Context(), test.args, &out, &errOut, deps); err == nil {
				t.Fatalf("invalid args %q were accepted", test.args)
			}
			if out.Len() != 0 {
				t.Fatalf("invalid args wrote stdout=%q", out.String())
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("invalid audit arguments reached I/O %d times", got)
	}
	var out, help bytes.Buffer
	if err := runAuditCommandWithDeps(t.Context(), []string{"--help"}, &out, &help, deps); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help error=%v", err)
	}
	for _, want := range []string{"audit [list]", "--hub-url", "--db", "--denials", "latest 50"} {
		if !strings.Contains(help.String(), want) {
			t.Fatalf("audit help missing %q: %s", want, help.String())
		}
	}
	if calls.Load() != 0 || out.Len() != 0 {
		t.Fatalf("help reached I/O=%d stdout=%q", calls.Load(), out.String())
	}
}

func assertNoPagingInternals(t *testing.T, output string) {
	t.Helper()
	for _, removed := range []string{"consistency", "ceiling", "schema", "writer sequence", "write order"} {
		if strings.Contains(strings.ToLower(output), removed) {
			t.Errorf("text output includes %q", removed)
		}
	}
}

func TestAuditCLIHumanOutputIsTerminalSafeAndExplicitAboutUnknownEvidence(t *testing.T) {
	at := time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)
	unsafe := "value\r\n\x1b]2;owned\a"
	result := operator.AuditListResult{
		SchemaVersion: operator.AuditReadSchemaVersion, Consistency: operator.AuditReadConsistency,
		EvaluatedAt: at, MatchedTotal: 2, Total: 1, UnknownOutcome: 1,
		Denials: operator.AuditDenials{Mode: operator.AuditDenialsSampled, Matched: 1, Omitted: 1},
		Items: []operator.AuditEvent{{AuditID: 7, Action: unsafe, Subject: unsafe, SourceAddr: unsafe,
			Issues: []string{"invalid_at", "unknown_action", "unknown_outcome"}, AlteredFields: []string{}}},
	}
	var out bytes.Buffer
	if err := writeAuditList(&out, result, false, "HTTP operator API"); err != nil {
		t.Fatal(err)
	}
	assertNoPagingInternals(t, out.String())
	if strings.ContainsAny(out.String(), "\x1b\r\a") || !strings.Contains(out.String(), `\x1b`) ||
		!strings.Contains(out.String(), `\r\n`) || !strings.Contains(out.String(), "time unreadable") ||
		!strings.Contains(out.String(), "unknown outcome 1") || !strings.Contains(out.String(), "omitted 1") ||
		!strings.Contains(out.String(), at.Format(time.RFC3339)) || !strings.Contains(out.String(), "Newest first.") {
		t.Fatalf("unsafe or ambiguous audit output=%q", out.String())
	}
}

func TestAuditCLIMaintenanceRoutingKeepsHTTPRemoteAndDirectFenced(t *testing.T) {
	dbPath, _ := directDBFixture(t)
	t.Setenv("CLAWCTL_DB", dbPath)
	if err := os.WriteFile(upgradeMaintenanceMarker(dbPath), []byte(upgradeMaintenanceContents), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{
		{"audit", "--hub-url", "http://100.64.0.9:8787"},
		{"audit", "list", "--db", dbPath},
	} {
		if err := rejectTopLevelCLIWhileUpgradeMaintenance("audit", argv); err != nil {
			t.Fatalf("audit read transport was coupled to default marker argv=%q: %v", argv, err)
		}
	}
	deps := productionMachineCommandDeps()
	deps.verifyHubStopped = func(context.Context, string) error {
		t.Fatal("exact-target maintenance refusal reached stopped proof")
		return nil
	}
	var out, errOut bytes.Buffer
	err := runAuditCommandWithDeps(t.Context(), []string{"--db", dbPath}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "direct DB") || out.Len() != 0 {
		t.Fatalf("direct audit read bypassed exact marker: err=%v stdout=%q stderr=%q", err, out.String(), errOut.String())
	}
}

func TestTheAuditCLINamesTheStateWhenARowHasNoReadableSubject(t *testing.T) {
	const readableSubject = "verifier-under-audit"
	result := operator.AuditListResult{
		SchemaVersion: operator.AuditReadSchemaVersion,
		Consistency:   operator.AuditReadConsistency,
		EvaluatedAt:   time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC),
		Items: []operator.AuditEvent{
			{AuditID: 1, Action: string(store.AuditVerifierRegister), Subject: ""},
			{AuditID: 2, Action: string(store.AuditVerifierRevoke), Subject: readableSubject},
		},
	}
	var out bytes.Buffer
	if err := writeAuditList(&out, result, false, "HTTP operator API"); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "target unreadable"; !strings.Contains(got, want) {
		t.Errorf("got audit output %q, expected it to contain %q；審計表把沒有對象的那一列印成一個空欄，讀表的人分不出「這列沒有對象」與「這格漏印了」，他會去查一個其實不存在的對象。", got, want)
	}
	if got := out.String(); !strings.Contains(got, readableSubject) {
		t.Errorf("got audit output %q, expected it to contain %q；把有對象的列也蓋成「對象無法判讀」，稽核者會失去他本來讀得到的對象名。", got, readableSubject)
	}
}

func TestAuditCLICurrentDeviceNames(t *testing.T) {
	st := boundaryStore(t)
	mux := http.NewServeMux()
	(&hub{store: st}).operatorRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	names := map[string]string{}
	for _, name := range []string{"sample-host-1", "sample-host-2"} {
		id, _, err := st.CreateEnrollTokenFor(name, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.RecordAudit(store.AuditEntry{Action: store.AuditFindingReopen, MachineID: id, Subject: "credential.health / sample-provider", OK: true}); err != nil {
			t.Fatal(err)
		}
		names[id] = name + "-new"
		if _, err := st.DB().Exec("UPDATE machine_registry SET display_name=? WHERE machine_id=?", names[id], id); err != nil {
			t.Fatal(err)
		}
	}
	for _, asJSON := range []bool{false, true} {
		args := []string{"list", "--hub-url", base, "--action", "finding-reopen"}
		if asJSON {
			args = append(args, "--json")
		}
		var out, stderr bytes.Buffer
		if err := runAuditCommandWithDeps(t.Context(), args, &out, &stderr, deps); err != nil {
			t.Fatal(err)
		}
		if !asJSON {
			for _, name := range names {
				if !strings.Contains(out.String(), name) {
					t.Errorf("missing CLI device name %s", name)
				}
			}
			continue
		}
		var page struct {
			Items []struct {
				ID      string `json:"machine_id"`
				Name    string `json:"machine_name"`
				Subject string `json:"subject"`
			} `json:"items"`
		}
		if err := json.Unmarshal(out.Bytes(), &page); err != nil || len(page.Items) != 2 {
			t.Fatalf("HTTP audit JSON: %v", err)
		}
		for _, item := range page.Items {
			if item.Name == "" || item.Name != names[item.ID] || item.Subject != "credential.health / sample-provider" {
				t.Errorf("wrong current machine_name or subject for %s", item.ID)
			}
		}
	}
}

func TestAuditCollectionTargetThroughAPIAndCLI(t *testing.T) {
	f := observedOperatorFixture(t)
	server := httptest.NewServer(f.mux)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	for _, c := range []struct {
		action store.AuditAction
		target string
		issue  string
	}{
		{store.AuditServiceTokenList, "all service tokens", ""},
		{store.AuditServiceTokenRevoke, "target unreadable", "empty_subject"},
	} {
		if err := f.store.RecordAudit(store.AuditEntry{Action: c.action, OK: true}); err != nil {
			t.Fatal(err)
		}
		res := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/audit-events?action="+string(c.action), "", "")
		var result operator.AuditListResult
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &result) != nil || len(result.Items) != 1 {
			t.Fatalf("%s: expected one API event, got status %d and %d items", c.action, res.Code, len(result.Items))
		}
		item := result.Items[0]
		if item.Subject != "" || item.Issues == nil || strings.Join(item.Issues, ",") != c.issue {
			t.Errorf("%s: subject=%q issues=%#v", c.action, item.Subject, item.Issues)
		}
		var out, stderr bytes.Buffer
		if err := runAuditCommandWithDeps(t.Context(), []string{"list", "--hub-url", base, "--action", string(c.action)}, &out, &stderr, deps); err != nil {
			t.Fatalf("%s: %v", c.action, err)
		}
		if !strings.Contains(out.String(), c.target) || strings.Contains(out.String(), "empty_subject") ||
			(c.issue == "" && strings.Contains(out.String(), "target unreadable")) {
			t.Errorf("%s: expected CLI target %q, got %q", c.action, c.target, out.String())
		}
	}
}

func TestAuditIDThroughAPIAndCLI(t *testing.T) {
	f := observedOperatorFixture(t)
	at := time.Now().UTC().Truncate(time.Second)
	for _, subject := range []string{"sample-a", "sample-b"} {
		if err := f.store.RecordAudit(store.AuditEntry{At: at, MachineID: f.machine.id, Action: store.AuditFindingDefer, Subject: subject, OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := f.store.ListAuditReads(store.AuditReadFilter{Limit: 1})
	if err != nil || len(page.Items) != 1 {
		t.Fatal("missing audit row")
	}
	key := strconv.FormatInt(page.Items[0].AuditID, 10)
	server := httptest.NewServer(f.mux)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	api := func(query string, want int) []byte {
		t.Helper()
		res := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/audit-events?"+query, "", "")
		if res.Code != want {
			t.Errorf("audit HTTP %d, want %d", res.Code, want)
			return nil
		}
		return res.Body.Bytes()
	}
	check := func(data []byte) {
		var result operator.AuditListResult
		if err := json.Unmarshal(data, &result); err != nil || result.Total != 1 || result.MatchedTotal != 1 || result.NextCursor != nil || len(result.Items) != 1 || result.Items[0].AuditID != page.Items[0].AuditID || result.Items[0].Subject != "sample-b" {
			t.Error("expected only the selected audit event")
		}
	}
	check(api("audit_id="+key, 200))
	var out, stderr bytes.Buffer
	if err := runAuditCommandWithDeps(t.Context(), []string{"list", "--hub-url", base, "--json", "--audit-id", key}, &out, &stderr, deps); err != nil {
		t.Errorf("CLI audit ID: %v", err)
	} else {
		check(out.Bytes())
	}
	for _, invalid := range []string{"", "0", "01", "-1", "%2B1", "bad", "9223372036854775808", "1&audit_id=2"} {
		api("audit_id="+invalid, 400)
	}
	var first operator.AuditListResult
	if err := json.Unmarshal(api("limit=1", 200), &first); err != nil || first.NextCursor == nil {
		t.Fatal("missing cursor")
	}
	api("audit_id="+key+"&cursor="+*first.NextCursor, 400)
}
