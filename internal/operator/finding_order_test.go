package operator

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The device page lists findings the way the dashboard and Attention list
// them: the most severe first; at one severity a finding that affects the
// device's state before a note; otherwise in check order. The order holds
// before the finding limit, so a critical finding is never the one left out.
func TestDeviceFindingsListTheMostSevereFirst(t *testing.T) {
	checkOrder := []state.Finding{
		{Kind: "workload", Code: "events", Severity: 1, Advisory: true, Message: "info one"},
		{Kind: "workload", Code: "events", Subject: "b", Severity: 1, Advisory: true, Message: "info two"},
		{Kind: "workload", Code: "failure", Severity: 3, Message: "critical workload"},
		{Kind: "workload", Code: "stream", Severity: 2, Advisory: true, Message: "warning note"},
		{Kind: "credential", Code: "signin", Severity: 2, Message: "warning sign-in"},
		{Kind: "credential", Code: "logged-out", Severity: 3, Message: "critical sign-in"},
	}
	var result MachineDetailResult
	projectMachineDetailSections(&result, store.Detail{Findings: checkOrder})
	var got []string
	for _, item := range result.Judgement.Findings.Items {
		got = append(got, item.Message.Text)
	}
	want := []string{"critical workload", "critical sign-in", "warning sign-in", "warning note", "info one", "info two"}
	if len(got) != len(want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("findings %q, want %q", got, want)
		}
	}
	if checkOrder[0].Message != "info one" || checkOrder[2].Message != "critical workload" {
		t.Fatal("ordering rewrote the store's findings")
	}

	many := make([]state.Finding, 0, MachineDetailFindingLimit+1)
	for i := 0; i < MachineDetailFindingLimit; i++ {
		many = append(many, state.Finding{Kind: "workload", Code: "events", Subject: string(rune('a' + i%26)), Severity: 1, Advisory: true, Message: "info"})
	}
	many = append(many, state.Finding{Kind: "credential", Code: "logged-out", Severity: 3, Message: "critical last"})
	var limited MachineDetailResult
	projectMachineDetailSections(&limited, store.Detail{Findings: many})
	if items := limited.Judgement.Findings.Items; len(items) == 0 || items[0].Message.Text != "critical last" || !limited.Judgement.Findings.Truncated {
		t.Fatalf("limited findings start %+v truncated=%v", items[:min(len(items), 1)], limited.Judgement.Findings.Truncated)
	}
}
