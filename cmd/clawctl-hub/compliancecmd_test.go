package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func complianceCLIFixture(t *testing.T) (jobsFixture, machineCommandDeps) {
	t.Helper()
	f := settingAPIFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	deps.discoverHubURL = func() (string, error) { return base, nil }
	return f, deps
}

func runComplianceCLI(t *testing.T, deps machineCommandDeps, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := runComplianceCommandWithDeps(t.Context(), args, &out, &errOut, deps); err != nil {
		t.Fatalf("compliance %v: %v; stderr=%s", args, err, errOut.String())
	}
	return out.String()
}

func TestComplianceCLIPublishesAssignsAndPrintsTheEvidence(t *testing.T) {
	f, deps := complianceCLIFixture(t)
	const reason = "PRIVATE_COMPLIANCE_CLI_REASON"

	empty := runComplianceCLI(t, deps, "list")
	if !strings.Contains(empty, "evaluated at: ") ||
		!strings.Contains(empty, "(no compliance policies published yet)") ||
		!strings.Contains(empty, "No compliance policy assigned") {
		t.Fatalf("空盤面=%q", empty)
	}

	preview := runComplianceCLI(t, deps, "publish", "--policy", "fleet-floor",
		"--checkin-max-age", "15m", "--settings-applied", "--preview")
	if !strings.Contains(preview, "revision 0 → 1") ||
		!strings.Contains(preview, "checkin_max_age(at most 900 sec)") ||
		!strings.Contains(preview, "affects 0 machines") || !strings.Contains(preview, "without --preview") {
		t.Fatalf("發佈預覽=%q", preview)
	}

	published := runComplianceCLI(t, deps, "publish", "--policy", "fleet-floor",
		"--checkin-max-age", "15m", "--settings-applied", "--reason", reason)
	if !strings.Contains(published, "fleet-floor revision 1 published") ||
		!strings.Contains(published, "compliance assign --scope machine") ||
		strings.Contains(published, reason) {
		t.Fatalf("發佈輸出=%q", published)
	}

	// 同一組規則換個順序寫還是同一份規則，不會產生新 revision。
	same := runComplianceCLI(t, deps, "publish", "--policy", "fleet-floor",
		"--settings-applied", "--checkin-max-age", "15m", "--reason", reason)
	if !strings.Contains(same, "is still revision 1") {
		t.Fatalf("重複發佈輸出=%q", same)
	}

	assignPreview := runComplianceCLI(t, deps, "assign", "--scope", "machine",
		"--scope-id", f.machine.id, "--policy", "fleet-floor", "--revision", "1", "--preview")
	if !strings.Contains(assignPreview, "unassigned (not evaluated)") ||
		!strings.Contains(assignPreview, "fleet-floor@1") ||
		!strings.Contains(assignPreview, "affects 1 machines") {
		t.Fatalf("指派預覽=%q", assignPreview)
	}

	assigned := runComplianceCLI(t, deps, "assign", "--scope", "machine",
		"--scope-id", f.machine.id, "--policy", "fleet-floor", "--revision", "1", "--reason", reason)
	if !strings.Contains(assigned, "assigned fleet-floor@1") ||
		!strings.Contains(assigned, "compliance list") || strings.Contains(assigned, reason) {
		t.Fatalf("指派輸出=%q", assigned)
	}

	// 指派完、機器還沒報到：盤面說從未報到，不說不符合。
	silent := runComplianceCLI(t, deps, "list")
	if !strings.Contains(silent, "Device has never checked in") || !strings.Contains(silent, "fleet-floor@1") {
		t.Fatalf("尚未報到的盤面=%q", silent)
	}

	// 新鮮度是對 Hub 的鐘量的，所以報到時間用真的現在。
	base := time.Now().UTC()
	first := settingCheckin(t, f, base, "")
	unmeasured := runComplianceCLI(t, deps, "list")
	if !strings.Contains(unmeasured, "A rule could not be measured") ||
		!strings.Contains(unmeasured, "checkin_max_age=pass settings_applied=unmeasured") {
		t.Fatalf("只報到、沒回報 digest 的盤面=%q", unmeasured)
	}

	settingCheckin(t, f, base.Add(time.Second), first.SettingsDigest)

	// 預覽一路走得通、只少了 --reason 的指派，必須在送出寫入之前就被擋下來。
	var noReason, noReasonErr bytes.Buffer
	err := runComplianceCommandWithDeps(t.Context(), []string{"assign", "--scope", "machine",
		"--scope-id", f.machine.id, "--policy", "fleet-floor", "--revision", "1"},
		&noReason, &noReasonErr, deps)
	if err == nil {
		t.Fatalf("沒有 --reason 的指派被接受了：%s", noReason.String())
	}
	if !strings.Contains(err.Error(), "--reason is required") {
		t.Fatalf("沒有 --reason 的錯誤沒說清楚缺什麼：%v", err)
	}

	board := runComplianceCLI(t, deps, "list")
	if !strings.Contains(board, "Compliant") ||
		!strings.Contains(board, "checkin_max_age=pass settings_applied=pass") ||
		!strings.Contains(board, "checkin_max_age(at most 900 sec) settings_applied") {
		t.Fatalf("回報 digest 之後的盤面=%q", board)
	}
}

func TestComplianceCLIRejectsUnusableInput(t *testing.T) {
	f, deps := complianceCLIFixture(t)
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"一條規則都沒指定": {[]string{"publish", "--policy", "p", "--reason", "r"},
			"at least one rule flag must be specified"},
		"新鮮度不是整秒": {[]string{"publish", "--policy", "p", "--checkin-max-age", "900500ms"},
			"--checkin-max-age must be positive whole seconds"},
		"scope 不認得": {[]string{"assign", "--scope", "tenant", "--scope-id", "x",
			"--policy", "p", "--revision", "1"}, "--scope only accepts machine or channel"},
		"原則不存在": {[]string{"assign", "--scope", "machine", "--scope-id", f.machine.id,
			"--policy", "nobody", "--revision", "1", "--reason", "r"}, "failed to preview compliance assignment"},
		"寬限期不是整秒": {[]string{"publish", "--policy", "p", "--checkin-max-age", "900s",
			"--block-jobs-after", "1500ms"}, "--block-jobs-after must be whole seconds between 0 and 86400s"},
		"寬限期超過一天": {[]string{"publish", "--policy", "p", "--checkin-max-age", "900s",
			"--block-jobs-after", "25h"}, "--block-jobs-after must be whole seconds between 0 and 86400s"},
		"多餘的位置參數":         {[]string{"list", "extra"}, "positional arguments not accepted"},
		"不認得的動作":          {[]string{"rename"}, "unrecognized subcommand"},
		"沒有指定 subcommand": {nil, "must specify list, publish, or assign"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := runComplianceCommandWithDeps(t.Context(), tc.args, &out, &errOut, deps)
			if err == nil {
				t.Fatalf("%v 被接受了：%s", tc.args, out.String())
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v 的錯誤是 %q，沒有說 %q", tc.args, err, tc.want)
			}
		})
	}
}

// CLI 這一面要說得出兩件事：這份原則不符合時會做什麼，以及現在對每一台做到
// 哪一步了。少了任何一件，操作員得回網頁才知道自己按下去會發生什麼。
func TestComplianceCLICarriesTheConsequenceThroughPreviewPublishAndBoard(t *testing.T) {
	f, deps := complianceCLIFixture(t)
	const reason = "PRIVATE_COMPLIANCE_ACTION_REASON"

	preview := runComplianceCLI(t, deps, "publish", "--policy", "job-floor",
		"--checkin-max-age", "15m", "--block-jobs-after", "1h", "--preview")
	for _, want := range []string{
		"actions block_jobs(grace 3600s)",
		"Withhold jobs: Gets no new jobs and is left out of new deployments, applies after 1 hour of continuous noncompliance",
	} {
		if !strings.Contains(preview, want) {
			t.Fatalf("發佈預覽沒說出後果 %q：%q", want, preview)
		}
	}

	published := runComplianceCLI(t, deps, "publish", "--policy", "job-floor",
		"--checkin-max-age", "15m", "--block-jobs-after", "1h", "--reason", reason)
	if !strings.Contains(published, "job-floor revision 1 published") ||
		!strings.Contains(published, "actions block_jobs(grace 3600s)") {
		t.Fatalf("發佈輸出=%q", published)
	}

	assigned := runComplianceCLI(t, deps, "assign", "--scope", "machine",
		"--scope-id", f.machine.id, "--policy", "job-floor", "--revision", "1", "--reason", reason)
	if !strings.Contains(assigned, "Withhold jobs: ") {
		t.Fatalf("指派輸出沒說出會對這台做什麼：%q", assigned)
	}

	// 從未報到不是不符合：動作欄要說未觸發。
	silent := runComplianceCLI(t, deps, "list")
	if !strings.Contains(silent, "block_jobs(grace 3600s)") ||
		!strings.Contains(silent, "Withhold jobs=not triggered") {
		t.Fatalf("尚未報到的盤面=%q", silent)
	}

	// 連續不符合超過寬限期：動作欄要說生效中。
	stale := time.Now().UTC().Add(-3 * time.Hour)
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: stale, AgentVersion: "test",
	}, stale); err != nil {
		t.Fatalf("寫入測試 check-in 失敗：%v", err)
	}
	enforced := runComplianceCLI(t, deps, "list")
	if !strings.Contains(enforced, "Withhold jobs=in force") {
		t.Fatalf("超過寬限期的盤面=%q", enforced)
	}

	// 只回報的原則要說它只回報，而且機器那一列沒有動作可講。
	quiet, quietDeps := complianceCLIFixture(t)
	runComplianceCLI(t, quietDeps, "publish", "--policy", "watch-floor",
		"--checkin-max-age", "15m", "--reason", reason)
	runComplianceCLI(t, quietDeps, "assign", "--scope", "machine",
		"--scope-id", quiet.machine.id, "--policy", "watch-floor", "--revision", "1", "--reason", reason)
	board := runComplianceCLI(t, quietDeps, "list")
	if !strings.Contains(board, "report only") || strings.Contains(board, "Withhold jobs") {
		t.Fatalf("只回報的盤面=%q", board)
	}
}

func TestComplianceCLISoftwareAssignment(t *testing.T) {
	f, deps := complianceCLIFixture(t)
	var out, help bytes.Buffer
	_ = runComplianceCommandWithDeps(t.Context(), []string{"--help"}, &out, &help, deps)
	if !strings.Contains(help.String(), "--software-assignment") ||
		!strings.Contains(help.String(), "--ai-policy-delivered") || !strings.Contains(help.String(), "--ai-policy-in-effect") ||
		strings.Count(help.String(), "never withholds jobs") < 3 {
		t.Fatalf("help %q", help.String())
	}
	preview := runComplianceCLI(t, deps, "publish", "--policy", "apps", "--software-assignment",
		"--ai-policy-delivered", "--ai-policy-in-effect", "--preview")
	if !strings.Contains(preview, "rules software_assignment ai_policy_delivered ai_policy_in_effect, actions report only") {
		t.Fatalf("preview %q", preview)
	}
	published := runComplianceCLI(t, deps, "publish", "--policy", "apps", "--software-assignment",
		"--ai-policy-delivered", "--ai-policy-in-effect",
		"--jobs-enabled", "--block-jobs-after", "0", "--reason", "check apps")
	if !strings.Contains(published, "rules jobs_enabled software_assignment ai_policy_delivered ai_policy_in_effect,") {
		t.Fatalf("publish %q", published)
	}
	runComplianceCLI(t, deps, "assign", "--scope", "machine", "--scope-id", f.machine.id,
		"--policy", "apps", "--revision", "1", "--reason", "check apps")
	now := time.Now().UTC()
	enabled := true
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled,
	}, now); err != nil {
		t.Fatal(err)
	}
	board := runComplianceCLI(t, deps, "list")
	if !strings.Contains(board, "jobs_enabled=pass software_assignment=unmeasured") ||
		!strings.Contains(board, "ai_policy_delivered=unmeasured ai_policy_in_effect=unmeasured") ||
		!strings.Contains(board, "Withhold jobs=not triggered") {
		t.Fatalf("board %q", board)
	}
}
