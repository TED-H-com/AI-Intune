package web

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestPromoteReasonsHaveCatalogText(t *testing.T) {
	book := rollout.Sentences()
	for _, code := range book.Codes() {
		id, ok := promoteSentenceIDs[code]
		if !ok {
			t.Errorf("promote reason %q has no catalog id", code)
			continue
		}
		if m, ok := messages[id]; !ok || m.en != book.Template(code) {
			t.Errorf("catalog %q English = %q, want the gate's template %q", id, m.en, book.Template(code))
		}
	}
	if len(promoteSentenceIDs) != len(book.Codes()) {
		t.Errorf("promoteSentenceIDs has %d ids for %d promote reasons", len(promoteSentenceIDs), len(book.Codes()))
	}
	if got := messages["promote.locked"].en; got != rollout.LockedSummaryPrefix+"%s" {
		t.Errorf("promote.locked English = %q, want the gate's prefix %q", got, rollout.LockedSummaryPrefix)
	}
}

// lockedBoundaryReason is the boundary reason the Hub stores when the promote
// gate refuses a stable batch: the gate's error, as deploymentdriver writes it.
func lockedBoundaryReason(t *testing.T) (string, rollout.PromoteDecision) {
	t.Helper()
	finished := time.Date(2026, 9, 7, 10, 0, 0, 0, time.UTC)
	digest := strings.Repeat("a", 64)
	facts := rollout.PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &rollout.CanaryRun{
		DeploymentID: "deployment-1", FinishedAt: finished,
		Targets: []rollout.CanaryTarget{{
			DisplayName: "samplehub1", JobID: "job-1", Judged: true, Ran: true, Succeeded: true,
			LastObservation: finished.Add(14 * time.Hour), WorkloadObserved: true, OpenClawPresent: true,
			WorkloadReason: rollout.Say(phrase.P(rollout.SayWitnessFailed)),
			RunningVersion: "2026.9.2", AppliedDigest: digest, IndependentGate: rollout.IndependentGatePassed,
		}, {
			DisplayName: "samplehub2", JobID: "job-2", Judged: true, Ran: true, Succeeded: true,
			LastObservation: finished.Add(14 * time.Hour), WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true,
			RunningVersion: "2026.9.2", AppliedDigest: digest, IndependentGate: rollout.IndependentGateUnassigned,
		}},
	}, Silent: []rollout.SilentFailure{{
		FirstSeenAt: finished.Add(time.Hour), LastSeenAt: finished.Add(2 * time.Hour),
		DisplayName: "sampleagent2", Reason: store.UnreachableSilentFailure,
	}}}
	decision := rollout.PromoteGate(facts, finished.Add(14*time.Hour), time.UTC)
	if decision.Allowed {
		t.Fatal("fixture decision allows promotion")
	}
	return fmt.Errorf("%w: %s", store.ErrPromoteLocked, decision.Summary()).Error(), decision
}

// A promote lock reads in the page's language, the sentences it quotes
// included; another reason shows as written.
func TestBoundaryReasonReadsInThePageLanguage(t *testing.T) {
	reason, decision := lockedBoundaryReason(t)
	text := boundaryReasonText(store.DeploymentPausePromoteLocked, reason)
	en, err := text.render(navigationLocaleEnglish)
	if err != nil || en != decision.Summary() {
		t.Fatalf("English = %q, %v; want %q", en, err, decision.Summary())
	}
	zh, err := text.render(navigationLocaleTraditionalChinese)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"promote 鎖著：",
		"canary 2026-09-07 10:00 UTC 完成，最早",
		"canary 這段期間有沉默失敗：sampleagent2 2026-09-07 11:00 UTC～2026-09-07 12:00 UTC（失聯）",
		"samplehub1 不能當 canary 證人：最新同一批 workload observation 明確失敗",
		"samplehub2 的 canary（工作單 job-2） 尚未指派跨故障域 verifier",
		"；",
	} {
		if !strings.Contains(zh, want) {
			t.Errorf("Traditional Chinese reason lacks %q: %s", want, zh)
		}
	}
	for _, english := range []string{"Promotion is locked", "cannot witness", "Unreachable", "; "} {
		if strings.Contains(zh, english) {
			t.Errorf("Traditional Chinese reason still holds %q: %s", english, zh)
		}
	}

	other := boundaryReasonText(store.DeploymentPauseConflict, "store: active resource conflict")
	if got, _ := other.render(navigationLocaleTraditionalChinese); got != "store: active resource conflict" {
		t.Errorf("another kind's reason = %q, want it as written", got)
	}
}

// A reason stored before the Hub wrote English shows as written on a
// Traditional Chinese page and by its kind on an English page.
func TestBoundaryReasonStoredInChineseStaysReadable(t *testing.T) {
	reason := "store: promote locked: promote 鎖著：canary 尚未滿一個完整工作天"
	text := boundaryReasonText(store.DeploymentPausePromoteLocked, reason)
	if zh, err := text.render(navigationLocaleTraditionalChinese); err != nil || zh != reason {
		t.Errorf("Traditional Chinese = %q, %v; want %q", zh, err, reason)
	}
	en, err := text.render(navigationLocaleEnglish)
	if err != nil || hasHan(en) || !strings.Contains(en, store.DeploymentPausePromoteLocked) {
		t.Errorf("English = %q, %v; want the kind without Chinese", en, err)
	}
}

// The dashboard names why a stable deployment stopped, in each language.
func TestDashboardShowsAPromoteLockInThePageLanguage(t *testing.T) {
	s, st := newServer(t)
	d, _, _ := webDeployment(t, st, "canary", "first", "second")
	reason, decision := lockedBoundaryReason(t)
	if changed, err := st.PauseDeploymentAtBoundary(d.DeploymentID, 1, store.DeploymentPausePromoteLocked,
		reason, time.Now().UTC()); err != nil || !changed {
		t.Fatalf("boundary pause changed=%v err=%v", changed, err)
	}
	en := getInLanguage(t, s, "/", "en")
	if !strings.Contains(en, "Promotion is locked: "+decision.Reasons[0]) {
		t.Errorf("English dashboard lacks the promote reasons: %s", en)
	}
	zh := getInLanguage(t, s, "/", "zh-Hant")
	for _, want := range []string{"安全閘門", "promote 鎖著：", "尚未指派跨故障域 verifier"} {
		if !strings.Contains(zh, want) {
			t.Errorf("Traditional Chinese dashboard lacks %q", want)
		}
	}
	// The Hub event list keeps the event's own English detail; the headline
	// is the only other place the reason shows.
	if n := strings.Count(zh, "Promotion is locked"); n != 1 {
		t.Errorf("Traditional Chinese dashboard shows the English promote reason %d times outside the Hub event, want only the event", n-1)
	}
	if n := strings.Count(en, "Promotion is locked"); n != 2 {
		t.Errorf("English dashboard shows the promote reason %d times, want the headline and the Hub event", n)
	}
}
