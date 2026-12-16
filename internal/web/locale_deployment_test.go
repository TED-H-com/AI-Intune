package web

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestDeploymentPagesRenderInTheRequestLanguage walks the deployment ledger,
// the new deployment form, a paused deployment, the create review and each
// action review in both locales. Every page declares the request language and
// shows nothing in the other one; deployment and device names are data.
func TestDeploymentPagesRenderInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	empty, _ := newServer(t)
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	d, jobs, _ := webDeployment(t, st, "canary", "paused-target", "waiting-target")
	_, record := attachVerifiedDeploymentMaterial(t, s, st, d)
	now := time.Now().UTC()
	failDeploymentJob(t, st, jobs[0], now)
	if changed, err := st.SetDeploymentState(d.DeploymentID, store.DeploymentRunning, store.DeploymentPaused, now); err != nil || !changed {
		t.Fatalf("pause changed=%v err=%v", changed, err)
	}
	detail := "/deployments/" + d.DeploymentID
	create := url.Values{
		"channel": {"canary"}, "version": {record.Version}, "artifact_sha256": {record.SHA256},
		"batch_size": {"1"}, "execution_timeout_seconds": {"600"}, "irreversible": {"false"}, "reason": {"locale walk"},
	}
	reason := url.Values{"reason": {"locale walk"}}

	type walkPage struct {
		name string
		get  func(acceptLanguage string) *httptest.ResponseRecorder
		ids  []localizedText
	}
	getPage := func(server *Server, path string) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			mux := http.NewServeMux()
			server.Routes(mux)
			rec := httptest.NewRecorder()
			req := requestWithCapabilities(http.MethodGet, path, names)
			req.Header.Set("Accept-Language", acceptLanguage)
			mux.ServeHTTP(rec, req)
			return rec
		}
	}
	postPage := func(path string, form url.Values) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return postFormInLanguage(t, s, path, form, acceptLanguage)
		}
	}
	pages := []walkPage{
		{"empty ledger", getPage(empty, "/deployments"), []localizedText{localized("deployments.heading"), localized("deployments.view.all.empty"), localized("deployments.empty.preview")}},
		{"empty active view", getPage(empty, "/deployments?view=active"), []localizedText{localized("deployments.view.active.empty")}},
		{"empty stuck view", getPage(empty, "/deployments?view=stuck"), []localizedText{localized("deployments.view.stuck.empty")}},
		{"empty finished view", getPage(empty, "/deployments?view=finished"), []localizedText{localized("deployments.view.finished.empty")}},
		{"empty new deployment", getPage(empty, "/deployments?view=new"), []localizedText{localized("deployments.new.heading"), localized("deployment.settings_form.heading"), localized("deployments.artifacts.empty")}},
		{"ledger", getPage(s, "/deployments"), []localizedText{localized("deployments.view.all.heading"), localized("deployments.column.jobs"), localized("deployments.column.attempt")}},
		{"stuck view", getPage(s, "/deployments?view=stuck"), []localizedText{localized("deployments.view.stuck.heading")}},
		{"new deployment", getPage(s, "/deployments?view=new"), []localizedText{localized("deployments.artifacts.heading"), localized("deployment.settings_form.preview")}},
		{"paused deployment", getPage(s, detail), []localizedText{
			localized("deployment.stuck.terminal.heading", 1), localized("deployment.targets.heading"), localized("deployment.excluded.empty"),
			localized("deployment.canary.heading"), localized("deployment.status.failed_batch", 1), localized("deployment.blocker.failed_batch_requires_explicit_skip"),
			localized("deployment.retry.preview"), localized("deployment.abandon.preview"), localized("deployment.previous.none"), localized("deployment.settings.heading"),
		}},
		{"create review", postPage("/deployments/preview", create), []localizedText{
			localized("deployment.create.material.heading"), localized("deployment.create.blocked"), localized("deployment.blocker.active_resource_deployment"),
			localized("deployment.create.active_after"), localized("deployment.create.cancel"),
		}},
		{"continue review", postPage(detail+"/continue-preview", reason), []localizedText{localized("deployment.action.continue.title"), localized("deployment.action.blocked"), localized("deployment.excluded.heading")}},
		{"skip review", postPage(detail+"/skip-failed-batch-preview", reason), []localizedText{localized("deployment.skip.heading"), localized("deployment.action.snapshot")}},
		{"retry review", postPage(detail+"/retry-preview", reason), []localizedText{
			localized("deployment.action.retry.title"), localized("deployment.action.effect"), localized("deployment.action.retry.scope"),
			localized("deployment.action.retry.plan"), localized("deployment.action.retry.submit"),
		}},
		{"pause review", postPage(detail+"/pause-preview", reason), []localizedText{localized("deployment.action.pause.title"), localized("deployment.action.blocked"), localized("deployment.blocker.not_running")}},
		{"abandon review", postPage(detail+"/abandon-preview", reason), []localizedText{localized("deployment.action.abandon.title"), localized("deployment.action.confirm_id"), localized("deployment.action.abandon.submit")}},
	}
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range pages {
				response := page.get(test.acceptLanguage)
				body := response.Body.String()
				if response.Code != http.StatusOK || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d:\n%s", page.name, response.Code, tail(body, 400))
				}
				for label, got := range map[string]string{
					"Content-Language": response.Header().Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
					}
				}
				// The Traditional Chinese pages keep their wording from before
				// this page was localized, which names actions and states by
				// their English tokens; only the English pages must be free of
				// the other language.
				if test.tag == "en" {
					assertOneLanguage(t, page.name, body, test.tag)
				}
				text := html.UnescapeString(body)
				for _, id := range page.ids {
					if want := strings.TrimSpace(mustTextOf(t, id, locale)); !strings.Contains(text, want) {
						t.Errorf("%s is missing the %s text of %s %q", page.name, test.tag, id.ID, want)
					}
				}
			}
		})
	}
}

// TestDeploymentBlockerAndImpactWordingMatchesTheOperator keeps the catalog's
// English equal to the operator sentences the CLI and API show, for every
// blocker token DeploymentBlockerLabel names and every impact, and gives each
// its own Traditional Chinese.
func TestDeploymentBlockerAndImpactWordingMatchesTheOperator(t *testing.T) {
	tokens := operatorBlockerTokens(t)
	if len(tokens) < 10 {
		t.Fatalf("read only %d blocker tokens from DeploymentBlockerLabel: %v", len(tokens), tokens)
	}
	for _, token := range append(tokens, "a_blocker_nobody_named") {
		text := deploymentBlocker(token)
		if _, known := deploymentBlockerIDs[token]; !known && token != "a_blocker_nobody_named" {
			t.Errorf("blocker %q has a sentence in the operator package but no catalog label", token)
		}
		assertOperatorSentence(t, "blocker "+token, text, operator.DeploymentBlockerLabel(token))
	}

	for _, action := range []string{"continue", "skip_failed_batch", "retry", "abandon", "pause", "not_an_action"} {
		for _, eligibility := range []operator.DeploymentActionEligibility{
			{Eligible: true, Outcome: "open_next_batch", AffectedTargets: 3},
			{Eligible: true, Outcome: "finish"},
			{Blockers: []string{"nonterminal_jobs", "no_terminal_failure_targets"}},
			{Blockers: []string{"control_revision_exhausted"}},
			{},
		} {
			reason := deploymentActionView(action, eligibility).Reason
			want := operator.DeploymentActionImpact(action, eligibility)
			if want == "" {
				if got, err := reason.render(navigationLocaleEnglish); err != nil || got != "" {
					t.Errorf("%s %+v reads %q (%v), want nothing", action, eligibility, got, err)
				}
				continue
			}
			assertOperatorSentence(t, fmt.Sprintf("%s %+v", action, eligibility), reason, want)
		}
	}

	for _, state := range deploy.AllJobStates {
		assertOperatorSentence(t, "terminal outcome "+string(state), localized(terminalOutcomeID(state)), operator.TerminalJobOutcome(state))
	}
}

// operatorBlockerTokens reads the case labels of DeploymentBlockerLabel, so a
// blocker added there without a catalog label fails here instead of showing
// the generic sentence.
func operatorBlockerTokens(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../operator/deployment.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var tokens []string
	ast.Inspect(file, func(node ast.Node) bool {
		fn, ok := node.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "DeploymentBlockerLabel" {
			return true
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			clause, ok := node.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range clause.List {
				if literal, ok := expr.(*ast.BasicLit); ok && literal.Kind == token.STRING {
					value, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatal(err)
					}
					tokens = append(tokens, value)
				}
			}
			return true
		})
		return false
	})
	return tokens
}

// TestCanaryReasonAndRollbackWordingMatchesRollout keeps the English catalog
// equal to what rollout.AssessCanary writes, phase by phase, so the page and
// the JSON API never describe one canary two ways.
func TestCanaryReasonAndRollbackWordingMatchesRollout(t *testing.T) {
	machine := func(id string, batch int, opened bool, state deploy.JobState) rollout.CanaryMachine {
		return rollout.CanaryMachine{MachineID: id, DisplayName: id, BatchNo: batch, Opened: opened, JobState: state}
	}
	inputs := map[string]rollout.CanaryInput{
		"no targets":    {State: "running"},
		"not singular":  {State: "running", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Running), machine("b", 1, true, deploy.Running)}},
		"not open":      {State: "running", Targets: []rollout.CanaryMachine{machine("a", 1, false, ""), machine("b", 2, false, "")}},
		"pending":       {State: "running", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Claimed), machine("b", 2, false, "")}},
		"ready hold":    {State: "running", PauseAfterCanary: true, Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Succeeded), machine("b", 2, false, "")}},
		"ready driver":  {State: "running", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Succeeded), machine("b", 2, false, "")}},
		"ready paused":  {State: "paused", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Succeeded), machine("b", 2, false, "")}},
		"ready preview": {State: "preview", Targets: []rollout.CanaryMachine{machine("a", 1, false, deploy.Succeeded), machine("b", 2, false, "")}},
		"expanding":     {State: "running", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Succeeded), machine("b", 2, true, deploy.Running)}},
		"expand stop":   {State: "paused", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Succeeded), machine("b", 2, true, deploy.Failed)}},
		"finished":      {State: "finished", Targets: []rollout.CanaryMachine{machine("a", 1, true, deploy.Succeeded), machine("b", 2, true, deploy.Succeeded)}},
	}
	for _, state := range []deploy.JobState{deploy.Failed, deploy.ManualIntervention, deploy.Rejected, deploy.LeaseExpired} {
		inputs["stopped "+string(state)] = rollout.CanaryInput{State: "paused", Targets: []rollout.CanaryMachine{machine("a", 1, true, state), machine("b", 2, false, "")}}
	}
	for name, input := range inputs {
		assessment := rollout.AssessCanary(input)
		text := canaryReasonText(assessment, input.PauseAfterCanary)
		if got, err := text.render(navigationLocaleEnglish); err != nil || got != assessment.Reason {
			t.Errorf("%s (%s): English reads %q (%v), rollout wrote %q", name, assessment.Phase, got, err, assessment.Reason)
		}
		if got, err := text.render(navigationLocaleTraditionalChinese); err != nil || got == assessment.Reason {
			t.Errorf("%s (%s): no Traditional Chinese wording: %q (%v)", name, assessment.Phase, got, err)
		}
	}

	if len(deploymentRollback) != len(rollout.RollbackSentences) {
		t.Fatalf("catalog has %d rollback sentences, rollout has %d", len(deploymentRollback), len(rollout.RollbackSentences))
	}
	for i, sentence := range rollout.RollbackSentences {
		if got, err := deploymentRollback[i].render(navigationLocaleEnglish); err != nil || got != sentence {
			t.Errorf("rollback sentence %d reads %q (%v), rollout has %q", i, got, err, sentence)
		}
	}
}

// TestCanarySilentFailureReasonKeepsTheJudgeSentenceInChinese shows the judge's
// own sentence in Traditional Chinese and a short label in English.
func TestCanarySilentFailureReasonKeepsTheJudgeSentenceInChinese(t *testing.T) {
	for reason, id := range map[string]string{
		"OpenClaw process 不存在（pid=0）": "attention.openclaw_stopped",
		"第 10 小時沒有合格完成事件，之前曾有 3 次成功":  "attention.workload",
	} {
		text := chineseSourceText{reason, localized(silentFailureReasonID(reason))}
		if got, _ := text.render(navigationLocaleTraditionalChinese); got != reason {
			t.Errorf("%q reads %q in Traditional Chinese", reason, got)
		}
		if got, want := mustTextOf(t, text, navigationLocaleEnglish), mustText(t, navigationLocaleEnglish, id); got != want {
			t.Errorf("%q reads %q in English, want %q", reason, got, want)
		}
	}
}

// The Store records an unreachable device's silent failure in English; the
// page shows it in its own language.
func TestCanarySilentFailureWhileUnreachableReadsInThePageLanguage(t *testing.T) {
	reason := store.UnreachableSilentFailure
	text := judgeText{reason, localized(silentFailureReasonID(reason))}
	if got := mustTextOf(t, text, navigationLocaleTraditionalChinese); got != "失聯" {
		t.Errorf("Traditional Chinese = %q, want 失聯", got)
	}
	if got := mustTextOf(t, text, navigationLocaleEnglish); got != "Unreachable" {
		t.Errorf("English = %q, want Unreachable", got)
	}
}

func mustTextOf(t *testing.T, text displayText, locale navigationLocale) string {
	t.Helper()
	value, err := text.render(locale)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// TestRolloutNamesJobStatesWithTheConsoleLabels keeps the job state words in
// rollout's sentences equal to the console's English labels, so a canary
// reason reads the same in the API and on the page.
func TestRolloutNamesJobStatesWithTheConsoleLabels(t *testing.T) {
	for state := range jobStateLabelIDs {
		label, err := jobStateText(state).render(navigationLocaleEnglish)
		if err != nil {
			t.Fatal(err)
		}
		if got := rollout.JobStateWords(state); got != label {
			t.Errorf("rollout names %q as %q, the console labels it %q", state, got, label)
		}
	}
	if got := rollout.JobStateWords("future_state"); got != "future_state" {
		t.Errorf("an unknown state reads %q, want its code", got)
	}
}
