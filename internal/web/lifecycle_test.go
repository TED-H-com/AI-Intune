package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestLifecycleSubmenuReviewsCandidates(t *testing.T) {
	s, st := newServer(t)
	activeID := onlineMachine(t, st, "same-name")
	retiredID := onlineMachine(t, st, "retired-only")
	if err := st.RetireMachine(retiredID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	empty := getInLanguage(t, s, "/machines/lifecycle", "zh-Hant")
	if !strings.Contains(empty, "沒有待整理的名冊列。") || strings.Contains(empty, activeID) || strings.Contains(empty, retiredID) || strings.Contains(empty, `aria-label="名冊整理分頁"`) {
		t.Fatal("reporting or retired entry shown as candidate")
	}
	now := time.Now().UTC()
	if _, err := st.DB().Exec(`INSERT INTO machine_registry(machine_id,display_name,created_at) VALUES('review-candidate','same-name',?)`, now.Add(-25*time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	body := getInLanguage(t, s, "/machines/lifecycle", "zh-Hant")
	for _, want := range []string{"名冊整理", "已建立 25 小時", "建立滿 24 小時", "有同名回報裝置", "從未回報", "沒有有效註冊票券", `role="region" aria-label="待整理名冊列" tabindex="0"`, `href="/machines/review-candidate"`, `href="/machines/` + activeID + `"`, `href="/machines/review-candidate?section=actions#action-lifecycle"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, retiredID) || strings.Contains(body, `action="/machines/review-candidate/lifecycle-preview"`) {
		t.Fatal("review contains roster or mutation form")
	}
	viewer := diskWebRequest(t, s, "GET", "/machines/lifecycle", nil, diskWebPrincipal(false, false, ""), false)
	if viewer.Code != 200 || !strings.Contains(viewer.Body.String(), `href="/machines/review-candidate"`) || !strings.Contains(viewer.Body.String(), activeID) || strings.Contains(viewer.Body.String(), "Review retirement") || strings.Contains(viewer.Body.String(), "#action-lifecycle") {
		t.Fatalf("viewer review: %d %s", viewer.Code, viewer.Body.String())
	}
	_, form := previewMachineLifecycleForm(t, s, "review-candidate", store.MachineLifecycleRetired, "reviewed unused registration")
	form.Set("confirm", "same-name")
	if rec := postForm(t, s, "/machines/review-candidate/retire", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("retire %d %s", rec.Code, rec.Body.String())
	}
	after := getInLanguage(t, s, "/machines/lifecycle", "zh-Hant")
	if strings.Contains(after, "review-candidate") || !strings.Contains(after, "沒有待整理的名冊列。") {
		t.Fatal("retired candidate still listed")
	}
}

func TestLifecycleReviewPagination(t *testing.T) {
	s, st := newServer(t)
	stamp := time.Now().UTC().Add(-25 * time.Hour).Format(time.RFC3339)
	for i := 0; i < 102; i++ {
		id := fmt.Sprintf("web-page-%03d", i)
		if _, err := st.DB().Exec(`INSERT INTO machine_registry(machine_id,display_name,created_at) VALUES(?,?,?)`, id, id, stamp); err != nil {
			t.Fatal(err)
		}
	}
	first := getInLanguage(t, s, "/machines/lifecycle", "zh-Hant")
	match := regexp.MustCompile(`href="(/machines/lifecycle\?cursor=[^"]+)" rel="next"`).FindStringSubmatch(first)
	if len(match) != 2 || strings.Contains(first, "回第一頁") || !strings.Contains(first, "本頁顯示 100 筆，尚有其他候選。") || !strings.Contains(first, "web-page-099") || strings.Contains(first, "web-page-100") {
		t.Fatal("first page/navigation incorrect")
	}
	viewer := diskWebRequest(t, s, "GET", match[1], nil, diskWebPrincipal(false, false, ""), false)
	body := viewer.Body.String()
	if viewer.Code != 200 || !strings.Contains(body, "web-page-100") || !strings.Contains(body, "web-page-101") || strings.Contains(body, "web-page-099") || strings.Contains(body, `rel="next"`) || !strings.Contains(body, `href="/machines/lifecycle">Back to the first page`) || strings.Contains(body, "Review retirement") {
		t.Fatalf("next page: %d %s", viewer.Code, body)
	}
	for _, suffix := range []string{"?", "?cursor=", "?cursor=bad", "?cursor=x&cursor=y", "?limit=1", "?cursor=%zz", "?cursor=" + strings.Repeat("a", 7000)} {
		rec := diskWebRequest(t, s, "GET", "/machines/lifecycle"+suffix, nil, diskWebPrincipal(false, false, ""), false)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "This registry cleanup link is not valid.") || strings.Contains(rec.Body.String(), "web-page-") {
			t.Fatalf("query %q status %d", suffix, rec.Code)
		}
	}
}

func TestLifecycleWebPreviewMakesBearerImpactExplicitAndApplyReplays(t *testing.T) {
	s, st := newServer(t)
	ticket, err := st.CreateEnrollToken("lifecycle-bearer", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	machineID, agentToken, err := st.RedeemEnrollToken(ticket, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: ticket,
		Hostname: "lifecycle-bearer-host", OS: "linux", Arch: "amd64", UnixUser: "tester",
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.AuthenticateAgent(agentToken); err != nil || got != machineID {
		t.Fatalf("initial agent authentication=%q err=%v", got, err)
	}

	preview, form := previewMachineLifecycleForm(t, s, machineID, store.MachineLifecycleRetired, "replace hardware")
	detailBase := "/machines/" + machineID
	assertSubNavigationBody(t, s, "生命週期預覽頁", preview.Body.String(), "Device details navigation", "Actions", map[string]string{
		sectionHref(detailBase, "machine-overview"):     "Overview",
		sectionHref(detailBase, "monitor"):              "Monitor",
		sectionHref(detailBase, "properties"):           "Properties",
		sectionHref(detailBase, "apps-and-credentials"): "Apps and credentials",
		sectionHref(detailBase, "jobs"):                 "Jobs",
		sectionHref(detailBase, "actions"):              "Actions",
		detailBase + "/disk":                            "Disk",
		detailBase + "/timeline":                        "Event timeline",
		detailBase + "/data":                            "Data",
	})
	for _, want := range []string{
		"active → retired", "Bearer token kept", "; authentication allowed → denied",
		"Registry entry kept.", "Heartbeats, observations and state history kept.", "Confirm the device name",
	} {
		if !strings.Contains(preview.Body.String(), want) {
			t.Errorf("retire preview missing %q: %s", want, preview.Body.String())
		}
	}
	assertOneLanguage(t, "lifecycle preview", preview.Body.String(), "en")
	zhPreview, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "replace hardware", "zh-Hant")
	for _, want := range []string{
		"active → retired", "存取權杖已保留", "驗證 允許 → 拒絕",
		"名冊列保留", "心跳、觀測與狀態歷史保留", "確認機器名稱",
	} {
		if !strings.Contains(zhPreview.Body.String(), want) {
			t.Errorf("Traditional Chinese retire preview missing %q: %s", want, zhPreview.Body.String())
		}
	}
	if strings.Contains(preview.Body.String(), "expected=") {
		t.Fatalf("lifecycle preview exposed the legacy expected axis: %s", preview.Body.String())
	}
	if counts := tableCounts(t, st, "audit_log", "operator_idempotency"); counts["audit_log"] != 0 || counts["operator_idempotency"] != 0 {
		t.Fatalf("preview wrote state: %v", counts)
	}

	form.Set("confirm", "lifecycle-bearer")
	first := postForm(t, s, "/machines/"+machineID+"/retire", form)
	second := postForm(t, s, "/machines/"+machineID+"/retire", form)
	if first.Code != http.StatusSeeOther || second.Code != http.StatusSeeOther {
		t.Fatalf("fresh/replay lifecycle apply=%d/%d bodies=%s / %s",
			first.Code, second.Code, first.Body.String(), second.Body.String())
	}
	if _, err := st.AuthenticateAgent(agentToken); err == nil {
		t.Fatal("retired machine's retained bearer still authenticated")
	}
	machine, err := st.GetMachine(machineID)
	if err != nil || machine.RetiredAt == nil || machine.LifecycleRevision != 1 {
		t.Fatalf("retired projection=%+v err=%v", machine, err)
	}
	var transitions int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM machine_registry_lifecycle_events WHERE machine_id=?`, machineID).Scan(&transitions); err != nil {
		t.Fatal(err)
	}
	entries, err := st.Audit(machineID, 10)
	if err != nil || transitions != 1 || len(entries) != 2 || !entries[0].OK || !entries[1].OK ||
		!entries[0].IsOperatorReplay() {
		t.Fatalf("replay evidence transitions=%d audit=%+v err=%v", transitions, entries, err)
	}

	restorePreview, restoreForm := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleActive, "undo retire", "zh-Hant")
	for _, want := range []string{"retired → active", "驗證 拒絕 → 允許", "保留的 Agent 憑證與未過期註冊票證可重新使用"} {
		if !strings.Contains(restorePreview.Body.String(), want) {
			t.Errorf("restore preview missing %q: %s", want, restorePreview.Body.String())
		}
	}
	restoreForm.Set("confirm", "lifecycle-bearer")
	if rec := postForm(t, s, "/machines/"+machineID+"/unretire", restoreForm); rec.Code != http.StatusSeeOther {
		t.Fatalf("restore apply=%d: %s", rec.Code, rec.Body.String())
	}
	if got, err := st.AuthenticateAgent(agentToken); err != nil || got != machineID {
		t.Fatalf("restored retained bearer authentication=%q err=%v", got, err)
	}
}

func TestLifecycleWebRetireDisclosesOpenTerminalSessionsAndRestoreDoesNot(t *testing.T) {
	s, st := newServer(t)
	machineID := onlineMachine(t, st, "lifecycle-terminal-disclosure")
	insertLifecycleOpenSession(t, st, machineID, "web-terminal-a")
	insertLifecycleOpenSession(t, st, machineID, "web-terminal-b")

	retirePreview, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "replace machine", "zh-Hant")
	retireBody := retirePreview.Body.String()
	for _, want := range []string{
		"退役會停止 Agent 驗證、結束套用時仍開啟的終端工作階段，並移出管理分母；憑證、票證、通道與歷史保留。",
		"開啟中的終端工作階段</th><td>2",
	} {
		if !strings.Contains(retireBody, want) {
			t.Errorf("retire preview missing %q: %s", want, retireBody)
		}
	}

	if err := st.RetireMachine(machineID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	insertLifecycleOpenSession(t, st, machineID, "web-terminal-after-retire")
	restorePreview, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleActive, "restore machine", "zh-Hant")
	restoreBody := restorePreview.Body.String()
	for _, forbidden := range []string{"開啟中的終端工作階段", "結束套用時仍開啟的終端工作階段"} {
		if strings.Contains(restoreBody, forbidden) {
			t.Errorf("restore preview rendered retire-only terminal disclosure %q: %s", forbidden, restoreBody)
		}
	}
}

func TestLifecycleTerminalDisclosureCopyExcludesImplementationVocabulary(t *testing.T) {
	templateRaw, err := templateFS.ReadFile("templates/lifecycle_preview.html")
	if err != nil {
		t.Fatal(err)
	}
	cliRaw, err := os.ReadFile("../../cmd/clawctl-hub/machinelifecyclecmd.go")
	if err != nil {
		t.Fatal(err)
	}
	// The web page takes its disclosure from the catalog; the CLI writes its own.
	var disclosureLines []string
	for _, id := range []string{"flows.lifecycle_preview.retire_note", "flows.lifecycle_preview.sessions"} {
		if !strings.Contains(string(templateRaw), `"`+id+`"`) {
			t.Fatalf("lifecycle preview no longer reads %s", id)
		}
		disclosureLines = append(disclosureLines, messages[id].en, messages[id].zhHant)
	}
	// The CLI states one open session and several open sessions in two sentences.
	for _, line := range strings.Split(string(cliRaw), "\n") {
		if strings.Contains(line, "terminal session") {
			disclosureLines = append(disclosureLines, line)
		}
	}
	for _, line := range disclosureLines {
		if !strings.Contains(line, "終端工作階段") && !strings.Contains(strings.ToLower(line), "terminal session") {
			t.Fatalf("disclosure line does not name terminal sessions: %q", line)
		}
	}
	if len(disclosureLines) != 6 {
		t.Fatalf("terminal disclosure lines=%d, want 6: %q", len(disclosureLines), disclosureLines)
	}
	for _, line := range disclosureLines {
		lower := strings.ToLower(line)
		for _, forbidden := range []string{
			"ledger", "registry", "session row", "socket", "relay", "reconciler", "closemachine",
		} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("terminal disclosure contains forbidden vocabulary %q: %s", forbidden, line)
			}
		}
	}
}

func insertLifecycleOpenSession(t *testing.T, st *store.Store, machineID, sessionID string) {
	t.Helper()
	if _, err := st.DB().Exec(`INSERT INTO agent_sessions
		(session_id,machine_id,operator_tailnet_user_id,operator_tailnet_user_login,opened_at)
		VALUES (?,?,?,?,?)`, sessionID, machineID, "web-user", "web@example.com", time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleWebPreviewRejectsBlankReasonWithoutWritingDecisionState(t *testing.T) {
	for _, reason := range []string{"", "   "} {
		t.Run(fmt.Sprintf("reason=%q", reason), func(t *testing.T) {
			s, st := newServer(t)
			machineID := onlineMachine(t, st, "lifecycle-empty-reason")
			preview := postForm(t, s, "/machines/"+machineID+"/lifecycle-preview", url.Values{
				"desired_state":     {"retired"},
				"expected_revision": {"0"},
				"reason":            {reason},
			})
			if preview.Code != http.StatusBadRequest ||
				strings.Contains(preview.Body.String(), `name="idempotency_key"`) {
				t.Fatalf("blank-reason lifecycle preview=%d: %s", preview.Code, preview.Body.String())
			}
			if counts := tableCounts(t, st, "audit_log", "operator_idempotency"); counts["audit_log"] != 0 || counts["operator_idempotency"] != 0 {
				t.Fatalf("blank-reason lifecycle preview wrote decision state: %v", counts)
			}
		})
	}
}

func TestLifecycleWebPreviewBlocksRetireWithNonterminalJob(t *testing.T) {
	s, st := newServer(t)
	machineID := onlineMachine(t, st, "lifecycle-busy")
	createWebJob(t, st, machineID, false)
	machine, err := st.GetMachine(machineID)
	if err != nil {
		t.Fatal(err)
	}
	preview := postFormInLanguage(t, s, "/machines/"+machineID+"/lifecycle-preview", url.Values{
		"desired_state": {"retired"}, "expected_revision": {"0"}, "reason": {"retire busy machine"},
	}, "zh-Hant")
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), "這台機器還有非終態工作單") ||
		!strings.Contains(preview.Body.String(), "非終態工作單</th><td>1") ||
		strings.Contains(preview.Body.String(), `name="idempotency_key"`) {
		t.Fatalf("blocked lifecycle preview=%d: %s", preview.Code, preview.Body.String())
	}
	after, err := st.GetMachine(machineID)
	if err != nil || after.RetiredAt != nil || after.LifecycleRevision != machine.LifecycleRevision {
		t.Fatalf("blocked preview changed lifecycle before=%+v after=%+v err=%v", machine, after, err)
	}
	if counts := tableCounts(t, st, "audit_log", "operator_idempotency"); counts["audit_log"] != 0 || counts["operator_idempotency"] != 0 {
		t.Fatalf("blocked preview wrote decision state: %v", counts)
	}
}

// A device action queued for a device that never claimed it does not hold
// back its retirement: the preview says the retirement withdraws it, and the
// retirement does.
func TestLifecycleWebRetireWithdrawsAQueuedDeviceAction(t *testing.T) {
	s, st := newServer(t)
	machineID := onlineMachine(t, st, "lifecycle-queued")
	desiredID, revision, err := st.CreateDesiredState("machine", machineID, model.DeviceSyncResourceKind,
		model.DeviceSyncResourceID, model.DeviceSyncSpecJSON, "operator:test")
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := st.CreateJob(machineID, desiredID, revision, store.NewJob{ArtifactDigest: "sha256:queued"})
	if err != nil {
		t.Fatal(err)
	}
	zh, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "retire offline device", "zh-Hant")
	if !strings.Contains(zh.Body.String(), "撤回 1 張尚未開始的排隊工作單。") {
		t.Fatalf("zh retire preview does not say it withdraws the queued job: %s", zh.Body.String())
	}
	preview, form := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "retire offline device", "en")
	body := preview.Body.String()
	if !strings.Contains(body, "Withdraws 1 queued job that has not started.") ||
		!strings.Contains(body, "<tr><th>Unfinished jobs</th><td>1</td></tr>") ||
		strings.Contains(body, "This device has jobs that are still running.") || strings.Contains(body, "Jobs still running") {
		t.Fatalf("retire preview with a queued job: %s", body)
	}
	form.Set("confirm", "lifecycle-queued")
	if rec := postForm(t, s, "/machines/"+machineID+"/retire", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("retire = %d: %s", rec.Code, rec.Body.String())
	}
	job, err := st.Job(jobID)
	if err != nil || job.State != deploy.Rejected {
		t.Fatalf("queued job after retirement=%+v err=%v, want rejected", job, err)
	}
	if after, err := st.GetMachine(machineID); err != nil || after.RetiredAt == nil {
		t.Fatalf("device after retirement=%+v err=%v", after, err)
	}
}

func TestLifecycleWebRestoreMakesPendingEnrollmentTicketRedeemableAgain(t *testing.T) {
	s, st := newServer(t)
	machineID, ticket, err := st.CreateEnrollTokenFor("lifecycle-pending", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	preview, retireForm := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "pause enrollment", "zh-Hant")
	for _, want := range []string{"1 張（其中 0 張已過期）", "兌換 允許 → 拒絕"} {
		if !strings.Contains(preview.Body.String(), want) {
			t.Errorf("pending-ticket retire preview missing %q: %s", want, preview.Body.String())
		}
	}
	retireForm.Set("confirm", "lifecycle-pending")
	if rec := postForm(t, s, "/machines/"+machineID+"/retire", retireForm); rec.Code != http.StatusSeeOther {
		t.Fatalf("pending machine retire=%d: %s", rec.Code, rec.Body.String())
	}
	request := model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: ticket,
		Hostname: "pending-host", OS: "linux", Arch: "amd64", UnixUser: "tester",
	}
	if _, _, err := st.RedeemEnrollToken(ticket, request, time.Now().UTC()); !errors.Is(err, store.ErrTokenRetired) {
		t.Fatalf("retired pending ticket redemption err=%v", err)
	}

	restorePreview, restoreForm := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleActive, "resume enrollment", "zh-Hant")
	if !strings.Contains(restorePreview.Body.String(), "兌換 拒絕 → 允許") {
		t.Fatalf("pending-ticket restore impact not explicit: %s", restorePreview.Body.String())
	}
	restoreForm.Set("confirm", "lifecycle-pending")
	if rec := postForm(t, s, "/machines/"+machineID+"/unretire", restoreForm); rec.Code != http.StatusSeeOther {
		t.Fatalf("pending machine restore=%d: %s", rec.Code, rec.Body.String())
	}
	if gotID, agentToken, err := st.RedeemEnrollToken(ticket, request, time.Now().UTC()); err != nil ||
		gotID != machineID || agentToken == "" {
		t.Fatalf("restored pending ticket redemption id=%q token=%t err=%v", gotID, agentToken != "", err)
	}
}

// lifecycleReasonField is a lifecycle reason input as the browser sees it.
type lifecycleReasonField struct {
	Desired string            `json:"desired"`
	Action  string            `json:"action"`
	Attrs   map[string]string `json:"attrs"`
}

type lifecycleReasonPage struct {
	Saved  bool                   `json:"saved"`
	Fields []lifecycleReasonField `json:"fields"`
}

// lifecycleReasonPageAt renders a device page and returns its lifecycle reason
// inputs with every attribute the reason script reads.
func lifecycleReasonPageAt(t *testing.T, s *Server, path, machineID string) lifecycleReasonPage {
	t.Helper()
	body := getInLanguage(t, s, path, "en")
	action := "/machines/" + machineID + "/lifecycle-preview"
	desiredRE := regexp.MustCompile(`<input type="hidden" name="desired_state" value="([^"]*)">`)
	reasonRE := regexp.MustCompile(`<input type="text" name="reason"[^>]*>`)
	attrRE := regexp.MustCompile(`([a-z-]+)(?:="([^"]*)")?`)
	page := lifecycleReasonPage{Saved: strings.Contains(withoutReasonScript(body), "data-reason-saved")}
	for _, form := range strings.Split(body, `action="`+action+`"`)[1:] {
		form, _, _ = strings.Cut(form, "</form>")
		desired, tag := desiredRE.FindStringSubmatch(form), reasonRE.FindString(form)
		if desired == nil || tag == "" {
			t.Fatalf("%s lifecycle form has no target state or reason: %s", path, form)
		}
		attrs := map[string]string{}
		for _, m := range attrRE.FindAllStringSubmatch(strings.TrimSuffix(strings.TrimPrefix(tag, "<input"), ">"), -1) {
			attrs[m[1]] = html.UnescapeString(m[2])
		}
		page.Fields = append(page.Fields, lifecycleReasonField{Desired: desired[1], Action: action, Attrs: attrs})
	}
	return page
}

// The browser keeps a reason draft per form. After an apply, the landing
// page's lifecycle reason starts empty; a refused apply keeps the typed reason.
func TestLifecycleApplyLeavesNextReasonEmpty(t *testing.T) {
	s, st := newServer(t)
	const name = "sample-host-1"
	id := onlineMachine(t, st, name)
	base := "/machines/" + id
	apply := func(desired store.MachineLifecycleState, path, reason, confirm string) *httptest.ResponseRecorder {
		t.Helper()
		_, form := previewMachineLifecycleForm(t, s, id, desired, reason)
		form.Set("confirm", confirm)
		return postForm(t, s, base+"/"+path, form)
	}
	landing := func(rec *httptest.ResponseRecorder, retired bool) lifecycleReasonPage {
		t.Helper()
		location := rec.Header().Get("Location")
		if rec.Code != http.StatusSeeOther || location != base+"?section=actions#actions" {
			t.Fatalf("apply = %d to %q", rec.Code, location)
		}
		if machine, err := st.GetMachine(id); err != nil || (machine.RetiredAt != nil) != retired {
			t.Fatalf("after apply machine=%+v err=%v, want retired=%t", machine, err, retired)
		}
		path, _, _ := strings.Cut(location, "#")
		return lifecycleReasonPageAt(t, s, path, id)
	}
	pages := map[string]lifecycleReasonPage{"before": lifecycleReasonPageAt(t, s, base+"?section=actions", id)}
	if rec := apply(store.MachineLifecycleRetired, "retire", "Retire after hardware swap", "other-host"); rec.Code == http.StatusSeeOther {
		t.Fatalf("retire with another name = %d", rec.Code)
	}
	pages["refused"] = lifecycleReasonPageAt(t, s, base+"?section=actions", id)
	pages["retired"] = landing(apply(store.MachineLifecycleRetired, "retire", "Retire after hardware swap", name), true)
	pages["restored"] = landing(apply(store.MachineLifecycleActive, "unretire", "Back in service", name), false)
	for label, page := range pages {
		for _, field := range page.Fields {
			if value, ok := field.Attrs["value"]; ok {
				t.Errorf("%s page renders the %s reason with %q", label, field.Desired, value)
			}
		}
	}
	encoded, err := json.Marshal(pages)
	if err != nil {
		t.Fatal(err)
	}
	runReasonScript(t, `
const assert = require('node:assert/strict');
class Storage {
  getItem(key) { return this[key] ?? null; }
  setItem(key, value) { this[key] = value; }
  removeItem(key) { delete this[key]; }
}
const sessionStorage = new Storage();
function load(page) {
  const inputs = page.fields.map(field => {
    const attrs = {...field.attrs};
    return {
      desired: field.desired, value: attrs.value ?? '',
      form: {getAttribute: key => key === 'action' ? field.action : null},
      getAttribute: key => key in attrs ? attrs[key] : null,
      hasAttribute: key => key in attrs,
      removeAttribute(key) { delete attrs[key]; },
      after() {}, setCustomValidity() {},
      addEventListener(event, fn) { this['on' + event] = fn; }
    };
  });
  const document = {
    documentElement: {lang: 'en'},
    querySelector: selector => page.saved && selector === '[data-reason-saved]',
    querySelectorAll: selector => selector.includes('name="reason"') ? inputs : [],
    createElement: () => ({setAttribute() {}})
  };
`+ReasonScript+`
  return Object.fromEntries(inputs.map(input => [input.desired, input]));
}
const reasons = inputs => Object.fromEntries(Object.entries(inputs).map(([desired, input]) => [desired, input.value]));
const pages = `+string(encoded)+`;
let inputs = load(pages.before);
assert.deepEqual(reasons(inputs), {retired: ''});
inputs.retired.value = 'Retire after hardware swap';
inputs.retired.oninput();
assert.deepEqual(reasons(load(pages.refused)), {retired: 'Retire after hardware swap'}, 'after a refused retire');
inputs = load(pages.retired);
assert.deepEqual(reasons(inputs), {active: ''}, 'restore reason after retire');
inputs.active.value = 'Back in service';
inputs.active.oninput();
assert.deepEqual(reasons(load(pages.restored)), {retired: ''}, 'retire reason after restore');
`)
}
