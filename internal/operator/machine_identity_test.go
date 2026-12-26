package operator

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestIdentityActionRequiresConflictAndAdmin(t *testing.T) {
	service, st, id, now := machineActionsFixture(t, "sample-host-1", enabledCheckin())
	const kind MachineActionKind = "identity_accept"
	absentIn(t, catalogueOf(t, service, id, now, allGrants()), kind)
	for i, h := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"} {
		at := now.Add(time.Duration(i-2) * time.Second)
		if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: at, Identity: model.Identity{MachineIDHint: h}}, at); err != nil {
			t.Fatal(err)
		}
	}
	absentIn(t, catalogueOf(t, service, id, now, MachineActionGrant{Operate: true}), kind)
	a := actionIn(t, catalogueOf(t, service, id, now, allGrants()), kind)
	if !a.Available || a.Capability != MachineActionCapabilityAdmin || a.Method != "PUT" || a.Confirm != MachineActionConfirmDisplayName || a.Path != "/v1/operator/machines/{id}/identity" || a.PreviewPath != a.Path+"-preview" {
		t.Fatal("identity action has incorrect permissions or target")
	}
	if err := st.RetireMachine(id, now); err != nil {
		t.Fatal(err)
	}
	absentIn(t, catalogueOf(t, service, id, now, allGrants()), kind)
}

func TestIdentityAcceptanceDisclosure(t *testing.T) {
	d := disclosureAt(t, store.DefaultRetention())
	hints := categoryOf(t, d, DataCategoryIdentity)
	decisions := categoryOf(t, d, DataCategoryRegistry)
	if !slices.Contains(hints.Tables, "machine_identity_reappearances") || hints.Source != DataSourceMachine ||
		!slices.Contains(decisions.Tables, "machine_identity_decisions") || decisions.Source != DataSourceOperator ||
		!strings.Contains(decisions.FreeText, "identity") {
		t.Fatal("disclosure must identify operator decisions and their free-text reasons separately from machine reports")
	}
	if hints.Retention.Kind != DataRetentionKept || hints.Retention != decisions.Retention {
		t.Fatal("identity evidence must remain with the registration")
	}
}
