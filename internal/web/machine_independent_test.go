package web

import (
	"html"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestTheMachinePageShowsIndependentVerificationForItsJobs follows one job
// from "nobody involved" through "a verifier was asked" to "the verifier
// reported", and checks that the machine page says what the job evidence
// contract says at each step. A job no verifier is involved with stays out.
func TestTheMachinePageShowsIndependentVerificationForItsJobs(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	machineID := enroll(t, st, "independent-machine", now)
	peerID := enroll(t, st, "independent-machine-peer", now)
	jobID, token, jobNow := createWebJob(t, st, machineID, false)
	failWebJob(t, st, machineID, jobID, token, jobNow)
	otherJobID := createJobForJobsPage(t, st, machineID)
	page := "/machines/" + machineID
	link := `href="/jobs/` + jobID + `#job-independent"`
	otherLink := `href="/jobs/` + otherJobID + `#job-independent"`

	body := getInLanguage(t, s, page, "en")
	for _, want := range []string{
		`id="independent"`, "Independent verification",
		"No verifier has reported on, or been assigned to, the jobs listed above.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("machine page with no verifier involved is missing %q", want)
		}
	}
	if strings.Contains(body, link) || strings.Contains(body, otherLink) {
		t.Error("machine page lists a job no verifier is involved with")
	}

	verifier, _, err := st.RegisterVerifier(
		store.VerifierKindFleetPeerAgent, "machine-page-verifier", peerID, "")
	if err != nil {
		t.Fatal(err)
	}
	preview, err := st.PreviewOperatorVerificationAssignment(verifier.VerifierID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorVerificationAssignment(store.OperatorVerificationAssignmentRequest{
		VerifierID: verifier.VerifierID, JobID: jobID, ConfirmVerifierName: preview.VerifierName,
		PreviewDigest: preview.PreviewDigest, Reason: "machine page test",
		AssignedBy: "tailscale-user:machine-page", IdempotencyKey: "machine-page-independent",
		RequestDigest: "sha256:machine-page-independent",
	}); err != nil {
		t.Fatal(err)
	}
	assertMachineIndependentRow(t, s, st, page, jobID, "en", []string{
		"absent", "Sent; waiting for its report", "machine-page-verifier", "0 rows; live producers: 0",
	})
	if body := getInLanguage(t, s, page, "en"); strings.Contains(body, otherLink) {
		t.Error("machine page lists the job no verifier is involved with")
	}

	if err := st.RecordIndependentVerification(store.IndependentVerificationRequest{
		VerifierID: verifier.VerifierID, JobID: jobID, RuleID: "health",
		Command: "GET /health", StdoutExcerpt: "ok",
		ObservedDigest: "sha256:" + strings.Repeat("1", 64),
		Passed:         true, VerifiedAt: jobNow.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	assertMachineIndependentRow(t, s, st, page, jobID, "en", []string{
		"machine-page-verifier", "1 rows; live producers: 1",
	})
	assertMachineIndependentRow(t, s, st, page, jobID, "zh-Hant", []string{
		"獨立驗證", "驗證者回報的結果", "machine-page-verifier", "1 筆；可用產生者 1",
	})
}

// assertMachineIndependentRow reads the job's independent verdict from the
// operator contract and checks the machine page's row says the same.
func assertMachineIndependentRow(t *testing.T, s *Server, st *store.Store, page, jobID, language string, want []string) {
	t.Helper()
	evidence, err := operator.New(st).JobEvidence(operator.JobEvidenceRequest{JobID: jobID, Limit: 1}, time.Now().UTC())
	if err != nil || evidence.Independent == nil {
		t.Fatalf("job evidence: %v", err)
	}
	locale := navigationLocaleEnglish
	if language == "zh-Hant" {
		locale = navigationLocaleTraditionalChinese
	}
	verdict := evidence.Independent.Verdict
	want = append(want,
		`href="/jobs/`+jobID+`#job-independent"`,
		`<span class="`+independentVerdictClass(verdict)+`">`+verdict+`</span> `+
			html.EscapeString(mustTextOf(t, independentVerdictText(verdict), locale)),
		strconv.Itoa(evidence.Independent.Total),
	)
	if len(evidence.Independent.Assignments) == 0 {
		t.Fatal("the test job has no assignment")
	}
	for _, assignment := range evidence.Independent.Assignments {
		want = append(want, `<span class="`+assignmentStateClass(assignment.State)+`">`+
			html.EscapeString(mustTextOf(t, assignmentStateText(assignment.State), locale))+`</span>`)
	}
	body := getInLanguage(t, s, page, language)
	start := strings.Index(body, `id="independent"`)
	if start < 0 {
		t.Fatalf("machine page in %s has no independent verification section", language)
	}
	section := body[start:]
	if end := strings.Index(section, "<h2"); end > 0 {
		section = section[:end]
	}
	for _, text := range want {
		if !strings.Contains(section, text) {
			t.Errorf("machine page (%s, verdict %s) independent section is missing %q", language, verdict, text)
		}
	}
}

// TestOneUnreadableJobDoesNotTakeTheMachinePageDown keeps the device page up
// when one listed job's evidence cannot be read. The row says so; the other
// sections still render.
func TestOneUnreadableJobDoesNotTakeTheMachinePageDown(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	machineID := enroll(t, st, "independent-unreadable", now)
	jobID, token, jobNow := createWebJob(t, st, machineID, false)
	startWebJob(t, st, machineID, jobID, token, jobNow)
	// A verification row with no provenance, as an older Hub wrote them.
	if _, err := st.DB().Exec(`INSERT INTO verification_results(verification_id,job_id,machine_id,rule_id,command,stdout_excerpt,passed,verified_at) VALUES ('legacy-row',?,?,'legacy','','',1,?)`,
		jobID, machineID, now.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err := operator.New(st).JobEvidence(operator.JobEvidenceRequest{JobID: jobID, Limit: 1}, now); err == nil {
		t.Fatal("the legacy row did not make the job evidence unreadable; this test no longer covers the failure")
	}
	for language, want := range map[string]string{
		"en":      "The Hub could not read this job&#39;s evidence. The Hub log names the reason.",
		"zh-Hant": "Hub 讀不到這張工作單的證據，原因記在 Hub 的紀錄裡。",
	} {
		body := getInLanguage(t, s, "/machines/"+machineID, language)
		for _, text := range []string{want, `href="/jobs/` + jobID + `#job-independent"`, `id="jobs"`} {
			if !strings.Contains(body, text) {
				t.Errorf("machine page (%s) with an unreadable job is missing %q", language, text)
			}
		}
	}
}
