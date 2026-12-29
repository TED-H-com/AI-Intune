package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func aiTestApply(revision int64, digest string) *model.AIPolicyApply {
	return &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: &model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "applied", Enabled: true,
		IssueRevision: revision, EnvelopeDigest: digest, CheckedAt: "2026-12-10T13:14:00Z",
		Files: []model.AIHelperFile{
			{FileID: "clawctl/ai-role", Result: "adopted", Authority: "taken_over"},
			{FileID: "claude-code/managed-settings", Result: "applied", Authority: "created"},
		},
	}}
}

func aiTestFileCheck(revision int64, digest string) *model.AIFileCheck {
	check := &model.AIFileCheck{Schema: "ai-file-check/v1", RulesetVersion: "ai-file-rules/1",
		IssueRevision: revision, EnvelopeDigest: digest}
	for _, id := range model.AIFileIDs {
		check.Files = append(check.Files, model.AIFileCheckFile{
			FileID: id, PathState: "regular", CheckToken: "ct:0123456789abcdef01234567",
			Content: "matches", Secret: model.AIFileSecret{Status: "none"},
		})
	}
	check.Files[1].Content = "not_enforced"
	return check
}

func (f *aiFixture) observe(apply *model.AIPolicyApply, check *model.AIFileCheck) {
	f.t.Helper()
	b := model.ObservationBatch{MeasuredAt: f.now.Add(-time.Second), AIPolicyApply: apply, AIFileCheck: check}
	if err := f.s.RecordObservation(f.id, b, f.now); err != nil {
		f.t.Fatal(err)
	}
}

func TestAIPolicyObservation(t *testing.T) {
	f := newAIFixture(t)
	apply := aiTestApply(1, digestOf("first"))
	check := aiTestFileCheck(1, digestOf("first"))
	type row struct {
		applyJSON, key, applyAt, applySince string
		checkJSON, checkAt, checkSince      string
	}
	read := func() row {
		t.Helper()
		var r row
		err := f.s.db.QueryRow(`SELECT apply_json,apply_key,ifnull(apply_received_at,''),ifnull(apply_since,''),
 check_json,ifnull(check_received_at,''),ifnull(check_since,'') FROM ai_policy_machine_state WHERE machine_id=?`, f.id).
			Scan(&r.applyJSON, &r.key, &r.applyAt, &r.applySince, &r.checkJSON, &r.checkAt, &r.checkSince)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	canonical := func(v any) string {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	f.observe(nil, nil)
	f.count("SELECT count(*) FROM ai_policy_machine_state", 0)
	first := fmtTime(f.now)
	want := row{checkJSON: canonical(check), checkAt: first, checkSince: first}
	f.observe(nil, check)
	if read() != want {
		t.Fatal("first file check did not create the machine state")
	}

	f.now = f.now.Add(time.Minute)
	want.applyJSON = canonical(apply)
	want.key = digestOf(strings.Replace(want.applyJSON, apply.Status.CheckedAt, "", 1))
	want.applyAt, want.applySince = fmtTime(f.now), fmtTime(f.now)
	f.observe(apply, nil)
	if read() != want || canonical(apply) != want.applyJSON {
		t.Fatal("canonical apply report, key, timestamps or input changed")
	}

	f.now = f.now.Add(time.Minute)
	apply.Status.CheckedAt = fmtTime(f.now.Add(-time.Second))
	want.applyJSON = canonical(apply)
	want.applyAt, want.checkAt = fmtTime(f.now), fmtTime(f.now)
	f.observe(apply, check)
	if read() != want || canonical(apply) != want.applyJSON {
		t.Fatal("repeat observation must update received times and checked_at only")
	}

	f.now = f.now.Add(time.Minute)
	apply.Status.State = "partial"
	check.Files[2].Content = "format_only"
	want.applyJSON, want.checkJSON = canonical(apply), canonical(check)
	want.key = digestOf(strings.Replace(want.applyJSON, apply.Status.CheckedAt, "", 1))
	want.applyAt, want.applySince = fmtTime(f.now), fmtTime(f.now)
	want.checkAt, want.checkSince = fmtTime(f.now), fmtTime(f.now)
	f.observe(apply, check)
	if read() != want {
		t.Fatal("changed observations must advance both since times")
	}

	f.now = f.now.Add(time.Minute)
	apply.Helper = "other"
	check.Files[0].Content = "other"
	f.observe(apply, check)
	if read() != want {
		t.Fatal("invalid observations replaced stored values")
	}
	f.observe(nil, nil)
	if read() != want {
		t.Fatal("absent observations replaced stored values")
	}
	absent := &model.AIPolicyApply{Helper: model.AIHelperNotInstalled}
	want.applyJSON = canonical(absent)
	want.key = digestOf(want.applyJSON)
	want.applyAt, want.applySince = fmtTime(f.now), fmtTime(f.now)
	f.observe(absent, check)
	if read() != want {
		t.Fatal("apply without status must be stored independently of an invalid check")
	}
	f.now = f.now.Add(time.Minute)
	f.observe(apply, aiTestFileCheck(1, digestOf("first")))
	want.checkJSON = canonical(aiTestFileCheck(1, digestOf("first")))
	want.checkAt, want.checkSince = fmtTime(f.now), fmtTime(f.now)
	if read() != want {
		t.Fatal("valid check must be stored independently of an invalid apply")
	}
	for _, table := range []string{"observed_state", "observed_latest"} {
		f.count("SELECT count(*) FROM "+table+" WHERE kind IN ('ai_policy_apply','ai_file_check')", 0)
	}
}

func TestAIPolicyObservationScan(t *testing.T) {
	f := newAIFixture(t)
	var m aiMachine
	scan := func() {
		t.Helper()
		if err := m.scan(f.s.rdb.QueryRow(aiMachineQuery+"m.machine_id=?", f.id)); err != nil {
			t.Fatal(err)
		}
	}
	f.observe(aiTestApply(1, digestOf("first")), nil)
	applyAt := fmtTime(f.now)
	f.now = f.now.Add(time.Minute)
	f.observe(nil, aiTestFileCheck(1, digestOf("first")))
	scan()
	if m.apply == nil || m.check == nil || m.applyAt != applyAt || m.applySince != applyAt ||
		m.checkAt != fmtTime(f.now) || m.checkSince != fmtTime(f.now) {
		t.Fatal("missing observations or incorrect receipt times")
	}
	f.exec(`UPDATE ai_policy_machine_state SET apply_json='{"extra":true,'||substr(apply_json,2),
 check_json='{"extra":true,'||substr(check_json,2)`)
	scan()
	if m.apply != nil || m.check != nil {
		t.Fatal("unknown stored fields accepted")
	}
	f.exec(`UPDATE ai_policy_machine_state SET apply_json='{"helper":"other"}',check_json='{}'`)
	scan()
	if m.apply != nil || m.check != nil {
		t.Fatal("invalid stored reports accepted")
	}
}

func TestAIPolicyObservationUsageReceiver(t *testing.T) {
	f := newAIFixture(t)
	send := func(receiver string, reports bool) {
		t.Helper()
		b := model.ObservationBatch{MeasuredAt: f.now.Add(-time.Minute), UsageReceiver: receiver}
		if reports {
			b.AIPolicyApply = aiTestApply(1, digestOf("first"))
			b.AIFileCheck = aiTestFileCheck(1, digestOf("first"))
		}
		if err := f.s.RecordObservation(f.id, b, f.now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want, received, reportsAt string) {
		t.Helper()
		var receiver, at, applyAt, checkAt string
		err := f.s.db.QueryRow(`SELECT usage_receiver, usage_receiver_at,
 ifnull(apply_received_at,''), ifnull(check_received_at,'') FROM ai_policy_machine_state WHERE machine_id=?`,
			f.id).Scan(&receiver, &at, &applyAt, &checkAt)
		if err != nil {
			t.Fatal(err)
		}
		if receiver != want || at != received || applyAt != reportsAt || checkAt != reportsAt {
			t.Fatalf("receiver %q at %q, apply at %q, check at %q", receiver, at, applyAt, checkAt)
		}
	}

	send("invalid", false)
	f.count("SELECT count(*) FROM ai_policy_machine_state", 0)
	first := fmtTime(f.now)
	send("listening", false)
	check("listening", first, "")
	f.now = f.now.Add(time.Minute)
	send("", true)
	check("listening", first, fmtTime(f.now))
	f.now = f.now.Add(time.Minute)
	second := fmtTime(f.now)
	send("unavailable", true)
	check("unavailable", second, second)
	f.now = f.now.Add(time.Minute)
	send("Listening", true)
	check("unavailable", second, fmtTime(f.now))
	f.now = f.now.Add(time.Minute)
	send("off", false)
	check("off", fmtTime(f.now), fmtTime(f.now.Add(-time.Minute)))
}
