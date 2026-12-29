package installstate

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestIntentResolutionUsesRevisionThenMachineScope(t *testing.T) {
	key := Resource{Kind: "package", ID: "example"}
	machine := Intent{ScopeType: "machine", ScopeID: "m", ResourceKind: key.Kind, ResourceID: key.ID, Revision: 4}
	channel := Intent{ScopeType: "channel", ScopeID: "stable", ResourceKind: key.Kind, ResourceID: key.ID, Revision: 4}
	for _, inputs := range [][]Intent{{channel, machine}, {machine, channel}} {
		if got := IndexIntents(inputs).Resolve("m", "stable")[key]; got != machine {
			t.Fatalf("tie selected %+v", got)
		}
	}
	channel.Revision++
	index := IndexIntents([]Intent{machine, channel})
	if got := index.Resolve("m", "stable")[key]; got != channel {
		t.Fatalf("newer channel lost to %+v", got)
	}
	if got := index.Resolve("m", "canary")[key]; got != machine {
		t.Fatalf("unrelated channel selected %+v", got)
	}
}

func TestRowStateUsesOnlyMeasuredAbsenceForRemoval(t *testing.T) {
	intent := Intent{Kind: model.PackageRemovalJobKind, ResourceID: "example"}
	tool := model.CLITool{Name: "example", Present: true}
	for _, tc := range []struct {
		measurement model.ManagedPackage
		want        State
	}{
		{model.ManagedPackage{}, RemovalPending},
		{model.ManagedPackage{PackageID: "example", Error: "unreadable"}, RemovalPending},
		{model.ManagedPackage{PackageID: "example", Present: true}, RemovalPending},
		{model.ManagedPackage{PackageID: "example"}, Removed},
	} {
		if got, present := RowState(intent, tool, true, tc.measurement); got != tc.want || present {
			t.Errorf("%+v: got %s, present %t", tc.measurement, got, present)
		}
	}
}
