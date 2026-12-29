package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func seedWebAttentionItem(t *testing.T, st *store.Store, machineID, key, decision string, until time.Time) {
	t.Helper()
	at := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,2,?)`, machineID, key, key, at, at); err != nil {
		t.Fatal(err)
	}
	if decision == "" {
		return
	}
	if _, err := st.DB().Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
 VALUES(?,?,?,'review','sample-operator',?,?,2)`, machineID, key, decision, at, until.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
}

func TestLifecyclePreviewsSayWhatHappensToAttentionItems(t *testing.T) {
	s, st := newServer(t)
	quiet := onlineMachine(t, st, "lifecycle-attention-none")
	if preview, _ := previewMachineLifecycleFormInLanguage(t, s, quiet, store.MachineLifecycleRetired, "retire spare", "en"); strings.Contains(preview.Body.String(), "Attention item") {
		t.Fatalf("retire preview without items mentions Attention items: %s", preview.Body.String())
	}

	machineID := onlineMachine(t, st, "lifecycle-attention")
	now := time.Now().UTC()
	seedWebAttentionItem(t, st, machineID, "open", "", time.Time{})
	seedWebAttentionItem(t, st, machineID, "deferred", "deferred", now.Add(time.Hour))
	seedWebAttentionItem(t, st, machineID, "expired", "acknowledged", now.Add(-time.Minute))
	en, form := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "retire attention", "en")
	if !strings.Contains(en.Body.String(), "Closes 3 Attention items (2 needing action, 1 acknowledged or deferred).") {
		t.Fatalf("retire preview attention line missing: %s", en.Body.String())
	}
	if zh, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleRetired, "retire attention", "zh-Hant"); !strings.Contains(zh.Body.String(), "關閉 3 個待處理事項（2 個需要處理、1 個已確認或延後處理）。") {
		t.Fatalf("zh retire preview attention line missing: %s", zh.Body.String())
	}
	form.Set("confirm", "lifecycle-attention")
	if rec := postForm(t, s, "/machines/"+machineID+"/retire", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("retire=%d: %s", rec.Code, rec.Body.String())
	}
	restore, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleActive, "restore attention", "en")
	if !strings.Contains(restore.Body.String(), "Current findings return as new Attention items after five minutes.") ||
		strings.Contains(restore.Body.String(), "Closes ") {
		t.Fatalf("restore preview attention line: %s", restore.Body.String())
	}
	if zh, _ := previewMachineLifecycleFormInLanguage(t, s, machineID, store.MachineLifecycleActive, "restore attention", "zh-Hant"); !strings.Contains(zh.Body.String(), "目前的問題會在五分鐘後成為新的待處理事項。") {
		t.Fatalf("zh restore preview attention line missing: %s", zh.Body.String())
	}
}
