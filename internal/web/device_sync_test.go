package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// syncCapableMachine brings a healthy device online whose latest check-in
// says its agent can sync on request.
func syncCapableMachine(t *testing.T, st *store.Store, name string) string {
	t.Helper()
	id := onlineMachine(t, st, name)
	// Received now, after onlineMachine's check-ins and before the job: a
	// receipt whose check-in is newer than the job never replays.
	latest := checkin(time.Now().UTC())
	latest.DeviceSyncV1 = true
	if err := st.RecordCheckin(id, latest, latest.SentAt); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDeviceSyncWebPreviewApplyAndReplay(t *testing.T) {
	s, st := newServer(t)
	id := syncCapableMachine(t, st, "sync-web")
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}

	viewOnly := renderWithCapabilities(t, s, "/machines/"+id, operatorauth.CapabilityNames{View: names.View})
	if strings.Contains(viewOnly, `action="/machines/`+id+`/device-sync-preview"`) {
		t.Fatal("a view-only operator was offered the sync form")
	}
	operate := renderWithCapabilities(t, s, "/machines/"+id, operatorauth.CapabilityNames{
		View: names.View, Operate: names.Operate,
	})
	if !strings.Contains(operate, `action="/machines/`+id+`/device-sync-preview"`) ||
		!strings.Contains(operate, "Sync device data") {
		t.Fatalf("operate device page has no sync form: %s", operate)
	}

	preview := postForm(t, s, "/machines/"+id+"/device-sync-preview", url.Values{
		"timeout": {"60"}, "reason": {"refresh inventory"},
	})
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "Confirm a sync of sync-web") ||
		!strings.Contains(body, "<p>"+operator.MachineActionEffect(operator.MachineActionDeviceSync)+"</p>") ||
		!strings.Contains(body, "<td>Yes</td>") ||
		!strings.Contains(body, `action="/machines/`+id+`/device-sync-jobs"`) ||
		preview.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview status=%d headers=%v body=%s", preview.Code, preview.Header(), body)
	}
	form := url.Values{
		"timeout":         {"60"},
		"confirm":         {"sync-web"},
		"reason":          {"refresh inventory"},
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
	}
	created := postForm(t, s, "/machines/"+id+"/device-sync-jobs", form)
	if created.Code != http.StatusSeeOther || !strings.HasPrefix(created.Header().Get("Location"), "/jobs/") {
		t.Fatalf("apply status=%d headers=%v body=%s", created.Code, created.Header(), created.Body.String())
	}
	if got := countWebRows(t, st, "jobs"); got != 1 {
		t.Fatalf("jobs=%d", got)
	}
	entries, err := st.Audit(id, 10)
	if err != nil || len(entries) != 1 || entries[0].Action != store.AuditDeviceSync ||
		entries[0].AuthCapability != names.Operate || !entries[0].OK {
		t.Fatalf("audit=%+v err=%v", entries, err)
	}

	replay := postForm(t, s, "/machines/"+id+"/device-sync-jobs", form)
	if replay.Code != http.StatusSeeOther || replay.Header().Get("Location") != created.Header().Get("Location") ||
		countWebRows(t, st, "jobs") != 1 {
		t.Fatalf("replay status=%d headers=%v", replay.Code, replay.Header())
	}

	wrongName := form
	wrongName.Set("idempotency_key", "web-device-sync-other-key")
	wrongName.Set("confirm", "someone-else")
	refused := postForm(t, s, "/machines/"+id+"/device-sync-jobs", wrongName)
	if refused.Code < 400 || !strings.Contains(refused.Body.String(), "Sync not created") || countWebRows(t, st, "jobs") != 1 {
		t.Fatalf("wrong name status=%d body=%s", refused.Code, refused.Body.String())
	}
}

func TestDeviceSyncWebBlocksAnAgentThatCannotSync(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sync-old-agent")
	preview := postFormInLanguage(t, s, "/machines/"+id+"/device-sync-preview", url.Values{
		"timeout": {"60"}, "reason": {"refresh inventory"},
	}, "zh-Hant")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "確認同步 sync-old-agent") ||
		!strings.Contains(body, "<td>尚未確認</td>") ||
		!strings.Contains(body, "最近一次報到沒有確認這個 Agent 能依要求同步") ||
		strings.Contains(body, "device-sync-jobs") || strings.Contains(body, "建立同步工作單") {
		t.Fatalf("preview status=%d body=%s", preview.Code, body)
	}
	if got := countWebRows(t, st, "jobs"); got != 0 {
		t.Fatalf("jobs=%d", got)
	}
}

func TestDeviceSyncWebRefusesMissingReasonAndBadTimeout(t *testing.T) {
	s, st := newServer(t)
	id := syncCapableMachine(t, st, "sync-refusals")
	for name, form := range map[string]url.Values{
		"no reason":  {"timeout": {"60"}},
		"not number": {"timeout": {"soon"}, "reason": {"r"}},
		"over 300":   {"timeout": {"301"}, "reason": {"r"}},
		"zero":       {"timeout": {"0"}, "reason": {"r"}},
	} {
		res := postForm(t, s, "/machines/"+id+"/device-sync-preview", form)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "Sync preview not created") {
			t.Fatalf("%s: status=%d body=%s", name, res.Code, res.Body.String())
		}
	}
	if got := countWebRows(t, st, "jobs"); got != 0 {
		t.Fatalf("jobs=%d", got)
	}
}
