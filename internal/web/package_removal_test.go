package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const webRemovalRoot = "/home/example-user/.local/share/clawctl/claude-code"

func managedAppsPanel(body string) string {
	start := strings.Index(body, `id="managed-apps"`)
	if start < 0 {
		return ""
	}
	if end := strings.Index(body[start:], `id="action-`); end > 0 {
		return body[start : start+end]
	}
	return body[start:]
}

// removalMain is the page's main content; the language switch outside it
// names the other language in that language.
func removalMain(body string) string {
	start := strings.Index(body, `id="main-content"`)
	end := strings.Index(body, "</main>")
	if start < 0 || end < start {
		return body
	}
	return body[start:end]
}

// removableMachine is an online Linux device whose Agent removes apps and
// has reported AI-Intune's copy of Claude Code.
func removableMachine(t *testing.T, st *store.Store, name string) string {
	t.Helper()
	id := onlineMachine(t, st, name)
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='Ubuntu 24.04.1 LTS' WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	c := checkin(now)
	c.PackageRemovalV1 = true
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordObservation(id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		ManagedPackages: []model.ManagedPackage{{PackageID: "claude-code", Root: webRemovalRoot,
			Present: true, Current: "2.1.278", Releases: 1}},
		CLITools: []model.CLITool{{Name: "claude", Present: true, OnPath: true,
			Path: webRemovalRoot + "/current/bin/claude", RealPath: webRemovalRoot + "/releases/2.1.278/bin/claude"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTheMachinePageListsAppsAIIntuneInstalledInBothLanguages(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-panel")
	english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{
		"Apps AI-Intune installed", "Claude Code", "Installed, release 2.1.278",
		`action="/apps/packages/claude-code/removal-preview"`, `name="scope_type" value="machine"`,
		`name="scope_id" value="` + id + `"`, "Review removing Claude Code",
		"deletes only AI-Intune&#39;s copy",
	} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	if hasHan(stripTags(english)) {
		t.Fatalf("English panel has Chinese text:\n%s", english)
	}
	chinese := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	for _, want := range []string{"AI-Intune 裝的應用程式", "已安裝，版本 2.1.278", "檢視移除 Claude Code"} {
		if !strings.Contains(chinese, want) {
			t.Fatalf("zh-Hant panel lacks %q:\n%s", want, chinese)
		}
	}

	plain := onlineMachine(t, st, "removal-none")
	if panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+plain, "en")); !strings.Contains(panel,
		"has not reported any app that AI-Intune installed") || strings.Contains(panel, "<form") {
		t.Fatalf("panel with no apps:\n%s", panel)
	}
}

func TestMonitorOnlyAndRetiredDevicesOfferNoRemoval(t *testing.T) {
	s, st := newServer(t)
	watched := removableMachine(t, st, "removal-watched")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`, watched); err != nil {
		t.Fatal(err)
	}
	panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+watched, "en"))
	if !strings.Contains(panel, "monitor only, so AI-Intune does not remove apps") || strings.Contains(panel, "<form") ||
		!strings.Contains(panel, "Claude Code") {
		t.Fatalf("monitor-only panel:\n%s", panel)
	}
	retired := removableMachine(t, st, "removal-retired")
	if err := st.RetireMachine(retired, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	panel = managedAppsPanel(getInLanguage(t, s, "/machines/"+retired, "en"))
	if !strings.Contains(panel, "This device is retired, so AI-Intune does not remove apps") || strings.Contains(panel, "<form") {
		t.Fatalf("retired panel:\n%s", panel)
	}
	// The review page still answers, and says why nothing would change.
	preview := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview",
		url.Values{"scope_type": {"machine"}, "scope_id": {watched}, "reason": {"tidy up"}}, "en")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "monitor only, so AI-Intune does not change it") ||
		!strings.Contains(body, "nothing to confirm") || strings.Contains(body, `action="/apps/packages/claude-code/removals"`) {
		t.Fatalf("monitor-only preview=%d body=%s", preview.Code, body)
	}
}

func TestRemovingFromTheConsoleReviewsThenSendsTheJob(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-apply")
	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"the team moved to another tool"}}
	preview := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "en")
	body := preview.Body.String()
	for _, want := range []string{
		"Remove Claude Code", "From the device removal-apply.", "1 to remove, 0 already gone, 0 not changed",
		"AI-Intune removes its copy of Claude Code. Sign-in state, tokens and settings stay.",
		`action="/apps/packages/claude-code/removals"`, "the team moved to another tool",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("preview lacks %q: %d %s", want, preview.Code, body)
		}
	}
	if preview.Code != http.StatusOK || preview.Header().Get("Cache-Control") != "no-store" || hasHan(stripTags(removalMain(body))) {
		t.Fatalf("preview=%d headers=%v", preview.Code, preview.Header())
	}
	chinese := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "zh-Hant").Body.String()
	for _, want := range []string{"移除 Claude Code", "從裝置 removal-apply。", "1 台要移除"} {
		if !strings.Contains(chinese, want) {
			t.Fatalf("zh-Hant preview lacks %q:\n%s", want, chinese)
		}
	}
	apply := postForm(t, s, "/apps/packages/claude-code/removals", url.Values{
		"scope_type": {"machine"}, "scope_id": {id}, "reason": {"the team moved to another tool"},
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
	})
	if apply.Code != http.StatusSeeOther || apply.Header().Get("Location") != "/machines/"+id+"#managed-apps" {
		t.Fatalf("apply=%d headers=%v body=%s", apply.Code, apply.Header(), apply.Body.String())
	}
	entries, err := st.Audit(id, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].Action != store.AuditPackageRemoval || !entries[0].OK || entries[0].SourceKind != "web" {
		t.Fatalf("audit=%+v", entries)
	}
	// A second review sees the waiting job and offers nothing to confirm.
	again := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "en").Body.String()
	if !strings.Contains(again, "has not finished yet") || !strings.Contains(again, "nothing to confirm") {
		t.Fatalf("second preview:\n%s", again)
	}
	// A stale digest is refused in words, not applied.
	stale := postFormInLanguage(t, s, "/apps/packages/claude-code/removals", url.Values{
		"scope_type": {"machine"}, "scope_id": {id}, "reason": {"again"},
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"idempotency_key": {"web-package-removal-stale"},
	}, "en")
	if stale.Code != http.StatusPreconditionFailed || hasHan(stripTags(removalMain(stale.Body.String()))) {
		t.Fatalf("stale=%d body=%s", stale.Code, stale.Body.String())
	}
}

func TestPackageRemovalReviewRefusesBadInput(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-bad")
	for name, tc := range map[string]struct {
		path string
		form url.Values
		want int
	}{
		"unknown app":     {"/apps/packages/no-such-app/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"x"}}, http.StatusNotFound},
		"unknown device":  {"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {"no-such"}, "reason": {"x"}}, http.StatusNotFound},
		"fleet scope":     {"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"fleet"}, "scope_id": {"x"}, "reason": {"x"}}, http.StatusBadRequest},
		"no reason":       {"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {id}}, http.StatusBadRequest},
		"apply no digest": {"/apps/packages/claude-code/removals", url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"x"}, "idempotency_key": {"k"}}, http.StatusPreconditionRequired},
	} {
		rec := postFormInLanguage(t, s, tc.path, tc.form, "en")
		if rec.Code != tc.want || hasHan(stripTags(removalMain(rec.Body.String()))) {
			t.Errorf("%s: status=%d want %d body=%s", name, rec.Code, tc.want, rec.Body.String())
		}
	}
	for _, path := range []string{"/apps/packages/claude-code/removal-preview", "/apps/packages/claude-code/removals"} {
		if rec := getWithLanguage(t, s, path, nil, "en"); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s status=%d", path, rec.Code)
		}
	}
}

// TestBATServerRemovalSaysItStopsTheServiceAndDeletesItsData checks the
// one package whose removal is more than deleting a copy: the device page
// and the review say, in both languages, that its service stops and the
// token and data in its folder go, and an Agent that cannot stop the
// service is named too old.
func TestBATServerRemovalSaysItStopsTheServiceAndDeletesItsData(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-bat")
	now := time.Now().UTC().Add(time.Second)
	batRoot := strings.TrimSuffix(webRemovalRoot, "claude-code") + "bat-server"
	if err := st.RecordObservation(id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		ManagedPackages: []model.ManagedPackage{{PackageID: "bat-server", Root: batRoot,
			Present: true, Current: "3.2.10", Releases: 1}},
	}, now); err != nil {
		t.Fatal(err)
	}
	english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{
		"BAT Server", `action="/apps/packages/bat-server/removal-preview"`,
		"Removing BAT Server stops its service and deletes AI-Intune&#39;s BAT Server folder, including the access token and data in it.",
		"deletes only AI-Intune&#39;s copy",
	} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	chinese := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	if !strings.Contains(chinese, "移除 BAT Server 會停止它的服務") {
		t.Fatalf("zh-Hant panel lacks the BAT Server sentence:\n%s", chinese)
	}

	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	old := postFormInLanguage(t, s, "/apps/packages/bat-server/removal-preview", form, "en").Body.String()
	if !strings.Contains(old, "This device&#39;s Agent is too old to remove BAT Server. Update the Agent first.") ||
		!strings.Contains(old, "nothing to confirm") {
		t.Fatalf("Agent without the BAT Server capability:\n%s", removalMain(old))
	}

	c := checkin(now.Add(time.Second))
	c.PackageRemovalV1, c.PackageRemovalBATServerV1 = true, true
	if err := st.RecordCheckin(id, c, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	ready := postFormInLanguage(t, s, "/apps/packages/bat-server/removal-preview", form, "en").Body.String()
	if !strings.Contains(ready, "AI-Intune stops BAT Server, takes its service out of systemd and deletes its folder") ||
		!strings.Contains(ready, `action="/apps/packages/bat-server/removals"`) || hasHan(stripTags(removalMain(ready))) {
		t.Fatalf("English review:\n%s", removalMain(ready))
	}
	zh := postFormInLanguage(t, s, "/apps/packages/bat-server/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zh, "AI-Intune 會停止 BAT Server、把它的服務從 systemd 移除") {
		t.Fatalf("zh-Hant review:\n%s", removalMain(zh))
	}
}

// TestNodeRuntimeRemovalNamesAUsersOwnNode checks the runtime's sentences:
// the device page and the review say, in both languages, that only
// AI-Intune's copy goes and a Node of the user's own stays; the review keeps
// the runtime while OpenClaw runs on it.
func TestNodeRuntimeRemovalNamesAUsersOwnNode(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-node")
	now := time.Now().UTC().Add(time.Second)
	nodeRoot := strings.TrimSuffix(webRemovalRoot, "claude-code") + "node-runtime"
	record := func(at time.Time, nodePath string) {
		t.Helper()
		batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at,
			ManagedPackages: []model.ManagedPackage{{PackageID: "node-runtime", Root: nodeRoot,
				Present: true, Current: "22.22.3", Releases: 1}}}
		if nodePath != "" {
			// The gateway runs: the installer's stopped unit alone does not
			// keep the runtime.
			batch.OpenClaw = model.OpenClaw{Present: true, Install: &model.OpenClawInstall{UnitFound: true,
				NodePath: nodePath, ExecStart: nodePath + " /x/index.js gateway --port 18789",
				MainPID: 4242, RunningDir: "/x", RunningDirExists: true}}
		}
		if err := st.RecordObservation(id, batch, at); err != nil {
			t.Fatal(err)
		}
	}
	record(now, nodeRoot+"/current/bin/node")
	english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{"Node runtime", `action="/apps/packages/node-runtime/removal-preview"`,
		"Removing Node runtime deletes only AI-Intune&#39;s copy. A Node of your own stays."} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	chinese := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	if !strings.Contains(chinese, "移除 Node 執行環境只會刪掉 AI-Intune 裝的那一份，你自己的 Node 會留著。") {
		t.Fatalf("zh-Hant panel lacks the Node runtime sentence:\n%s", chinese)
	}

	c := checkin(now.Add(time.Second))
	c.PackageRemovalV1, c.PackageRemovalNodeRuntimeV1 = true, true
	if err := st.RecordCheckin(id, c, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	held := postFormInLanguage(t, s, "/apps/packages/node-runtime/removal-preview", form, "en").Body.String()
	if !strings.Contains(held, "OpenClaw on this device needs Node runtime, so Node runtime stays.") ||
		!strings.Contains(held, "nothing to confirm") {
		t.Fatalf("OpenClaw on AI-Intune's Node:\n%s", removalMain(held))
	}

	record(now.Add(2*time.Second), "/usr/bin/node")
	ready := postFormInLanguage(t, s, "/apps/packages/node-runtime/removal-preview", form, "en").Body.String()
	if !strings.Contains(ready, "AI-Intune deletes its copy of Node runtime. A Node of your own, and the apps that run on it, stay.") ||
		!strings.Contains(ready, `action="/apps/packages/node-runtime/removals"`) || hasHan(stripTags(removalMain(ready))) {
		t.Fatalf("English review:\n%s", removalMain(ready))
	}
	zh := postFormInLanguage(t, s, "/apps/packages/node-runtime/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zh, "AI-Intune 會刪掉它裝的 Node 執行環境。你自己的 Node 和在上面執行的程式都會留著。") {
		t.Fatalf("zh-Hant review:\n%s", removalMain(zh))
	}
}

// TestTheChineseConsoleNamesTheNodeRuntimeInChinese checks that a
// zh-Hant reader sees "Node 執行環境" wherever the console names the Node
// runtime: the device's app row and form, the review page, and the sentence
// that keeps it for OpenClaw. English keeps "Node runtime".
func TestTheChineseConsoleNamesTheNodeRuntimeInChinese(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-node-zh")
	now := time.Now().UTC().Add(time.Second)
	nodeRoot := strings.TrimSuffix(webRemovalRoot, "claude-code") + "node-runtime"
	record := func(at time.Time, nodePath string) {
		t.Helper()
		batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at,
			ManagedPackages: []model.ManagedPackage{{PackageID: "node-runtime", Root: nodeRoot,
				Present: true, Current: "22.22.3", Releases: 1}},
			OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{UnitFound: true,
				NodePath: nodePath, ExecStart: nodePath + " /x/index.js gateway --port 18789",
				MainPID: 4242, RunningDir: "/x", RunningDirExists: true}}}
		if err := st.RecordObservation(id, batch, at); err != nil {
			t.Fatal(err)
		}
	}
	record(now, nodeRoot+"/current/bin/node")
	c := checkin(now.Add(time.Second))
	c.PackageRemovalV1, c.PackageRemovalNodeRuntimeV1 = true, true
	if err := st.RecordCheckin(id, c, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	for _, want := range []string{"<td>Node 執行環境</td>", "為什麼要移除 Node 執行環境？", "檢視移除 Node 執行環境"} {
		if !strings.Contains(panel, want) {
			t.Fatalf("zh-Hant panel lacks %q:\n%s", want, panel)
		}
	}
	if strings.Contains(panel, "Node runtime") {
		t.Fatalf("zh-Hant panel names the Node runtime in English:\n%s", panel)
	}
	if english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en")); !strings.Contains(english, "<td>Node runtime</td>") ||
		strings.Contains(english, "執行環境") {
		t.Fatalf("English panel:\n%s", english)
	}

	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	held := removalMain(postFormInLanguage(t, s, "/apps/packages/node-runtime/removal-preview", form, "zh-Hant").Body.String())
	for _, want := range []string{"移除 Node 執行環境", "這台的 OpenClaw 需要 Node 執行環境，所以 Node 執行環境會留著。"} {
		if !strings.Contains(held, want) {
			t.Fatalf("zh-Hant review while OpenClaw needs it lacks %q:\n%s", want, held)
		}
	}
	if strings.Contains(held, "Node runtime") {
		t.Fatalf("zh-Hant review names the Node runtime in English:\n%s", held)
	}

	record(now.Add(2*time.Second), "/usr/bin/node")
	ready := removalMain(postFormInLanguage(t, s, "/apps/packages/node-runtime/removal-preview", form, "zh-Hant").Body.String())
	for _, want := range []string{"下面每台裝置都列出移除 Node 執行環境會對它做什麼。", `action="/apps/packages/node-runtime/removals"`} {
		if !strings.Contains(ready, want) {
			t.Fatalf("zh-Hant review lacks %q:\n%s", want, ready)
		}
	}
	if strings.Contains(ready, "Node runtime") {
		t.Fatalf("zh-Hant review names the Node runtime in English:\n%s", ready)
	}
	english := removalMain(postFormInLanguage(t, s, "/apps/packages/node-runtime/removal-preview", form, "en").Body.String())
	if !strings.Contains(english, "Remove Node runtime") || hasHan(stripTags(english)) {
		t.Fatalf("English review:\n%s", english)
	}
}

// TestOpenClawRemovalOnTheInstallersUnitAndHandBack checks OpenClaw's
// sentences: the device page and the review say, in both languages, that
// AI-Intune stops OpenClaw on the installer's unit and keeps ~/.openclaw; on
// a unit of the user's own the review hands OpenClaw back with both versions,
// or says why it cannot yet.
func TestOpenClawRemovalOnTheInstallersUnitAndHandBack(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-openclaw")
	now := time.Now().UTC().Add(time.Second)
	root := strings.TrimSuffix(webRemovalRoot, "claude-code") + "openclaw"
	const ownUnit = "/home/example-user/.config/systemd/user/openclaw-gateway.service"
	recordOwn := func(at time.Time, managed bool, own model.OpenClawInstall) {
		t.Helper()
		own.UnitFound, own.UnitPath, own.UnitManaged = true, ownUnit, managed
		if err := st.RecordObservation(id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at,
			ManagedPackages: []model.ManagedPackage{{PackageID: "openclaw", Root: root,
				Present: true, Current: "2026.6.4", Releases: 1}},
			OpenClaw: model.OpenClaw{Present: true, Install: &own},
		}, at); err != nil {
			t.Fatal(err)
		}
	}
	record := func(at time.Time, managed bool) { recordOwn(at, managed, model.OpenClawInstall{}) }
	record(now, true)
	english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{"OpenClaw", `action="/apps/packages/openclaw/removal-preview"`,
		"Removing OpenClaw takes AI-Intune&#39;s copy out of systemd and deletes it, including its rollback copies. On the installer&#39;s service OpenClaw stops; on a service of your own it goes back to your own install. Your OpenClaw data in ~/.openclaw stays."} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	chinese := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	if !strings.Contains(chinese, "在你自己的服務上，OpenClaw 會交還給你自己的安裝") ||
		!strings.Contains(chinese, "你在 ~/.openclaw 的 OpenClaw 資料會留著") {
		t.Fatalf("zh-Hant panel lacks the OpenClaw sentence:\n%s", chinese)
	}

	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	old := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "en").Body.String()
	if !strings.Contains(old, "This device&#39;s Agent is too old to remove OpenClaw. Update the Agent first.") {
		t.Fatalf("Agent without the OpenClaw capability:\n%s", removalMain(old))
	}
	c := checkin(now.Add(time.Second))
	c.PackageRemovalV1, c.PackageRemovalOpenClawV1 = true, true
	if err := st.RecordCheckin(id, c, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	ready := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "en").Body.String()
	if !strings.Contains(ready, "AI-Intune stops OpenClaw, takes it out of systemd and deletes its copy, including its rollback copies. Your OpenClaw data in ~/.openclaw stays, and OpenClaw does not run again until it is installed again.") ||
		!strings.Contains(ready, `action="/apps/packages/openclaw/removals"`) || hasHan(stripTags(removalMain(ready))) {
		t.Fatalf("English review:\n%s", removalMain(ready))
	}
	zh := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zh, "AI-Intune 會停止 OpenClaw、把它從 systemd 移除，並刪掉它裝的那一份") {
		t.Fatalf("zh-Hant review:\n%s", removalMain(zh))
	}

	// A unit of the user's own, with an Agent that cannot hand OpenClaw back.
	record(now.Add(2*time.Second), false)
	held := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "en").Body.String()
	if !strings.Contains(held, "This device&#39;s Agent is too old to hand OpenClaw back to a service of your own ("+ownUnit+"). Update the Agent first.") ||
		!strings.Contains(held, "nothing to confirm") || hasHan(stripTags(removalMain(held))) {
		t.Fatalf("an Agent that cannot hand OpenClaw back:\n%s", removalMain(held))
	}
	zhHeld := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zhHeld, "這台的 Agent 版本太舊，無法把 OpenClaw 交還給你自己的服務（"+ownUnit+"）。請先更新 Agent。") {
		t.Fatalf("zh-Hant review with an Agent that cannot hand OpenClaw back:\n%s", removalMain(zhHeld))
	}

	c = checkin(now.Add(3 * time.Second))
	c.PackageRemovalV1, c.PackageRemovalOpenClawV1, c.PackageRemovalOpenClawHandBackV1 = true, true, true
	if err := st.RecordCheckin(id, c, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	waiting := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(waiting, "Agent 還沒回報你自己的服務怎麼啟動 OpenClaw。請等它下一次回報。") {
		t.Fatalf("zh-Hant review before the Agent reports the user's own start:\n%s", removalMain(waiting))
	}

	const reason = `cannot read its ExecStart "node $ENTRY": it uses a $ variable`
	recordOwn(now.Add(4*time.Second), false, model.OpenClawInstall{OwnReason: reason})
	unread := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "en").Body.String()
	if !strings.Contains(unread, "OpenClaw on this device runs from a service of your own ("+ownUnit+"), and AI-Intune could not read how that service starts OpenClaw without AI-Intune&#39;s drop-in: cannot read its ExecStart &#34;node $ENTRY&#34;: it uses a $ variable. OpenClaw stays. To hand it back yourself, delete zz-clawctl-release.conf") ||
		!strings.Contains(unread, "nothing to confirm") {
		t.Fatalf("a start command the Agent cannot read:\n%s", removalMain(unread))
	}
	zhUnread := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zhUnread, "這台上的 OpenClaw 是由你自己的服務（"+ownUnit+"）執行，而 AI-Intune 讀不出那個服務在沒有 AI-Intune 的 drop-in 設定檔時怎麼啟動 OpenClaw：") ||
		!strings.Contains(zhUnread, "OpenClaw 會留著。要自己交還，請刪掉服務 drop-in 資料夾裡的 zz-clawctl-release.conf") {
		t.Fatalf("zh-Hant review of a start command the Agent cannot read:\n%s", removalMain(zhUnread))
	}

	recordOwn(now.Add(5*time.Second), false, model.OpenClawInstall{OwnExecStart: "/opt/node24/bin/node /srv/openclaw/dist/index.js gateway --port 18789",
		OwnNodePath: "/opt/node24/bin/node", OwnRunningDir: "/srv/openclaw", OwnVersion: "2026.5.20"})
	handBack := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "en").Body.String()
	if !strings.Contains(handBack, "AI-Intune hands OpenClaw back to your own install (version 2026.5.20 on /opt/node24/bin/node) and deletes its release 2026.6.4 and its drop-in. Your configuration and data in ~/.openclaw stay, including gateway.mode=local. Your own version is older than AI-Intune&#39;s release, which may have changed this data. If OpenClaw is running and your own version does not start, AI-Intune puts its release back and deletes nothing.") ||
		!strings.Contains(handBack, `action="/apps/packages/openclaw/removals"`) || hasHan(stripTags(removalMain(handBack))) {
		t.Fatalf("English hand-back review:\n%s", removalMain(handBack))
	}
	zhHandBack := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zhHandBack, "AI-Intune 會把 OpenClaw 交還給你自己的安裝（2026.5.20 版，用 /opt/node24/bin/node 執行），並刪掉它的版本 2026.6.4 和它的 drop-in 設定檔。你在 ~/.openclaw 裡的設定和資料會留著，包括 gateway.mode=local。你自己的版本比 AI-Intune 的版本舊") {
		t.Fatalf("zh-Hant hand-back review:\n%s", removalMain(zhHandBack))
	}
}

// TestHermesRemovalSaysItsDataStays checks Hermes Agent's sentences: the
// device page and the review say, in both languages, that its image and
// settings go and the user's Hermes data stays, and an Agent that cannot
// remove Hermes is too old.
func TestHermesRemovalSaysItsDataStays(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-hermes")
	now := time.Now().UTC().Add(time.Second)
	env := strings.TrimSuffix(webRemovalRoot, ".local/share/clawctl/claude-code") + ".config/clawctl/hermes.env"
	if err := st.RecordObservation(id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		ManagedPackages: []model.ManagedPackage{{PackageID: "hermes-agent", Root: env,
			Present: true, Current: "2026.5.16"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{"Hermes Agent", `action="/apps/packages/hermes-agent/removal-preview"`,
		"Removing Hermes Agent stops it, takes it out of systemd and deletes AI-Intune&#39;s image and settings for it. Your Hermes data in ~/.local/share/clawctl/hermes/data stays."} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	chinese := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	if !strings.Contains(chinese, "移除 Hermes Agent 會停止它、把它從 systemd 移除") ||
		!strings.Contains(chinese, "你在 ~/.local/share/clawctl/hermes/data 的 Hermes 資料會留著") {
		t.Fatalf("zh-Hant panel lacks the Hermes sentence:\n%s", chinese)
	}

	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	old := postFormInLanguage(t, s, "/apps/packages/hermes-agent/removal-preview", form, "en").Body.String()
	if !strings.Contains(old, "This device&#39;s Agent is too old to remove Hermes Agent. Update the Agent first.") {
		t.Fatalf("Agent without the Hermes capability:\n%s", removalMain(old))
	}
	c := checkin(now.Add(time.Second))
	c.PackageRemovalV1, c.PackageRemovalHermesV1 = true, true
	if err := st.RecordCheckin(id, c, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	ready := postFormInLanguage(t, s, "/apps/packages/hermes-agent/removal-preview", form, "en").Body.String()
	if !strings.Contains(ready, "AI-Intune stops Hermes Agent, takes it out of systemd and deletes its image and settings. Your Hermes data in ~/.local/share/clawctl/hermes/data stays, and Hermes Agent does not run again until it is installed again.") ||
		!strings.Contains(ready, `action="/apps/packages/hermes-agent/removals"`) || hasHan(stripTags(removalMain(ready))) {
		t.Fatalf("English review:\n%s", removalMain(ready))
	}
	zh := postFormInLanguage(t, s, "/apps/packages/hermes-agent/removal-preview", form, "zh-Hant").Body.String()
	if !strings.Contains(zh, "AI-Intune 會停止 Hermes Agent、把它從 systemd 移除，並刪掉它的映像檔與設定") {
		t.Fatalf("zh-Hant review:\n%s", removalMain(zh))
	}
}

// A Mac and a Windows PC remove the AI CLIs the same way Linux does. The
// services stay Linux only, and a Windows PC is refused them with the systems
// named as people write them, in both languages.
func TestAICLIRemovalOnAMacAndWindows(t *testing.T) {
	s, st := newServer(t)
	mac := removableMachine(t, st, "removal-mac")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='macOS 15.2' WHERE machine_id=?`, mac); err != nil {
		t.Fatal(err)
	}
	panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+mac, "en"))
	if !strings.Contains(panel, `action="/apps/packages/claude-code/removal-preview"`) {
		t.Fatalf("Mac panel offers no removal:\n%s", panel)
	}
	form := url.Values{"scope_type": {"machine"}, "scope_id": {mac}, "reason": {"tidy up"}}
	body := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "en").Body.String()
	if !strings.Contains(body, "1 to remove, 0 already gone, 0 not changed") ||
		!strings.Contains(body, `action="/apps/packages/claude-code/removals"`) {
		t.Fatalf("Mac review:\n%s", body)
	}

	// A Windows Agent reports its managed root and the CLI's path as
	// Windows writes them.
	windows := removableMachine(t, st, "removal-windows")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='Microsoft Windows 11 Pro' WHERE machine_id=?`, windows); err != nil {
		t.Fatal(err)
	}
	const winRoot = `C:\Users\ana\.local\share\clawctl\claude-code`
	now := time.Now().UTC().Add(time.Second)
	if err := st.RecordObservation(windows, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		ManagedPackages: []model.ManagedPackage{{PackageID: "claude-code", Root: winRoot,
			Present: true, Current: "2.1.278", Releases: 1}},
		CLITools: []model.CLITool{{Name: "claude", Present: true, OnPath: true,
			Path: winRoot + `\current\bin\claude.exe`, RealPath: winRoot + `\releases\2.1.278\bin\claude.exe`}},
	}, now); err != nil {
		t.Fatal(err)
	}
	form = url.Values{"scope_type": {"machine"}, "scope_id": {windows}, "reason": {"tidy up"}}
	body = postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "en").Body.String()
	if !strings.Contains(body, "1 to remove, 0 already gone, 0 not changed") ||
		!strings.Contains(body, `action="/apps/packages/claude-code/removals"`) {
		t.Fatalf("Windows review:\n%s", body)
	}
	for lang, want := range map[string]string{
		"en":      "Removing BAT Server works on Linux only; this device runs Windows.",
		"zh-Hant": "移除 BAT Server 只在 Linux 上可行；這台跑的是 Windows。",
	} {
		body := postFormInLanguage(t, s, "/apps/packages/bat-server/removal-preview", form, lang).Body.String()
		if !strings.Contains(body, want) || strings.Contains(body, `action="/apps/packages/bat-server/removals"`) {
			t.Fatalf("[%s] Windows review of BAT Server lacks %q:\n%s", lang, want, body)
		}
	}
}

// TestOpenClawRemovalOnAMacNamesItsLaunchAgent checks that a Mac's device
// page and review say AI-Intune's LaunchAgent goes, in both languages, and
// never speak of systemd.
func TestOpenClawRemovalOnAMacNamesItsLaunchAgent(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-openclaw-mac")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='macOS 15.2' WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	// Received now, not later: the device page reads what had arrived by
	// the time it is asked for.
	now := time.Now().UTC()
	b := batch(now)
	b.Identity.OS, b.Identity.LingerEnabled, b.Identity.LingerMeasured = "macOS 15.2", false, false
	b.Systemd = nil
	b.ManagedPackages = []model.ManagedPackage{{PackageID: "openclaw",
		Root: "/Users/example-user/.local/share/clawctl/openclaw", Present: true, Current: "2026.12.2", Releases: 2}}
	b.OpenClaw = model.OpenClaw{Present: true, Install: &model.OpenClawInstall{Service: model.OpenClawServiceLaunchd,
		UnitFound: true, UnitManaged: true, UnitPath: "/Users/example-user/Library/LaunchAgents/ai.openclaw.gateway.plist"}}
	if err := st.RecordObservation(id, b, now); err != nil {
		t.Fatal(err)
	}
	c := checkin(now)
	c.PackageRemovalV1, c.PackageRemovalOpenClawV1, c.OpenClawLaunchdV1 = true, true, true
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}

	for lang, want := range map[string]string{
		"en":      "Removing OpenClaw stops AI-Intune&#39;s copy, takes its LaunchAgent out of launchd and deletes both, including its rollback copies. A LaunchAgent of your own stays.",
		"zh-Hant": "把它的 LaunchAgent 從 launchd 移除，再把兩者都刪掉",
	} {
		panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, lang))
		start := strings.Index(panel, `action="/apps/packages/openclaw/removal-preview"`)
		if start < 0 {
			t.Fatalf("[%s] Mac panel offers no OpenClaw removal:\n%s", lang, panel)
		}
		form := panel[start:]
		if end := strings.Index(form, "</form>"); end > 0 {
			form = form[:end]
		}
		if !strings.Contains(form, want) || strings.Contains(form, "systemd") {
			t.Fatalf("[%s] Mac panel's OpenClaw form lacks %q or speaks of systemd:\n%s", lang, want, form)
		}
	}

	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	for lang, want := range map[string]string{
		"en":      "AI-Intune stops OpenClaw, takes its LaunchAgent out of launchd, deletes that LaunchAgent and deletes its copy, including its rollback copies.",
		"zh-Hant": "AI-Intune 會停止 OpenClaw、把它的 LaunchAgent 從 launchd 移除並刪掉這個 LaunchAgent",
	} {
		body := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, lang).Body.String()
		main := removalMain(body)
		if !strings.Contains(main, want) || strings.Contains(main, "systemd") ||
			!strings.Contains(body, `action="/apps/packages/openclaw/removals"`) {
			t.Fatalf("[%s] Mac review lacks %q or speaks of systemd:\n%s", lang, want, main)
		}
	}
}

// TestOpenClawRemovalOnWindowsNamesTheGatewayTask checks that a Windows
// device page and review say the installer's task is disabled and stays, in
// both languages, and never speak of systemd or launchd.
func TestOpenClawRemovalOnWindowsNamesTheGatewayTask(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-openclaw-windows")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='Windows 11 Pro' WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	b := batch(now)
	b.Identity.OS, b.Identity.LingerEnabled, b.Identity.LingerMeasured = "Windows 11 Pro", false, false
	b.Systemd = nil
	b.ManagedPackages = []model.ManagedPackage{{PackageID: "openclaw",
		Root: `C:\Users\example-user\.local\share\clawctl\openclaw`, Present: true, Current: "2026.12.2", Releases: 2}}
	b.OpenClaw = model.OpenClaw{Present: true, Install: &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask,
		UnitFound: true, UnitManaged: true, UnitPath: model.OpenClawWindowsTask, TaskState: model.OpenClawTaskRunning,
		MainPID: 4242, RunningDirExists: true}}
	if err := st.RecordObservation(id, b, now); err != nil {
		t.Fatal(err)
	}
	c := checkin(now)
	c.PackageRemovalV1, c.PackageRemovalOpenClawV1 = true, true
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}

	for lang, want := range map[string]string{
		"en":      `disables the task \clawctl\openclaw-gateway and deletes the copy, including its rollback copies. The task stays, disabled, until OpenClaw is installed again.`,
		"zh-Hant": `停用工作排程器裡的 \clawctl\openclaw-gateway 工作`,
	} {
		panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, lang))
		start := strings.Index(panel, `action="/apps/packages/openclaw/removal-preview"`)
		if start < 0 {
			t.Fatalf("[%s] Windows panel offers no OpenClaw removal:\n%s", lang, panel)
		}
		form := panel[start:]
		if end := strings.Index(form, "</form>"); end > 0 {
			form = form[:end]
		}
		if !strings.Contains(form, want) || strings.Contains(form, "systemd") || strings.Contains(form, "launchd") {
			t.Fatalf("[%s] Windows panel's OpenClaw form lacks %q or speaks of systemd or launchd:\n%s", lang, want, form)
		}
	}

	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"no longer used"}}
	for lang, want := range map[string]string{
		"en":      `AI-Intune stops OpenClaw, ends its gateway, disables the task \clawctl\openclaw-gateway and deletes its copy, including its rollback copies.`,
		"zh-Hant": `AI-Intune 會停止 OpenClaw、結束它的閘道、停用工作排程器裡的 \clawctl\openclaw-gateway 工作`,
	} {
		body := postFormInLanguage(t, s, "/apps/packages/openclaw/removal-preview", form, lang).Body.String()
		main := removalMain(body)
		if !strings.Contains(main, want) || strings.Contains(main, "systemd") || strings.Contains(main, "launchd") ||
			!strings.Contains(body, `action="/apps/packages/openclaw/removals"`) {
			t.Fatalf("[%s] Windows review lacks %q or speaks of systemd or launchd:\n%s", lang, want, main)
		}
	}
}
