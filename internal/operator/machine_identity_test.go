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

func TestIdentityAcceptanceTimelineAndCSV(t *testing.T) {
	service, st, id, now := machineActionsFixture(t, "sample-device", enabledCheckin())
	// The first identity is last in preview order, beyond both ordinary audit text limits.
	var hints []string
	for i := range 10 {
		hint := strings.Repeat(string(rune('a'+i)), 240)
		hints = append(hints, hint)
		at := now.Add(time.Duration(i-10) * time.Second)
		if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: at, Identity: model.Identity{MachineIDHint: hint}}, at); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := service.PreviewMachineIdentity(id, MachineIdentityPreviewInput{KeptHint: hints[0]})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.AcceptMachineIdentity(id, "sample-request", MachineIdentityInput{
		KeptHint: hints[0], ConfirmDisplayName: preview.DisplayName, PreviewDigest: preview.PreviewDigest, Reason: "Rebuilt",
	}, Actor{WhoUser: "sample-operator"})
	if err != nil {
		t.Fatal(err)
	}
	timeline := timelineOf(t, service, id, result.DecidedAt.Add(time.Second), 1)
	entries := entriesOfKind(timeline, MachineTimelineOperatorAction)
	if len(entries) != 1 || entries[0].Action == nil || entries[0].Summary != "identity-accept" {
		t.Fatalf("expected one acceptance, got %d operator actions", len(entries))
	}
	entry := entries[0]
	if entry.Action.Detail == nil || !strings.HasSuffix(*entry.Action.Detail, " (1 report, kept)") || !strings.HasSuffix(entry.Detail, "Rebuilt, "+*entry.Action.Detail) {
		t.Fatal("timeline missing acceptance evidence after the reason")
	}
	for _, hint := range hints {
		if !strings.Contains(*entry.Action.Detail, hint) {
			t.Error("audit omitted an identity")
		}
	}
	// A decision recorded without a snapshot still ends at the reason.
	older := *entry.Action
	older.Detail = nil
	if got := machineTimelineActionDetail(older); got != strings.TrimSuffix(entry.Detail, ", "+*entry.Action.Detail) {
		t.Error("older acceptance changed without evidence")
	}
	for _, row := range MachineTimelineCSV(timeline).Rows {
		if row[3] == "identity-accept" && row[4] == entry.Detail {
			return
		}
	}
	t.Fatal("timeline CSV missing acceptance detail")
}
