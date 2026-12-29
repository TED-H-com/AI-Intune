package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAIPolicyKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key.pem")
	var out bytes.Buffer
	generate := func() error {
		return runAICommand(t.Context(), []string{"ai-policy", "keygen", "--out", path}, &out, io.Discard)
	}
	if _, err := readAIPolicyKey(path); err == nil {
		t.Fatal("missing file accepted")
	}
	if err := generate(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0600 {
		t.Fatal("wrong key mode")
	}
	key, err := readAIPolicyKey(path)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)
	expected := "key_id " + aipolicy.KeyID(pub) + "\npublic_key " + aipolicy.FormatPublicKey(pub) + "\n"
	if out.String() != expected || generate() == nil || out.String() != expected {
		t.Fatal("keygen output or exclusive create")
	}
	after, err := readAIPolicyKey(path)
	if err != nil || !key.Equal(after) {
		t.Fatal("key changed")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{link, dir} {
		if _, err := readAIPolicyKey(invalid); err == nil {
			t.Fatal("nonregular file accepted")
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readAIPolicyKey(path); err == nil {
		t.Fatal("public mode accepted")
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"oversize": bytes.Repeat([]byte("x"), 4097),
		"wrong":    pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
	} {
		invalid := filepath.Join(dir, name)
		if err := os.WriteFile(invalid, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readAIPolicyKey(invalid); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func aiSignerFixture(t *testing.T, f jobsFixture) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.store.ConfigureAIPolicySigner(key)
}

func TestAIRoleCLIAndCheckin(t *testing.T) {
	f, deps := complianceCLIFixture(t)
	aiSignerFixture(t, f)
	path := filepath.Join(t.TempDir(), "draft.json")
	if err := os.WriteFile(path, []byte(`{"schema":"ai-role/v1","role":"client","duties":["Review"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(ok bool, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		err := runAIWithDeps(t.Context(), append(args, "--json"), &out, io.Discard, deps)
		if ok != (err == nil) {
			t.Fatalf("unexpected CLI result: %v", err)
		}
		return out.String()
	}
	run(false, "ai-role", "publish", "--file", path, "--confirm", "other")
	if n, err := f.store.AIRoles(); err != nil || len(n.Roles) != 0 {
		t.Fatal("published without confirmation")
	}
	run(true, "ai-role", "publish", "--file", path, "--confirm", "client")
	run(true, "ai-role", "list")
	run(true, "ai-role", "show", "client", "--revision", "1")
	assign := []string{"ai-role", "assign", "--machine", f.machine.id, "--role", "client", "--revision", "1", "--confirm"}
	run(false, append(assign, "other")...)
	if n, err := f.store.AIRoles(); err != nil || len(n.Assignments) != 0 {
		t.Fatal("assigned without confirmation")
	}
	run(true, append(assign, f.machine.id)...)
	var seq int64
	check := func(report *model.AIPolicyReport) *model.AIPolicyDelivery {
		t.Helper()
		seq++
		raw, err := json.Marshal(model.Checkin{SchemaVersion: model.SchemaVersion, AgentVersion: "test", SentAt: jobsTestNow.Add(time.Duration(seq) * time.Second), AgentSeq: seq, AIPolicyV1: true, AIPolicy: report})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/checkins", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+f.machine.token)
		f.mux.ServeHTTP(rec, req)
		var answer model.CheckinResponse
		var legacy struct {
			ReceivedAt time.Time `json:"received_at"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &answer) != nil || json.Unmarshal(rec.Body.Bytes(), &legacy) != nil || legacy.ReceivedAt.IsZero() {
			t.Fatalf("check-in failed HTTP %d", rec.Code)
		}
		return answer.AIPolicy
	}
	first := check(nil)
	if first == nil {
		t.Fatal("missing first delivery")
	}
	if check(&model.AIPolicyReport{State: "active", Digest: first.Digest}) != nil {
		t.Fatal("resent accepted issue")
	}
	if check(&model.AIPolicyReport{State: "rejected", RejectedDigest: first.Digest, Error: "key_mismatch"}) != nil {
		t.Fatal("resent rejected issue")
	}
	if got := check(&model.AIPolicyReport{State: "rejected", RejectedDigest: first.Digest, Error: "unknown"}); got == nil || got.Digest != first.Digest {
		t.Fatal("invalid report suppressed delivery")
	}
	var report store.AIPolicyReport
	if json.Unmarshal([]byte(run(true, "ai-policy", "report", "--machine", f.machine.id)), &report) != nil || len(report.Machines) != 1 {
		t.Fatal("missing report")
	}
	m := report.Machines[0]
	if m.Latest == nil || m.Latest.Digest != first.Digest || m.Delivered.State != "rejected" || m.Delivered.Error != "key_mismatch" {
		t.Fatal("invalid report replaced valid receipt")
	}
	if strings.Contains(run(true, "ai-policy", "report"), "latest_issue") {
		t.Fatal("fleet reports include issue detail")
	}
	run(true, "ai-role", "assign", "--channel", "stable", "--role", "client", "--revision", "1", "--confirm", "stable")
	run(true, "ai-role", "assign", "--machine", f.machine.id, "--inherit", "--confirm", f.machine.id)
	run(true, "ai-role", "assign", "--machine", f.machine.id, "--none", "--confirm", f.machine.id)
}

func TestAIWriteAPI(t *testing.T) {
	f := settingAPIFixture(t)
	const path = "/v1/operator/ai-roles"
	req := store.AIRoleRequest{Draft: json.RawMessage(`{"schema":"ai-role/v1","role":"client"}`)}
	preview := settingPost(t, f, path+"/preview", "", req)
	var p store.AIRolePreview
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &p) != nil {
		t.Fatal("preview failed")
	}
	check := func(key string, want int, code string) {
		t.Helper()
		rec := settingPost(t, f, path, key, req)
		if rec.Code != want || code != "" && !strings.Contains(rec.Body.String(), code) {
			t.Fatalf("HTTP %d want %d %s", rec.Code, want, code)
		}
		if (rec.Header().Get("Idempotency-Replayed") == "true") != (want == 200) {
			t.Fatal("incorrect replay header")
		}
	}
	check("missing", 428, "missing_expected_revision")
	req.ExpectedRevision = &p.CurrentRevision
	check("stale", 412, "stale_preview")
	req.PreviewDigest = p.PreviewDigest
	check("key", 201, "")
	check("key", 200, "")
	check("conflict", 409, "revision_conflict")
	req.Draft = json.RawMessage(`{"schema":"ai-role/v1","role":"client","tools":["private-input"]}`)
	rec := settingPost(t, f, path, "invalid", req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "tools[0]") || strings.Contains(rec.Body.String(), "private-input") {
		t.Fatal("expected field error without input")
	}
	rec = settingPost(t, f, "/v1/operator/ai-role-assignments/preview", "", store.AIAssignmentRequest{ScopeType: "channel", ScopeID: "stable", Mode: "none"})
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "signing_key_unavailable") {
		t.Fatal("assignment without signer")
	}
}
