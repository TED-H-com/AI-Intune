package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// A browser or script signed in with a local account opens a new connection
// for a retry, so its port changes. The retry must still replay the first
// answer: the audit trail keeps the caller's address, not the port.
func TestLocalAccountDeviceSyncReplaysFromANewConnection(t *testing.T) {
	t.Setenv("CLAWCTL_REQUIRE_MFA", "0")
	h, st := localAccountHandler(t)
	setup := url.Values{"username": {"admin"}, "password": {"long admin password"},
		"setup_code": {"abcd-efgh-ijkl-mnop"}}.Encode()
	w := accountRequest(h, "POST", "/setup", setup, nil)
	if w.Code != http.StatusSeeOther || len(w.Result().Cookies()) != 1 {
		t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]

	machines := http.NewServeMux()
	(&hub{store: st}).machineAndPublicRoutes(machines)
	machine := enrollViaHTTP(t, machines, st, "sync-local")
	jobsEnabled := true
	checkedIn := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
	if err := st.RecordCheckin(machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: checkedIn,
		AgentVersion: "device-sync-local-test", BootID: "boot-device-sync-local", AgentSeq: 1,
		JobsEnabled: &jobsEnabled, DeviceSyncV1: true,
	}, checkedIn); err != nil {
		t.Fatal(err)
	}

	post := func(path, key, body, remote string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "https://hub.example.com"+path, strings.NewReader(body))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		r.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	base := "/v1/operator/machines/" + machine.id
	previewRec := post(base+"/device-sync-preview", "", `{"execution_timeout_seconds":60}`, "192.0.2.1:40001")
	var preview store.OperatorDeviceSyncPreviewResult
	if previewRec.Code != http.StatusOK || json.Unmarshal(previewRec.Body.Bytes(), &preview) != nil ||
		len(preview.Blockers) != 0 || preview.PreviewDigest == "" {
		t.Fatalf("preview=%d %s", previewRec.Code, previewRec.Body.String())
	}
	body := fmt.Sprintf(`{"execution_timeout_seconds":60,"confirm_display_name":%q,"preview_digest":%q,"reason":"retry from a new connection"}`,
		preview.DisplayName, preview.PreviewDigest)
	fresh := post(base+"/device-sync-jobs", "device-sync-local-key", body, "192.0.2.1:40002")
	var created store.OperatorDeviceSyncResult
	if fresh.Code != http.StatusCreated || json.Unmarshal(fresh.Body.Bytes(), &created) != nil || created.JobID == "" {
		t.Fatalf("fresh=%d %s", fresh.Code, fresh.Body.String())
	}
	replay := post(base+"/device-sync-jobs", "device-sync-local-key", body, "192.0.2.1:40003")
	var replayed store.OperatorDeviceSyncResult
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" ||
		json.Unmarshal(replay.Body.Bytes(), &replayed) != nil || !replayed.Replayed || replayed.JobID != created.JobID {
		t.Fatalf("replay=%d headers=%v %s", replay.Code, replay.Header(), replay.Body.String())
	}
	entries, err := st.Audit(machine.id, 10)
	if err != nil {
		t.Fatal(err)
	}
	var syncRows int
	for _, entry := range entries {
		if entry.Action != store.AuditDeviceSync {
			continue
		}
		syncRows++
		if !entry.OK || entry.SourceAddr != "192.0.2.1" || entry.AuthMethod != "local-account-session" {
			t.Fatalf("audit=%+v", entry)
		}
	}
	if syncRows != 2 {
		t.Fatalf("sync audit rows=%d entries=%+v", syncRows, entries)
	}
}
