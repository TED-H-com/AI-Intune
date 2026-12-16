package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func utcCalendar() (*time.Location, error) { return time.UTC, nil }

func applyRingSoak(t *testing.T, s *Store, preview UpdateRingSoakPreview, key string) (UpdateRingSoakResult, error) {
	t.Helper()
	revision := preview.Revision
	return s.ApplyUpdateRingSoak(UpdateRingSoakRequest{
		Ring: preview.Ring, BusinessDays: preview.NewBusinessDays, Reason: preview.Reason,
		ExpectedRevision: &revision, PreviewDigest: preview.PreviewDigest,
		IdempotencyKey: key, RequestDigest: digestOf(key + "\n" + preview.Reason + "\n" + preview.PreviewDigest),
		Audit: AuditEntry{SourceAddr: "127.0.0.1", AuthSubject: "admin:ted"},
	})
}

// A soak change is Stable only, 1 to 10 business days, needs a reason, is
// tied to its preview and the ring's revision, replays under its key, and
// is audited with a Hub event.
func TestUpdateRingSoakChangesStablesWait(t *testing.T) {
	s := rolloutStore(t)
	reason := "the 2026.9 line needs a longer look on Canary"

	if _, err := s.PreviewUpdateRingSoak("canary", 2, reason); !errors.Is(err, ErrUpdateRingSoakStableOnly) {
		t.Fatalf("canary soak preview err=%v", err)
	}
	if _, err := s.PreviewUpdateRingSoak("beta", 2, reason); !errors.Is(err, ErrUnknownUpdateRing) {
		t.Fatalf("unknown ring soak preview err=%v", err)
	}
	for _, days := range []int{0, 11, -1} {
		if _, err := s.PreviewUpdateRingSoak("stable", days, reason); !errors.Is(err, ErrUpdateRingSoakRange) {
			t.Fatalf("soak %d preview err=%v", days, err)
		}
	}
	if _, err := s.PreviewUpdateRingSoak("stable", 2, " "); ringPauseCode(err) != OperatorCodeReasonRequired {
		t.Fatalf("soak preview without a reason err=%v", err)
	}
	same, err := s.previewUpdateRingSoak("stable", 1, reason, utcCalendar)
	if err != nil || same.Allowed || len(same.Blockers) != 1 || same.Blockers[0] != "soak_unchanged" ||
		same.BusinessDays != 1 || same.Candidate != nil {
		t.Fatalf("unchanged soak preview=%+v err=%v", same, err)
	}
	if _, err := applyRingSoak(t, s, same, "ring-soak-same"); ringPauseCode(err) != OperatorCodeUpdateRingSoakUnchanged {
		t.Fatalf("unchanged soak apply err=%v", err)
	}

	preview, err := s.previewUpdateRingSoak("stable", 3, reason, utcCalendar)
	if err != nil || !preview.Allowed || len(preview.Blockers) != 0 || preview.BusinessDays != 1 ||
		preview.NewBusinessDays != 3 || preview.Revision != 1 || preview.Reason != reason || preview.PreviewDigest == "" {
		t.Fatalf("soak preview=%+v err=%v", preview, err)
	}
	stale := preview
	stale.PreviewDigest = "sha256:" + strings.Repeat("0", 64)
	if _, err := applyRingSoak(t, s, stale, "ring-soak-stale"); ringPauseCode(err) != OperatorCodeUpdateRingPreviewStale {
		t.Fatalf("stale soak apply err=%v", err)
	}
	pause, err := s.PreviewUpdateRingPause("stable", UpdateRingActionPause, "hold")
	if err != nil {
		t.Fatal(err)
	}
	result, err := applyRingSoak(t, s, preview, "ring-soak-1")
	if err != nil || result.BusinessDays != 3 || result.PreviousBusinessDays != 1 || result.Revision != 2 ||
		result.Reason != reason || result.Replayed || !result.Audited || result.AppliedAt.IsZero() {
		t.Fatalf("soak result=%+v err=%v", result, err)
	}
	replay, err := applyRingSoak(t, s, preview, "ring-soak-1")
	if err != nil || !replay.Replayed || replay.Revision != 2 || replay.BusinessDays != 3 {
		t.Fatalf("soak replay=%+v err=%v", replay, err)
	}
	other := preview
	other.Reason = reason + " and its docs"
	if _, err := applyRingSoak(t, s, other, "ring-soak-1"); ringPauseCode(err) != OperatorCodeIdempotencyConflict {
		t.Fatalf("reused key with another body err=%v", err)
	}
	// The old preview read revision 1; the ring is at 2 now.
	if _, err := applyRingSoak(t, s, preview, "ring-soak-2"); ringPauseCode(err) != OperatorCodeUpdateRingSoakUnchanged {
		t.Fatalf("old preview after the change err=%v", err)
	}
	ring, err := s.UpdateRingByID("stable")
	if err != nil || ring.SoakBusinessDays != 3 || ring.Revision != 2 || ring.Paused {
		t.Fatalf("stable ring after soak=%+v err=%v", ring, err)
	}
	// A pause previewed before the soak change is stale: the revision moved.
	if _, err := applyRingPause(t, s, pause, "ring-pause-after-soak", "admin:ted"); ringPauseCode(err) != OperatorCodeUpdateRingPreviewStale {
		t.Fatalf("pause previewed before the soak change err=%v", err)
	}

	var events int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM hub_events WHERE kind=? AND detail LIKE ?`,
		HubUpdateRingSoakChanged, "ring=stable revision=2 soak_business_days=3 previous=1 reason="+reason).Scan(&events); err != nil || events != 1 {
		t.Fatalf("soak hub events=%d err=%v", events, err)
	}
	entries, err := s.Audit("", 50)
	if err != nil {
		t.Fatal(err)
	}
	var ok, replays, failed int
	for _, entry := range entries {
		if entry.Action != AuditRingSoak || entry.Subject != "stable" {
			continue
		}
		if entry.OK && strings.Contains(entry.Detail, "idempotency replay") {
			replays++
		} else if entry.OK {
			ok++
			if entry.Reason != reason || !strings.Contains(entry.Detail, "Stable now waits 3 full business days after Canary") {
				t.Fatalf("soak audit row=%+v", entry)
			}
		} else {
			failed++
		}
	}
	if ok != 1 || replays != 1 || failed < 3 {
		t.Fatalf("soak audit rows ok=%d replays=%d failed=%d", ok, replays, failed)
	}
}

// The preview judges the newest finished Canary version under both
// settings, and the Stable create path reads the setting the change wrote.
func TestUpdateRingSoakPreviewNamesTheVersionItUnlocksOrHolds(t *testing.T) {
	s := rolloutStore(t)
	n, finished := eligiblePromotionFixture(t, s)
	now := s.now()

	// Canary finished Monday 12:00 UTC; it is Wednesday 12:00. One day has
	// passed; two have not.
	hold, err := s.previewUpdateRingSoak("stable", 2, "watch the 2026.9 line longer", utcCalendar)
	if err != nil || hold.Candidate == nil {
		t.Fatalf("raise preview=%+v err=%v", hold, err)
	}
	c := hold.Candidate
	if c.Version != "2026.9.2" || c.ArtifactSHA256 != strings.Repeat("a", 64) || !c.CanaryFinishedAt.Equal(finished) ||
		!c.AllowedNow || c.AllowedNew ||
		!c.EarliestNow.Equal(time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)) ||
		!c.EarliestNew.Equal(time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)) ||
		len(c.ReasonsNew) != 1 || !strings.Contains(c.ReasonsNew[0], "2 full business days end at 2026-09-10 00:00 UTC") {
		t.Fatalf("raise candidate=%+v", c)
	}
	if _, err := applyRingSoak(t, s, hold, "ring-soak-raise"); err != nil {
		t.Fatal(err)
	}
	if _, _, decision, err := s.createStableOpenClawDeployment(n, time.UTC); !errors.Is(err, ErrPromoteLocked) || decision.Allowed {
		t.Fatalf("stable create after raising the soak err=%v decision=%+v", err, decision)
	}
	if d := promoteDecision(t, s, n, now); d.Allowed || !d.EarliestAt.Equal(c.EarliestNew) {
		t.Fatalf("gate after raising the soak=%+v", d)
	}

	unlock, err := s.previewUpdateRingSoak("stable", 1, "the 2026.9.2 fix is needed today", utcCalendar)
	if err != nil || unlock.Candidate == nil || unlock.Candidate.AllowedNow || !unlock.Candidate.AllowedNew ||
		len(unlock.Candidate.ReasonsNew) != 0 || unlock.BusinessDays != 2 || unlock.Revision != 2 {
		t.Fatalf("lower preview=%+v err=%v", unlock, err)
	}
	if _, err := applyRingSoak(t, s, unlock, "ring-soak-lower"); err != nil {
		t.Fatal(err)
	}
	if _, _, decision, err := s.createStableOpenClawDeployment(n, time.UTC); err != nil || !decision.Allowed {
		t.Fatalf("stable create after lowering the soak err=%v decision=%s", err, decision.Summary())
	}
}

// With no finished Canary OpenClaw deployment, or no readable calendar, the
// preview names no version.
func TestUpdateRingSoakPreviewWithoutACanaryNamesNoVersion(t *testing.T) {
	s := rolloutStore(t)
	preview, err := s.previewUpdateRingSoak("stable", 2, "longer look", utcCalendar)
	if err != nil || preview.Candidate != nil || !preview.Allowed {
		t.Fatalf("preview without canary=%+v err=%v", preview, err)
	}
	eligiblePromotionFixture(t, s)
	broken := func() (*time.Location, error) { return nil, errors.New("no zoneinfo") }
	preview, err = s.previewUpdateRingSoak("stable", 2, "longer look", broken)
	if err != nil || preview.Candidate != nil || !preview.Allowed {
		t.Fatalf("preview without a calendar=%+v err=%v", preview, err)
	}
}
