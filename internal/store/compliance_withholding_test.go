package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
)

// The job previews carry the dispatch answer: the policy that withholds jobs
// and the rules the device fails.
func TestComplianceWithholdingNamesThePolicyAndTheUnmetRule(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 9, 12, 8, 0, 0, 0, time.UTC)
	s.nowFn = func() time.Time { return now }
	id := governed(t, s, "withheld", withAction(rules(freshnessRule(3600), diskRule(50)), blockJobs(0)), now)
	complianceCheckin(t, s, id, checkinFacts{version: "test", free: 10, total: 100, jobs: true}, now.Add(-3*time.Second))

	hold, err := s.ComplianceWithholding(id)
	if err != nil || hold == nil || hold.PolicyID != "floor-withheld" || hold.PolicyRevision != 1 ||
		len(hold.Unmet) != 1 || hold.Unmet[0].Finding != compliance.FindingDiskLow ||
		hold.Unmet[0].Detail != "10% free, below the 50% minimum" {
		t.Fatalf("hold=%+v err=%v", hold, err)
	}
	preview, err := s.PreviewOperatorDiagnosticNoop(id, OperatorDiagnosticNoopDefaultTimeout)
	if err != nil || len(preview.Blockers) != 0 || preview.NotReportingSince != nil ||
		preview.ComplianceHold == nil || preview.ComplianceHold.PolicyID != "floor-withheld" || len(preview.ComplianceHold.Unmet) != 1 {
		t.Fatalf("withheld preview=%+v err=%v", preview, err)
	}

	complianceCheckin(t, s, id, checkinFacts{version: "test", free: 90, total: 100, jobs: true}, now.Add(-2*time.Second))
	if hold, err := s.ComplianceWithholding(id); err != nil || hold != nil {
		t.Fatalf("complying device hold=%+v err=%v", hold, err)
	}
	if preview, err := s.PreviewOperatorDiagnosticNoop(id, OperatorDiagnosticNoopDefaultTimeout); err != nil || preview.ComplianceHold != nil {
		t.Fatalf("complying preview=%+v err=%v", preview, err)
	}

	complianceCheckin(t, s, id, checkinFacts{version: "test", free: 10, total: 100, jobs: true}, now.Add(-time.Second))
	if err := s.RetireMachine(id, now); err != nil {
		t.Fatal(err)
	}
	if wait, err := s.jobWait(id, now); err != nil || wait.ComplianceHold != nil {
		t.Fatalf("retired device wait=%+v err=%v", wait, err)
	}
}
