package web

import (
	"encoding/csv"
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updatePageFleet has one device in each place the page sorts: a Canary
// device whose ring is paused and asks for a newer version than it runs, a
// Stable device that runs what it was asked for, and a monitor-only device in
// no ring.
func updatePageFleet(t *testing.T, st *store.Store) (canary, stable, loose string) {
	t.Helper()
	now := time.Now().UTC()
	canary = enroll(t, st, "canary-runner", now.Add(-time.Hour))
	stable = enroll(t, st, "stable-runner", now.Add(-time.Hour))
	loose = enroll(t, st, "loose-runner", now.Add(-time.Hour))
	matched := true
	for id, version := range map[string]string{canary: "2026.9.5", stable: "2026.9.8"} {
		if err := st.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-2 * time.Minute),
			OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
				UnitFound: true, MainPID: 42, ProcessMatchesUnit: &matched, RunningDirVersion: version,
			}},
		}, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetMachineChannel(canary, "canary"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMachineChannel(stable, "stable"); err != nil {
		t.Fatal(err)
	}
	for _, ring := range []string{"canary", "stable"} {
		// The Store keeps managed OpenClaw writes for deployments; the report
		// reads only the intent's version, so a spec kind the direct write
		// accepts carries it.
		if _, _, err := st.CreateDesiredState("channel", ring, "openclaw", "openclaw",
			`{"kind":"claude-cli","version":"2026.9.8"}`, "operator@test"); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`UPDATE update_rings SET paused=1,paused_at=?,paused_by=?,pause_reason=?,revision=revision+1 WHERE ring_id='canary'`,
			[]any{now.Add(-time.Hour).Format(time.RFC3339), "user:ted@example.com", "gateway fix"}},
		{`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`, []any{loose}},
	} {
		if _, err := st.DB().Exec(statement.query, statement.args...); err != nil {
			t.Fatalf("%s: %v", statement.query, err)
		}
	}
	return canary, stable, loose
}

func TestUpdateReportPageShowsWhatHoldsEachDevice(t *testing.T) {
	s, st := newServer(t)
	canary, stable, loose := updatePageFleet(t, st)
	body := html.UnescapeString(getInLanguage(t, s, "/reports/updates", "en"))
	for _, want := range []string{
		"Update status", "2 / 3", "Something keeps these devices from the next update",
		"Its ring is paused.", "Reason given: gateway fix",
		"In no ring, so no deployment reaches this device.",
		"Monitor only: this device takes no jobs from the Hub.",
		"Asked of its ring", "Nothing asked", "Not reported yet",
		`href="/reports/updates.csv"`, `href="/reports/updates?held=1"`, `href="/reports/updates?ring=canary"`,
		`<strong aria-current="page">All rings</strong>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks %q:\n%s", want, tail(body, 4000))
		}
	}
	// Held devices come first, and a device that runs what it was asked for
	// says nothing holds it.
	first, second, last := strings.Index(body, "/machines/"+canary), strings.Index(body, "/machines/"+loose), strings.Index(body, "/machines/"+stable)
	if first < 0 || second < first || last < second {
		t.Fatalf("row order canary=%d loose=%d stable=%d", first, second, last)
	}
	if !strings.Contains(body[last:], `<span class="st green">Nothing</span>`) {
		t.Fatalf("the Stable device should read as not held:\n%s", body[last:])
	}

	zh := html.UnescapeString(getInLanguage(t, s, "/reports/updates", "zh-TW"))
	for _, want := range []string{"更新狀態", "它的環已暫停。", "留下的理由：gateway fix", "不在任何環裡，所以不會收到任何部署。", "只監看：這台不接 Hub 派的工作單。"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("zh-Hant page lacks %q", want)
		}
	}
}

func TestUpdateReportPageFiltersAndExportsTheSameRows(t *testing.T) {
	s, st := newServer(t)
	canary, stable, loose := updatePageFleet(t, st)

	held := html.UnescapeString(getInLanguage(t, s, "/reports/updates?held=1", "en"))
	if !strings.Contains(held, "Showing 2 of 3 devices.") || strings.Contains(held, "/machines/"+stable) ||
		!strings.Contains(held, `href="/reports/updates.csv?held=1"`) || !strings.Contains(held, `href="/reports/updates?ring=canary&held=1"`) ||
		!strings.Contains(held, `<strong aria-current="page">Held back only</strong>`) || !strings.Contains(held, `href="/reports/updates">Show every device`) {
		t.Fatalf("held filter page:\n%s", tail(held, 4000))
	}
	none := html.UnescapeString(getInLanguage(t, s, "/reports/updates?ring=none", "en"))
	if !strings.Contains(none, "/machines/"+loose) || strings.Contains(none, "/machines/"+canary) || strings.Contains(none, "/machines/"+stable) {
		t.Fatalf("ring=none page should list only the device in no ring")
	}
	empty := html.UnescapeString(getInLanguage(t, s, "/reports/updates?ring=stable&held=1", "en"))
	if !strings.Contains(empty, "No device matches this filter.") {
		t.Fatalf("empty filter page:\n%s", tail(empty, 2000))
	}

	rec := getWithLanguage(t, s, "/reports/updates.csv?held=1", nil, "en")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("csv = %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, row := range rows {
		for _, cell := range row {
			if cell == canary || cell == loose || cell == stable {
				ids = append(ids, cell)
			}
		}
	}
	if strings.Join(ids, ",") != canary+","+loose {
		t.Fatalf("held CSV rows = %v, want the canary then the loose device", ids)
	}
}

func TestUpdateReportPageRefusesALinkItCannotRead(t *testing.T) {
	s, _ := newServer(t)
	for _, path := range []string{
		"/reports/updates?", "/reports/updates?ring=", "/reports/updates?ring=beta", "/reports/updates?held=0",
		"/reports/updates?ring=canary&ring=stable", "/reports/updates?sort=name", "/reports/updates.csv?held=true",
	} {
		rec := getWithLanguage(t, s, path, nil, "en")
		key := "link.rings"
		if strings.Contains(path, ".csv?") {
			key = "gaps.link_invalid"
		}
		if rec.Code != http.StatusBadRequest || !refusalMatches(rec, path, mustText(t, navigationLocaleEnglish, key)) {
			t.Fatalf("GET %s = %d %q", path, rec.Code, rec.Body.String())
		}
	}
}

func TestUpdateHoldTextCoversEveryHold(t *testing.T) {
	id, reason := "deployment-1", "a person's reason"
	for _, kind := range operator.UpdateHoldKinds() {
		hold := operator.UpdateHold{Kind: kind, DeploymentID: &id, Reason: &reason, Sentence: "the Hub's sentence"}
		codes := []string{""}
		switch kind {
		case operator.UpdateHoldExcluded:
			codes = []string{"conflict", "missing_package", "unknown_node", "noncompliant", "something_new"}
		case operator.UpdateHoldDeploymentPaused:
			codes = []string{store.DeploymentPauseOperator, store.DeploymentPauseRing, operator.UpdateDeploymentPauseFailedBatch, operator.UpdateDeploymentPauseCanaryHold, "something_new"}
		case operator.UpdateHoldJobFailed:
			codes = []string{string(deploy.Failed), string(deploy.Rejected), string(deploy.LeaseExpired), string(deploy.ManualIntervention), "something_new"}
		}
		for _, code := range codes {
			if code != "" {
				hold.Code = &code
			}
			for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
				text, err := updateHoldText(hold).render(locale)
				if err != nil || text == "" || text == hold.Sentence {
					t.Fatalf("%s/%s in %s = %q, %v", kind, code, locale, text, err)
				}
			}
		}
	}
}

// A Stable deployment that skipped the wait shows the same Expedited badge on
// the report as on its own page, and a device whose own job failed reads as
// held, with its job's state, so Held back only finds it.
func TestUpdateReportPageShowsTheExpeditedBadgeAndAFailedJob(t *testing.T) {
	s, st := newServer(t)
	// The Stable fixture moves its machine out of canary, so it goes first.
	stable, stableJobs, _ := webDeployment(t, st, "stable", "report-stable-target")
	now := time.Now().UTC()
	if _, err := st.DB().Exec(`UPDATE jobs SET state=?, terminal_at=? WHERE job_id=?`,
		deploy.Succeeded, now.Format(time.RFC3339), stableJobs[0].JobID); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.SetDeploymentState(stable.DeploymentID, store.DeploymentRunning, store.DeploymentFinished, now); err != nil || !changed {
		t.Fatalf("finish stable changed=%t err=%v", changed, err)
	}
	canary, canaryJobs, ids := webDeployment(t, st, "canary", "report-canary-target")
	failedID := ids["report-canary-target"]
	if _, err := st.DB().Exec(`UPDATE jobs SET state=?, terminal_at=? WHERE job_id=?`,
		deploy.Failed, now.Format(time.RFC3339), canaryJobs[0].JobID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO deployment_expedites
 (deployment_id,canary_deployment_id,reason,approved_by_subject,approved_at,skipped_business_days,skipped_until)
 VALUES (?,?,?,?,?,?,?)`, stable.DeploymentID, canary.DeploymentID, "vendor security fix", "tailscale-user:42",
		now.Format(time.RFC3339Nano), 2, now.Add(48*time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	// The device whose job failed still runs the release before the one it
	// was asked for.
	matched := true
	if err := st.RecordObservation(failedID, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
			UnitFound: true, MainPID: 42, ProcessMatchesUnit: &matched, RunningDirVersion: "2026.9.1",
		}},
	}, now); err != nil {
		t.Fatal(err)
	}

	for language, wants := range map[string][]string{
		"en":      {"This device's job in deployment " + canary.DeploymentID + " did not succeed (Failed)."},
		"zh-Hant": {"這台在部署 " + canary.DeploymentID + " 的工作單沒有成功（失敗）。"},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/reports/updates?held=1", language))
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s held-only page lacks %q:\n%s", language, want, tail(body, 4000))
			}
		}
		if !strings.Contains(body, "/machines/"+failedID) {
			t.Errorf("%s held-only page hides the device whose job failed", language)
		}
	}
	for language, label := range map[string]string{"en": ">Expedited<", "zh-Hant": ">已略過等候<"} {
		all := html.UnescapeString(getInLanguage(t, s, "/reports/updates", language))
		badge := strings.Index(all, `class="expedited-badge"`)
		if badge < 0 || strings.Count(all, `class="expedited-badge"`) != 1 || !strings.Contains(all[badge:], label) ||
			!strings.Contains(all[max(0, badge-200):badge], `href="/deployments/`+stable.DeploymentID+`"`) {
			t.Fatalf("%s: the badge should sit once, beside the expedited Stable deployment:\n%s", language, tail(all, 4000))
		}
	}
}
