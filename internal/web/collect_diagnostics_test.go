package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// diagnosticsCapableMachine brings a healthy device online whose latest
// check-in says its agent can collect diagnostics.
func diagnosticsCapableMachine(t *testing.T, st *store.Store, name string) string {
	t.Helper()
	id := onlineMachine(t, st, name)
	latest := checkin(time.Now().UTC())
	latest.CollectDiagnosticsV1 = true
	if err := st.RecordCheckin(id, latest, latest.SentAt); err != nil {
		t.Fatal(err)
	}
	return id
}

// createWebCollectDiagnostics previews and creates one collect diagnostics
// job through the console and returns the response of the create.
func createWebCollectDiagnostics(t *testing.T, s *Server, id, name string) (*http.Response, url.Values) {
	t.Helper()
	preview := postForm(t, s, "/machines/"+id+"/collect-diagnostics-preview", url.Values{
		"timeout": {"60"}, "reason": {"agent stopped reporting"},
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", preview.Code, preview.Body.String())
	}
	body := preview.Body.String()
	form := url.Values{
		"timeout":         {"60"},
		"confirm":         {name},
		"reason":          {"agent stopped reporting"},
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
	}
	return postForm(t, s, "/machines/"+id+"/collect-diagnostics-jobs", form).Result(), form
}

// sendWebDiagnosticsBundle plays the Agent's side up to the bundle: it claims
// the job, starts it and sends one bundle event under its lease.
func sendWebDiagnosticsBundle(t *testing.T, st *store.Store, jobID, machineID string) {
	t.Helper()
	now := time.Now().UTC()
	token, err := st.ClaimJob(jobID, machineID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJobEvent(jobID, machineID, token, 1, "start", `{}`, now, now); err != nil {
		t.Fatal(err)
	}
	uptime := int64(7200)
	raw, err := json.Marshal(model.DiagnosticsBundle{
		SchemaVersion: model.DiagnosticsBundleSchemaVersion, CollectedAt: now,
		Agent: model.DiagnosticsAgent{Version: "v0.1.0", OS: "linux", Arch: "amd64", GoVersion: "go1.27.5",
			StartedAt: now.Add(-time.Hour)},
		Host:    model.DiagnosticsHost{UptimeSeconds: &uptime, RootDiskFreeBytes: 1 << 30, RootDiskTotalBytes: 4 << 30},
		Journal: []model.DiagnosticsJournalEntry{{ResourceKind: "device", ResourceID: "diagnostics", MaxSeen: 1}},
		RecentLog: model.DiagnosticsRecentLog{Lines: []string{"agent: check-in sent", "agent: job started"},
			OmittedLines: 3, RedactedLines: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJobEvent(jobID, machineID, token, 2, model.CollectDiagnosticsEventPhase, string(raw), now, now); err != nil {
		t.Fatal(err)
	}
}

func TestCollectDiagnosticsWebPreviewApplyAndReadTheBundle(t *testing.T) {
	s, st := newServer(t)
	id := diagnosticsCapableMachine(t, st, "diag-web")
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}

	viewOnly := renderWithCapabilities(t, s, "/machines/"+id, operatorauth.CapabilityNames{View: names.View})
	if strings.Contains(viewOnly, `action="/machines/`+id+`/collect-diagnostics-preview"`) {
		t.Fatal("a view-only operator was offered the diagnostics form")
	}
	operate := renderWithCapabilities(t, s, "/machines/"+id, operatorauth.CapabilityNames{
		View: names.View, Operate: names.Operate,
	})
	if !strings.Contains(operate, `action="/machines/`+id+`/collect-diagnostics-preview"`) ||
		!strings.Contains(operate, `id="action-collect-diagnostics"`) {
		t.Fatalf("operate device page has no diagnostics form: %s", operate)
	}

	preview := postForm(t, s, "/machines/"+id+"/collect-diagnostics-preview", url.Values{
		"timeout": {"60"}, "reason": {"agent stopped reporting"},
	})
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "Confirm collecting diagnostics from diag-web") ||
		!strings.Contains(body, "<td>Yes</td>") ||
		!strings.Contains(body, `action="/machines/`+id+`/collect-diagnostics-jobs"`) ||
		preview.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview status=%d headers=%v body=%s", preview.Code, preview.Header(), body)
	}

	created, form := createWebCollectDiagnostics(t, s, id, "diag-web")
	location := created.Header.Get("Location")
	if created.StatusCode != http.StatusSeeOther || !strings.HasPrefix(location, "/jobs/") ||
		!strings.HasSuffix(location, "/diagnostics") {
		t.Fatalf("apply status=%d location=%q", created.StatusCode, location)
	}
	jobID := strings.TrimSuffix(strings.TrimPrefix(location, "/jobs/"), "/diagnostics")
	if got := countWebRows(t, st, "jobs"); got != 1 {
		t.Fatalf("jobs=%d", got)
	}
	entries, err := st.Audit(id, 10)
	if err != nil || len(entries) != 1 || entries[0].Action != store.AuditCollectDiagnostics || !entries[0].OK {
		t.Fatalf("audit=%+v err=%v", entries, err)
	}
	replay := postForm(t, s, "/machines/"+id+"/collect-diagnostics-jobs", form)
	if replay.Code != http.StatusSeeOther || replay.Header().Get("Location") != location ||
		countWebRows(t, st, "jobs") != 1 {
		t.Fatalf("replay status=%d headers=%v", replay.Code, replay.Header())
	}

	waiting := get(t, s, location)
	if !strings.Contains(waiting, "The agent has not sent its bundle yet.") ||
		strings.Contains(waiting, "Recent agent log") {
		t.Fatalf("waiting page: %s", waiting)
	}
	if job := get(t, s, "/jobs/"+jobID); !strings.Contains(job, `href="`+location+`"`) {
		t.Fatalf("job page does not link the bundle: %s", job)
	}

	sendWebDiagnosticsBundle(t, st, jobID, id)
	english := get(t, s, location)
	for _, want := range []string{
		"Diagnostics from diag-web", "Recent agent log", "agent: check-in sent", "agent: job started",
		"2 lines shown, 3 older lines left out, 1 lines had text removed.", "1.0 GiB free of 4.0 GiB",
		"7200 sec", "The agent could not read this", "device/diagnostics", "linux/amd64",
	} {
		if !strings.Contains(english, want) {
			t.Fatalf("bundle page lacks %q: %s", want, english)
		}
	}
	if strings.Contains(english, "The agent has not sent its bundle yet.") {
		t.Fatalf("bundle page still says it is waiting: %s", english)
	}
	chinese := getInLanguage(t, s, location, "zh-Hant")
	for _, want := range []string{"diag-web 的診斷資料", "Agent 最近的日誌", "剩 1.0 GiB，共 4.0 GiB", "Agent 讀不到這一項"} {
		if !strings.Contains(chinese, want) {
			t.Fatalf("zh-Hant bundle page lacks %q: %s", want, chinese)
		}
	}
}

func TestCollectDiagnosticsWebBlocksAnAgentThatCannotCollect(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "diag-old-agent")
	preview := postFormInLanguage(t, s, "/machines/"+id+"/collect-diagnostics-preview", url.Values{
		"timeout": {"60"}, "reason": {"agent stopped reporting"},
	}, "zh-Hant")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "確認收集 diag-old-agent 的診斷資料") ||
		!strings.Contains(body, "<td>尚未確認</td>") ||
		!strings.Contains(body, "最近一次報到沒有確認這個 Agent 能收集診斷資料") ||
		strings.Contains(body, "collect-diagnostics-jobs") || strings.Contains(body, "建立診斷工作單") {
		t.Fatalf("preview status=%d body=%s", preview.Code, body)
	}
	if got := countWebRows(t, st, "jobs"); got != 0 {
		t.Fatalf("jobs=%d", got)
	}
}

func TestCollectDiagnosticsWebRefusesMissingReasonAndBadTimeout(t *testing.T) {
	s, st := newServer(t)
	id := diagnosticsCapableMachine(t, st, "diag-refusals")
	for name, form := range map[string]url.Values{
		"no reason":  {"timeout": {"60"}},
		"not number": {"timeout": {"soon"}, "reason": {"r"}},
		"over 300":   {"timeout": {"301"}, "reason": {"r"}},
		"zero":       {"timeout": {"0"}, "reason": {"r"}},
	} {
		res := postForm(t, s, "/machines/"+id+"/collect-diagnostics-preview", form)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "Diagnostics preview not created") {
			t.Fatalf("%s: status=%d body=%s", name, res.Code, res.Body.String())
		}
	}
	if got := countWebRows(t, st, "jobs"); got != 0 {
		t.Fatalf("jobs=%d", got)
	}
}

func TestJobDiagnosticsPageRefusesAnotherKindOfJob(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "diag-other-job")
	jobID, _, _ := createWebJob(t, st, id, false)
	rec := getWithLanguage(t, s, "/jobs/"+jobID+"/diagnostics", nil, "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "No diagnostics job has this ID.") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if job := get(t, s, "/jobs/"+jobID); strings.Contains(job, `href="/jobs/`+jobID+`/diagnostics"`) {
		t.Fatalf("another kind of job links a diagnostics bundle: %s", job)
	}
}
