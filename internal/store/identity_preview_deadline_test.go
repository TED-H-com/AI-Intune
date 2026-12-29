package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
)

// The identity preview says whether the device will show as Unreachable after
// acceptance. It uses the same deadline as the device's verdict: a device on a
// 600 s check-in that reported five minutes ago is still current.
func TestIdentityPreviewHoldsTheDeviceToItsOwnCheckinInterval(t *testing.T) {
	s, id, now := identityFixture(t)
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	checkinWithSettings(t, s, id, slow.Digest, now.Add(-5*time.Minute))
	p, err := s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || p.UnreachableAfter {
		t.Fatalf("600 s device that reported 5 minutes ago: unreachable_after=%t, %v", p.UnreachableAfter, err)
	}
	// 600 s plus a grace that covers its 120 s of jitter: 13m06s.
	s.nowFn = func() time.Time { return now.Add(8*time.Minute + 6*time.Second) }
	p, err = s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || p.UnreachableAfter {
		t.Fatalf("600 s device quiet for 13m06s: unreachable_after=%t, %v", p.UnreachableAfter, err)
	}
	s.nowFn = func() time.Time { return now.Add(8*time.Minute + 7*time.Second) }
	p, err = s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || !p.UnreachableAfter {
		t.Fatalf("600 s device quiet for 13m07s: unreachable_after=%t, %v", p.UnreachableAfter, err)
	}
}

// A check-in missed only while the Hub was down does not make the preview
// promise Unreachable.
func TestIdentityPreviewDoesNotCountTheHubsStopAgainstTheDevice(t *testing.T) {
	s, id, now := identityFixture(t)
	checkinWithSettings(t, s, id, settingpolicy.MustDigest(settingpolicy.Defaults()), now.Add(-21*time.Minute))
	if err := s.RecordHubStart(now.Add(-time.Minute), now.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	p, err := s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || p.UnreachableAfter {
		t.Fatalf("device whose check-in fell due while the Hub was down: unreachable_after=%t, %v", p.UnreachableAfter, err)
	}
	s.nowFn = func() time.Time { return now.Add(3 * time.Minute) }
	p, err = s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || !p.UnreachableAfter {
		t.Fatalf("device still quiet a full interval after the Hub restarted: unreachable_after=%t, %v", p.UnreachableAfter, err)
	}
}
