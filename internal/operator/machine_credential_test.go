package operator

import (
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func credentialActor() Actor {
	return Actor{SourceKind: SourceKindOperatorAPI, AuthSubject: "credential-test"}
}

func checkInWithRotation(t *testing.T, st *store.Store, machineID string, at time.Time, supports bool) {
	t.Helper()
	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: at,
		AgentVersion: "v-test", AgentStartedAt: at.Add(-time.Hour), AgentSeq: at.Unix(),
		JobsEnabled: enabledCheckin(), CredentialRotationV1: supports,
	}, at); err != nil {
		t.Fatal(err)
	}
}

func rotateThroughService(t *testing.T, service *Service, machineID, key string) AgentCredentialResult {
	t.Helper()
	preview, err := service.PreviewAgentCredentialRotation(machineID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.RotateAgentCredential(AgentCredentialRequest{
		MachineID: machineID, PreviewDigest: preview.PreviewDigest,
		Reason: "scheduled rotation", IdempotencyKey: key, Actor: credentialActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestTheCatalogueOffersBothCredentialActionsOnAnEnrolledMachine(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "credential-active", enabledCheckin())
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	rotate := actionIn(t, catalogue, MachineActionRotateCredential)
	revoke := actionIn(t, catalogue, MachineActionRevokeCredential)
	if !rotate.Available || rotate.Confirm != MachineActionConfirmNone ||
		rotate.Path != "/v1/operator/machines/{id}/credential-rotations" {
		t.Fatalf("rotate=%+v", rotate)
	}
	if !revoke.Available || revoke.Confirm != MachineActionConfirmDisplayName ||
		revoke.Path != "/v1/operator/machines/{id}/credential-revocations" {
		t.Fatalf("revoke=%+v", revoke)
	}
	operateOnly := catalogueOf(t, service, machineID, now, MachineActionGrant{Operate: true})
	absentIn(t, operateOnly, MachineActionRotateCredential)
	absentIn(t, operateOnly, MachineActionRevokeCredential)
}

func TestAWaitingRotationSaysWhetherTheAgentCanTakeIt(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "credential-waiting", enabledCheckin())
	result := rotateThroughService(t, service, machineID, "rotate-old-agent")
	if result.State != store.AgentCredentialRotationWaitingAgent {
		t.Fatalf("an Agent that never said it can rotate: state=%q", result.State)
	}
	rotate := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionRotateCredential)
	if rotate.Available || rotate.Blocker != MachineActionBlockerCredentialRotationNeedsAgent ||
		rotate.NextStep != "Update the Agent on this device." {
		t.Fatalf("rotate=%+v", rotate)
	}

	checkInWithRotation(t, st, machineID, now.Add(time.Second), true)
	rotate = actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionRotateCredential)
	if rotate.Available || rotate.Blocker != MachineActionBlockerCredentialRotationPending ||
		rotate.Situation != "A credential rotation is waiting for the Agent's next check-in." {
		t.Fatalf("rotate=%+v", rotate)
	}
	if revoke := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionRevokeCredential); !revoke.Available {
		t.Fatalf("revoking must stay possible while a rotation waits: %+v", revoke)
	}
}

func TestARevokedCredentialLeavesNothingToRotateOrRevoke(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "credential-revoked", enabledCheckin())
	preview, err := service.PreviewAgentCredentialRevocation(machineID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.RevokeAgentCredential(AgentCredentialRequest{
		MachineID: machineID, ConfirmDisplayName: "credential-revoked", PreviewDigest: preview.PreviewDigest,
		Reason: "lost laptop", IdempotencyKey: "revoke-1", Actor: credentialActor(),
	})
	if err != nil || result.State != store.AgentCredentialRevoked {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	for _, kind := range []MachineActionKind{MachineActionRotateCredential, MachineActionRevokeCredential} {
		action := actionIn(t, catalogue, kind)
		if action.Available || action.Blocker != MachineActionBlockerCredentialUnavailable ||
			action.NextStep != "Enroll the device with a new enrollment ticket." ||
			len(action.Situation) < len("This device's Agent credential was revoked at ") {
			t.Fatalf("%s=%+v", kind, action)
		}
	}
	status, err := service.AgentCredential(machineID)
	if err != nil || status.State != store.AgentCredentialRevoked || status.RevokedAt == nil {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestARetiredMachineCanHaveItsCredentialRevokedButNotRotated(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "credential-retired", enabledCheckin())
	if err := st.RetireMachine(machineID, now); err != nil {
		t.Fatal(err)
	}
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	if rotate := actionIn(t, catalogue, MachineActionRotateCredential); rotate.Available ||
		rotate.Blocker != MachineActionBlockerRetired {
		t.Fatalf("rotate=%+v", rotate)
	}
	if revoke := actionIn(t, catalogue, MachineActionRevokeCredential); !revoke.Available {
		t.Fatalf("revoke=%+v", revoke)
	}
}

func TestAgentCredentialRefusedBeforeTheStoreReadsTheMachineIsStillAudited(t *testing.T) {
	service, st, machineID, _ := machineActionsFixture(t, "credential-audit", enabledCheckin())
	_, err := service.RotateAgentCredential(AgentCredentialRequest{
		MachineID: machineID, PreviewDigest: "sha256:x", Reason: "no key", Actor: credentialActor(),
	})
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeIdempotencyKeyRequired {
		t.Fatalf("err=%v", err)
	}
	if status, code, _ := HTTPError(err); status != 400 || code != store.OperatorCodeIdempotencyKeyRequired {
		t.Fatalf("status=%d code=%s", status, code)
	}
	entries, err := st.Audit(machineID, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		if entry.Action == store.AuditAgentCredentialRotate && !entry.OK && entry.Subject == "credential-audit" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no failed rotation audit row in %+v", entries)
	}
}

func TestAgentCredentialRefusalsMapToTheirStatus(t *testing.T) {
	for code, want := range map[string]int{
		store.OperatorCodeAgentCredentialUnavailable:          409,
		store.OperatorCodeAgentCredentialRotationPending:      409,
		store.OperatorCodeAgentCredentialConfirmationMismatch: 428,
		store.OperatorCodeMachineRetired:                      409,
	} {
		if status, _, _ := HTTPError(&store.OperatorRequestError{Code: code, Detail: "x"}); status != want {
			t.Errorf("%s status=%d want=%d", code, status, want)
		}
	}
}

// On a monitor-only device the Agent keeps reporting but takes no work from
// the Hub, so rotation waits for Managed while revocation stays available.
func TestAMonitorOnlyDeviceCanHaveItsCredentialRevokedButNotRotated(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "credential-monitor-only", enabledCheckin())
	if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`,
		machineID); err != nil {
		t.Fatal(err)
	}
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	rotate := actionIn(t, catalogue, MachineActionRotateCredential)
	if rotate.Available || rotate.Blocker != MachineActionBlocker("machine_monitor_only") ||
		rotate.Situation != "This device is monitor only." ||
		rotate.NextStep != "Change its machine profile to Managed." {
		t.Fatalf("rotate=%+v", rotate)
	}
	if revoke := actionIn(t, catalogue, MachineActionRevokeCredential); !revoke.Available {
		t.Fatalf("revoke=%+v", revoke)
	}
}
