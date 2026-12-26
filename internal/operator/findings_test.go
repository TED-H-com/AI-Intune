package operator

import (
	"slices"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestFindingsService(t *testing.T) {
	svc, st, id, now := machineActionsFixture(t, "sample-host-1", nil)
	now = now.Add(time.Hour)
	for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	for _, grant := range []MachineActionGrant{{}, {Operate: true}, {Admin: true}, allGrants()} {
		page, err := svc.Findings(FindingQuery{Machine: id}, grant, now)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("findings %+v %v", page, err)
		}
		item := page.Items[0]
		if item.Code != "reachability.unreachable" || slices.Contains(item.ActionKinds, MachineActionDeviceSync) != grant.Operate || slices.Contains(item.ActionKinds, MachineActionRetire) != grant.Admin {
			t.Fatalf("grant %+v returned %+v", grant, item)
		}
	}
	until := now.Add(time.Hour)
	req := store.FindingRequest{ItemIDs: []int64{1}, Decision: "acknowledged", Reason: "review", Until: &until}
	preview, err := svc.PreviewFindings(req)
	if err != nil {
		t.Fatal(err)
	}
	req.PreviewDigest = preview.PreviewDigest
	if _, err := svc.ApplyFindings(req, "review", Actor{AuthSubject: "operator"}); err != nil {
		t.Fatal(err)
	}
	page, err := svc.Findings(FindingQuery{Status: "quiet"}, allGrants(), now)
	if err != nil || len(page.Items) != 1 || page.Items[0].Decision.Actor != "operator" || page.Items[0].DeviceState != "Unreachable" {
		t.Fatalf("quiet %+v %v", page, err)
	}
}
