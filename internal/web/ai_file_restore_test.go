package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func TestAIFileRestoreLabels(t *testing.T) {
	outcomes := append(aipolicy.RestoreOutcomes(), "invalid_report", "job_failed", "job_rejected", "lease_expired", "expired", "")
	for _, code := range outcomes {
		key := aiRestoreOutcomes[code]
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			if label := mustText(t, locale, key); label == "" || label == code {
				t.Errorf("missing %s in %s", code, locale)
			}
		}
	}
}

func TestAIFileRestoreWeb(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Truncate(time.Second)
	id := enroll(t, st, "restore-host", now)
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	assignAIWebFixture(t, s, "machine", id, "role:client:1")
	answer, err := st.RecordCheckinAnswer(id, model.Checkin{SentAt: now, AIPolicyV1: true, AIFileRestoreV1: true}, now)
	if err != nil || answer.AIPolicy == nil {
		t.Fatal(err)
	}
	path := "/machines/" + id
	claude := path + "/ai-files/claude-code%2Fmanaged-settings/restore"
	role := path + "/ai-files/clawctl%2Fai-role/restore"
	aiWebExcludes(t, get(t, s, path), "/restore/preview")
	status := &model.AIHelperStatus{Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "partial", Enabled: true,
		IssueRevision: now.UnixMilli(), EnvelopeDigest: answer.AIPolicy.Digest, CheckedAt: aipolicy.FormatTime(now),
		Files: []model.AIHelperFile{
			{FileID: string(aipolicy.FileClaudeSettings), Result: "takeover_required", Authority: "none", Version: "ver:0123456789abcdef0123456789abcdef"},
			{FileID: string(aipolicy.FileRole), Result: "drifted", Authority: "created", Version: "absent"},
		}}
	check := &model.AIFileCheck{Schema: "ai-file-check/v1", RulesetVersion: "ai-file-rules/1", IssueRevision: status.IssueRevision, EnvelopeDigest: status.EnvelopeDigest}
	for _, file := range model.AIFileIDs {
		check.Files = append(check.Files, model.AIFileCheckFile{FileID: file, PathState: "regular", CheckToken: "ct:0123456789abcdef01234567", Content: "matches", Secret: model.AIFileSecret{Status: "none"}})
	}
	check.Files[0].Content = "drifted"
	check.Files[0].Drift = &model.AIFileDrift{Categories: []string{"key_missing"}, Count: 1}
	check.Files[0].Secret = model.AIFileSecret{Status: "found", Categories: []string{"jwt"}, Count: 1}
	observe := func() {
		t.Helper()
		if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: now, AIPolicyApply: &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: status}, AIFileCheck: check}, now); err != nil {
			t.Fatal(err)
		}
	}
	observe()
	admin := get(t, s, path)
	aiWebContains(t, admin, claude+"/preview", role+"/preview", ">Take over</button>", ">Re-create</button>")
	aiWebExcludes(t, admin, "codex%2Frequirements/restore")
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	for _, access := range []operatorauth.CapabilityNames{{View: names.View}, {View: names.View, Operate: names.Operate}} {
		aiWebExcludes(t, renderWithCapabilities(t, s, path, access), "/restore/preview")
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		body := aiWebPage(t, postFormInLanguage(t, s, claude+"/preview", nil, string(locale)), 200)
		aiWebContains(t, body, mustText(t, locale, "ai_restore.title.takeover"), "restore-host", mustText(t, locale, "ai_role.file.claude_settings"),
			"/etc/claude-code/managed-settings.json", mustText(t, locale, "ai_restore.keys.takeover"), mustText(t, locale, "ai_restore.rotate"),
			mustText(t, locale, "ai_restore.changed", mustText(t, locale, aiDriftLabels["key_missing"])), mustText(t, locale, "ai_restore.confirm", id),
			`name="confirm_machine_id"`, `class="table-scroll" role="region" aria-label="`, `tabindex="0"`, `class="review-form action-form"`, `action="`+claude+`"`)
		aiWebExcludes(t, body, " style=")
		roleBody := aiWebPage(t, postFormInLanguage(t, s, role+"/preview", nil, string(locale)), 200)
		aiWebContains(t, roleBody, mustText(t, locale, "ai_restore.title.recreate"), mustText(t, locale, "ai_restore.whole.recreate"), "/etc/clawctl/ai-role.json")
		aiWebExcludes(t, roleBody, mustText(t, locale, "ai_restore.rotate"))
	}
	status.Files[0].Authority, status.Files[0].Result = "created", "drifted"
	observe()
	aiWebContains(t, get(t, s, path), ">Restore</button>")
	review := func() url.Values { return aiWebReviewFields(t, postForm(t, s, claude+"/preview", nil)) }
	form := review()
	form.Set("confirm_machine_id", "wrong")
	aiWebContains(t, aiWebPage(t, postForm(t, s, claude, form), 400), "Type the machine ID to confirm.")
	form = review()
	form.Set("confirm_machine_id", id)
	rec := postForm(t, s, claude, form)
	rows, err := st.AIFileRestores(id, 1)
	if err != nil || len(rows) != 1 {
		t.Fatal("missing approved restore", err)
	}
	job := rows[0].JobID
	aiWebRedirect(t, rec, "/jobs/"+job, false)
	aiWebContains(t, get(t, s, path), "Restore \u00b7 Running \u00b7 ")
	aiWebExcludes(t, get(t, s, path), "/restore/preview")
	aiWebContains(t, aiWebPage(t, postForm(t, s, role+"/preview", nil), 409), messages["ai_restore.refusal.restore_in_progress"].en)
	if err := st.FailJob(job, false, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	latest := renderWithCapabilities(t, s, path, viewerNames(t))
	aiWebContains(t, latest, `href="/jobs/`+job+`"`, "Restore \u00b7 Job failed \u00b7 ")
	if strings.Contains(latest, "/restore/preview") {
		t.Fatal("viewer saw approval")
	}
}
