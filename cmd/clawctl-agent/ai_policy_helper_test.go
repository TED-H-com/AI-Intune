package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func newAIHelperTest(t *testing.T, goos string) (*aiPolicyAgent, aiPolicySigner, time.Time) {
	t.Helper()
	if runtime.GOOS == "windows" && goos != "windows" {
		t.Skip("Unix inbox layout")
	}
	a, signer, now := newAIPolicyTest(t)
	root := filepath.Dir(a.dir)
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	a.fs, a.goos, a.rand = safefile.Rooted(root), goos, rand.Reader
	return a, signer, now
}

func aiTestPath(a *aiPolicyAgent, parts []string) string {
	return filepath.Join(filepath.Dir(a.dir), filepath.Join(parts...))
}

func writeAITestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func aiTestJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeAIConfig(t *testing.T, a *aiPolicyAgent, key string) string {
	t.Helper()
	layout, _ := aipolicy.HelperLayout(a.goos)
	inbox := layout.Inbox
	if a.goos == "linux" {
		inbox = append([]string{"home", "agent"}, aipolicy.LinuxInboxSuffix()...)
	}
	pub, err := aipolicy.ParsePublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := aipolicy.HelperConfig{
		Schema: aipolicy.HelperConfigSchema, MachineID: aiPolicyMachine, KeyID: aipolicy.KeyID(pub),
		PublicKey: key, AgentUser: "agent", Inbox: "/" + strings.Join(inbox, "/"), Enabled: true,
	}
	if a.goos == "windows" {
		cfg.AgentUser = "S-1-5-21-1-2-3-1001"
	}
	path := aiTestPath(a, append(layout.ConfigDir, aipolicy.HelperConfigName))
	writeAITestFile(t, path, aiTestJSON(t, cfg))
	return path
}

func TestAIPolicyPin(t *testing.T) {
	for _, name := range []string{"absent", "same", "different", "wrong_response", "malformed_response"} {
		t.Run(name, func(t *testing.T) {
			a, signer, now := newAIHelperTest(t, runtime.GOOS)
			d := signer.issue(t, now, 1)
			pin := d.PublicKey
			switch name {
			case "absent":
				pin = ""
			case "different":
				pin = newAIPolicySigner(t).issue(t, now, 1).PublicKey
			case "wrong_response":
				d.PublicKey = newAIPolicySigner(t).issue(t, now, 1).PublicKey
			case "malformed_response":
				d.PublicKey += "="
			}
			if pin != "" {
				writeAIConfig(t, a, pin)
			}
			a.Accept(now, aiPolicyMachine, d)
			if name != "absent" && name != "same" {
				requireAIPolicyAbsent(t, a, "bundle.json")
				requireAIPolicyState(t, a, aiPolicyState{
					HelperKey: pin, Error: "key_mismatch", RejectedDigest: d.Digest,
				})
				requireAIRejection(t, a, now, "", d.Digest, aipolicy.CodeKeyMismatch)
				return
			}
			requireAIPolicyState(t, a, aiPolicyState{PublicKey: d.PublicKey, HelperKey: pin})
			requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), d.Bundle)
			requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
		})
	}
}

// ParsePublicKey accepts just one encoding per key. A wire test alone
// cannot distinguish comparing those strings from checking parsed bytes.
func TestAIPolicyUnusablePin(t *testing.T) {
	for _, name := range []string{"bad_json", "group_writable"} {
		t.Run(name, func(t *testing.T) {
			a, signer, now := newAIHelperTest(t, runtime.GOOS)
			held := signer.issue(t, now, 1)
			a.Accept(now, aiPolicyMachine, held)
			path := writeAIConfig(t, a, held.PublicKey)
			if name == "bad_json" {
				writeAITestFile(t, path, []byte("{"))
			} else if runtime.GOOS == "windows" {
				t.Skip("Unix permissions")
			} else if err := os.Chmod(path, 0o664); err != nil {
				t.Fatal(err)
			}
			for _, d := range []model.AIPolicyDelivery{signer.issue(t, now, 2), newAIPolicySigner(t).issue(t, now, 3)} {
				a.Accept(now, aiPolicyMachine, d)
				requireAIPolicyState(t, a, aiPolicyState{
					HelperKey: "config_unusable", PublicKey: held.PublicKey,
					Error: "key_mismatch", RejectedDigest: d.Digest,
				})
				requireAIRejection(t, a, now, held.Digest, d.Digest, aipolicy.CodeKeyMismatch)
				requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), held.Bundle)
			}
		})
	}
}

func TestAIPolicyPinState(t *testing.T) {
	a, _, _ := newAIHelperTest(t, runtime.GOOS)
	s := aiPolicyState{Schema: aiPolicyStateSchema, HelperKey: "invalid"}
	data := aiTestJSON(t, s)
	missing := bytes.Replace(data, []byte(`,"helper_key":"invalid"`), nil, 1)
	for _, raw := range [][]byte{data, missing} {
		if err := writePrivateFile(filepath.Join(a.dir, "state.json"), raw); err != nil {
			t.Fatal(err)
		}
		if a.readState() != (aiPolicyState{}) {
			t.Fatal("state accepted a missing or invalid helper key")
		}
	}
}

func TestAIPolicyRepin(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	other := newAIPolicySigner(t).issue(t, now, 1)
	writeAIConfig(t, a, other.PublicKey)
	if aiTestBatch(t, a, now).AIFileCheck != nil {
		t.Fatal("file check used the former key after a pin change")
	}
	requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), d.Bundle)
	requireAIRejection(t, a, now, "", d.Digest, aipolicy.CodeKeyMismatch)
	requireAIPolicyAbsent(t, a, "bundle.json")
	requireAIPolicyState(t, a, aiPolicyState{
		HelperKey: other.PublicKey, Error: "key_mismatch", RejectedDigest: d.Digest,
	})
	requireAIRejection(t, a, now, "", d.Digest, aipolicy.CodeKeyMismatch)
	writeAIConfig(t, a, d.PublicKey)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
	requireAIPolicyState(t, a, aiPolicyState{HelperKey: d.PublicKey})
	a.Accept(now, aiPolicyMachine, d)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
}

func TestAIPolicyPendingPinChange(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	d := signer.issue(t, now.Add(11*time.Minute), 1)
	a.Accept(now, aiPolicyMachine, d)
	requireAIRejection(t, a, now, "", d.Digest, aipolicy.CodeNotYetValid)
	requirePrivateBytes(t, filepath.Join(a.dir, "pending.json"), d.Bundle)
	writeAIConfig(t, a, d.PublicKey)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
	requireAIPolicyAbsent(t, a, "pending.json")
	requireAIPolicyState(t, a, aiPolicyState{HelperKey: d.PublicKey})
	requireAIPolicyReport(t, a, now.Add(time.Minute), model.AIPolicyReport{State: "none"})
}

func TestAIPolicyInbox(t *testing.T) {
	a, signer, now := newAIHelperTest(t, "darwin")
	layout, _ := aipolicy.HelperLayout(a.goos)
	inbox := aiTestPath(a, layout.Inbox)
	if err := os.MkdirAll(filepath.Dir(inbox), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	checkAIPolicyInbox(t, a, signer, now, safefile.Rule{Home: layout.Inbox})
}

func checkAIPolicyInbox(t *testing.T, a *aiPolicyAgent, signer aiPolicySigner, now time.Time, rule safefile.Rule) {
	t.Helper()
	layout, _ := aipolicy.HelperLayout(a.goos)
	bundle := append(layout.Inbox, aipolicy.InboxBundleName)
	path := aiTestPath(a, bundle)
	d := signer.issue(t, now, 1)
	d.Bundle = append(d.Bundle, '\n')
	a.Accept(now, aiPolicyMachine, d)
	info := func(want []byte) (string, int64) {
		t.Helper()
		if a.goos == "darwin" {
			requirePrivateBytes(t, path, want)
		}
		f, err := a.fs.Read(bundle, rule)
		if err != nil || f.State != safefile.Regular {
			t.Fatal("cannot inspect inbox bundle")
		}
		defer f.Close()
		if !bytes.Equal(f.Data, want) {
			t.Fatal("inbox bundle bytes differ")
		}
		return f.Identity, f.ChangeTime
	}
	active := model.AIPolicyReport{State: "active", Digest: d.Digest}
	id, changed := info(d.Bundle)
	for range 2 {
		requireAIPolicyReport(t, a, now, active)
		if gotID, gotChanged := info(d.Bundle); gotID != id || gotChanged != changed {
			t.Fatal("identical inbox bundle rewritten")
		}
	}
	writeAITestFile(t, path, []byte("other"))
	requireAIPolicyReport(t, a, now, active)
	replaced, _ := info(d.Bundle)
	if replaced == id {
		t.Fatal("different inbox contents were changed in place")
	}

	writeAIConfig(t, a, d.PublicKey)
	next := signer.issue(t, now.Add(11*time.Minute), 2)
	a.Accept(now, aiPolicyMachine, next)
	info(d.Bundle)
	requireAIPolicyReport(t, a, now.Add(time.Minute), model.AIPolicyReport{State: "active", Digest: next.Digest})
	if nextID, _ := info(next.Bundle); nextID == replaced {
		t.Fatal("new bundle did not replace the previous file")
	}
	requireAIPolicyState(t, a, aiPolicyState{PublicKey: d.PublicKey, HelperKey: d.PublicKey})
	writeAIConfig(t, a, newAIPolicySigner(t).issue(t, now, 1).PublicKey)
	requireAIRejection(t, a, now, "", next.Digest, aipolicy.CodeKeyMismatch)
	info(next.Bundle)
}

func TestAIPolicyInboxAbsent(t *testing.T) {
	a, signer, now := newAIHelperTest(t, "darwin")
	checkAIPolicyInboxAbsent(t, a, signer, now)
}

func checkAIPolicyInboxAbsent(t *testing.T, a *aiPolicyAgent, signer aiPolicySigner, now time.Time) {
	t.Helper()
	layout, _ := aipolicy.HelperLayout(a.goos)
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
	if _, err := os.Lstat(aiTestPath(a, layout.Inbox)); !os.IsNotExist(err) {
		t.Fatal("missing inbox created")
	}
}

func TestAIPolicyLinuxInbox(t *testing.T) {
	a, signer, now := newAIHelperTest(t, "linux")
	mac, _ := aipolicy.HelperLayout("darwin")
	inbox := aiTestPath(a, mac.Inbox)
	if err := os.MkdirAll(inbox, 0o755); err != nil {
		t.Fatal(err)
	}
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
	// Linux has an empty Layout.Inbox, which would open the fixture root.
	for _, dir := range []string{filepath.Dir(a.dir), inbox} {
		if _, err := os.Lstat(filepath.Join(dir, aipolicy.InboxBundleName)); !os.IsNotExist(err) {
			t.Fatal("published a second bundle on Linux")
		}
	}
}

func aiStatusPath(a *aiPolicyAgent) string {
	layout, _ := aipolicy.HelperLayout(a.goos)
	return aiTestPath(a, append(layout.StatusDir, aipolicy.HelperStatusName))
}

func aiTestStatus(now time.Time, revision int64, digest string) model.AIHelperStatus {
	return model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "1.0", State: "applied",
		Enabled: true, MachineID: aiPolicyMachine, CheckedAt: aipolicy.FormatTime(now),
		IssueRevision: revision, EnvelopeDigest: digest, Files: []model.AIHelperFile{},
	}
}

func TestAIPolicyApplyReport(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	d := signer.issue(t, now, 1)
	status := aiTestStatus(now, 1, d.Digest)
	path := aiStatusPath(a)
	require := func(want model.AIPolicyApply) {
		t.Helper()
		got := a.applyReport()
		if !got.Valid() || !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected relay, helper %q, status state %q, status present %t", got.Helper, got.StatusState, got.Status != nil)
		}
	}
	require(model.AIPolicyApply{Helper: "not_installed"})
	config := writeAIConfig(t, a, d.PublicKey)
	require(model.AIPolicyApply{Helper: "installed", StatusState: "absent"})
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	require(model.AIPolicyApply{Helper: "installed", StatusState: "not_regular"})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(config, path); err != nil {
			t.Fatal(err)
		}
		require(model.AIPolicyApply{Helper: "installed", StatusState: "symlink"})
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	writeAITestFile(t, path, make([]byte, (64<<10)+1))
	require(model.AIPolicyApply{Helper: "installed", StatusState: "too_large"})
	valid := aiTestJSON(t, status)
	invalid := status
	invalid.State = "unknown"
	for _, raw := range [][]byte{[]byte("{"), aiTestJSON(t, invalid), append([]byte(`{"extra":1,`), valid[1:]...)} {
		writeAITestFile(t, path, raw)
		require(model.AIPolicyApply{Helper: "installed", StatusState: "invalid"})
	}
	writeAITestFile(t, path, valid)
	require(model.AIPolicyApply{Helper: "installed", Status: &status})
	if runtime.GOOS != "windows" {
		if err := os.Link(path, path+".alias"); err != nil {
			t.Fatal(err)
		}
		require(model.AIPolicyApply{Helper: "installed", StatusState: "alias"})
		if err := os.Remove(path + ".alias"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o664); err != nil {
			t.Fatal(err)
		}
		require(model.AIPolicyApply{Helper: "installed", StatusState: "unsafe_permissions"})
		if os.Geteuid() != 0 {
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			require(model.AIPolicyApply{Helper: "installed", StatusState: "unreadable"})
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeAITestFile(t, config, []byte("{"))
	require(model.AIPolicyApply{Helper: "config_unusable", Status: &status})
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	require(model.AIPolicyApply{Helper: "not_installed"})
}

func aiTestBatch(t *testing.T, a *aiPolicyAgent, now time.Time) model.ObservationBatch {
	t.Helper()
	apply, check := a.observe(now)
	if apply != nil && !apply.Valid() {
		t.Fatal("invalid helper relay")
	}
	if check != nil && !check.Valid() {
		t.Fatal("invalid file check")
	}
	return model.ObservationBatch{AIPolicyApply: apply, AIFileCheck: check}
}

func TestAIPolicyRelay(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	first := aiTestBatch(t, a, now)
	if first.AIPolicyApply == nil || first.AIPolicyApply.Helper != "not_installed" || first.AIFileCheck != nil {
		t.Fatal("expected just the first relay")
	}
	requireAIPolicyAbsent(t, a, "check.key")
	now = now.Add(time.Minute)
	retry := aiTestBatch(t, a, now)
	if !reflect.DeepEqual(first.AIPolicyApply, retry.AIPolicyApply) {
		t.Fatal("unposted relay lost")
	}
	a.sent(retry, now)
	if aiTestBatch(t, a, now.Add(time.Minute)).AIPolicyApply != nil {
		t.Fatal("unchanged relay repeated")
	}
	d := signer.issue(t, now, 1)
	writeAIConfig(t, a, d.PublicKey)
	now = now.Add(2 * time.Minute)
	changed := aiTestBatch(t, a, now)
	if changed.AIPolicyApply == nil || changed.AIPolicyApply.StatusState != "absent" {
		t.Fatal("new installation not relayed")
	}
	writeAITestFile(t, aiStatusPath(a), aiTestJSON(t, aiTestStatus(now, 1, d.Digest)))
	updated := aiTestBatch(t, a, now)
	a.sent(changed, now)
	retry = aiTestBatch(t, a, now)
	if updated.AIPolicyApply == nil || updated.AIPolicyApply.Status == nil ||
		!reflect.DeepEqual(updated.AIPolicyApply, retry.AIPolicyApply) {
		t.Fatal("sending an older batch acknowledged a new status")
	}
	a.sent(retry, now)
	early := aiTestBatch(t, a, now.Add(6*time.Hour-time.Nanosecond))
	if early.AIPolicyApply != nil {
		t.Fatal("early relay resend")
	}
	a.sent(early, now.Add(6*time.Hour-time.Nanosecond))
	sixHours := now.Add(6 * time.Hour)
	resend := aiTestBatch(t, a, sixHours)
	if !reflect.DeepEqual(resend.AIPolicyApply, updated.AIPolicyApply) {
		t.Fatal("missing six-hour relay")
	}
	a.sent(resend, sixHours)
	writeAITestFile(t, aiStatusPath(a), aiTestJSON(t, aiTestStatus(sixHours, 1, d.Digest)))
	if aiTestBatch(t, a, sixHours.Add(time.Minute)).AIPolicyApply != nil {
		t.Fatal("a helper run without a status change was relayed")
	}
}
