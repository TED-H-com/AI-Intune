package operator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Agent credential rotation and revocation as machine actions.
//
// Both actions live in the shared catalogue, so the console, the CLI and the
// operator API list them from one place. Their availability comes from the
// same store previews that guard the writes, never from a second copy of the
// rules.

const (
	MachineActionRotateCredential MachineActionKind = "rotate_credential"
	MachineActionRevokeCredential MachineActionKind = "revoke_credential"
)

const (
	// MachineActionBlockerCredentialUnavailable: no credential works for the
	// machine (revoked, or never enrolled).
	MachineActionBlockerCredentialUnavailable MachineActionBlocker = "credential_unavailable"
	// MachineActionBlockerCredentialRotationPending: a rotation waits for the
	// Agent's next check-in.
	MachineActionBlockerCredentialRotationPending MachineActionBlocker = "credential_rotation_pending"
	// MachineActionBlockerCredentialRotationNeedsAgent: a rotation waits, and
	// the latest check-in came from an Agent that cannot rotate.
	MachineActionBlockerCredentialRotationNeedsAgent MachineActionBlocker = "credential_rotation_needs_agent_update"
	// MachineActionBlockerMonitorOnly: the device is monitor only, so its
	// Agent takes no work from the Hub. Rotation needs the Agent to act;
	// revocation does not, so only rotation is blocked.
	MachineActionBlockerMonitorOnly MachineActionBlocker = "machine_monitor_only"
)

func init() {
	machineActionOrder[MachineActionRotateCredential] = 11
	machineActionOrder[MachineActionRevokeCredential] = 12
	machineActionShapes[MachineActionRotateCredential] = machineActionShape{
		label:       "Rotate Agent credential",
		effect:      "The Agent gets a new credential at its next check-in and the current one stops working shortly after. The device keeps reporting.",
		capability:  MachineActionCapabilityAdmin,
		surface:     MachineActionSurfaceOperatorAPI,
		method:      "POST",
		path:        "/v1/operator/machines/{id}/credential-rotations",
		previewPath: "/v1/operator/machines/{id}/credential-rotation-preview",
		confirm:     MachineActionConfirmNone,
	}
	machineActionShapes[MachineActionRevokeCredential] = machineActionShape{
		label:       "Revoke Agent credential",
		effect:      "The Agent is refused from now on. The registry entry and its history stay; enrolling with a new ticket manages the device again.",
		capability:  MachineActionCapabilityAdmin,
		surface:     MachineActionSurfaceOperatorAPI,
		method:      "POST",
		path:        "/v1/operator/machines/{id}/credential-revocations",
		previewPath: "/v1/operator/machines/{id}/credential-revocation-preview",
		confirm:     MachineActionConfirmDisplayName,
	}
}

// credentialActionBlockerNextStep is the next step for the credential
// blockers. Other blockers return "".
func credentialActionBlockerNextStep(blocker MachineActionBlocker) string {
	switch blocker {
	case MachineActionBlockerCredentialUnavailable:
		return "Enroll the device with a new enrollment ticket."
	case MachineActionBlockerCredentialRotationPending:
		return "Wait for the Agent's next check-in."
	case MachineActionBlockerCredentialRotationNeedsAgent:
		return "Update the Agent on this device."
	case MachineActionBlockerMonitorOnly:
		return "Change its machine profile to Managed."
	default:
		return ""
	}
}

// credentialActionVerdicts adds both credential actions to out, from the
// previews that guard their writes.
func (s *Service) credentialActionVerdicts(req MachineActionsRequest, out map[MachineActionKind]machineActionVerdict) error {
	machineID := req.Detail.Item.MachineID
	status, err := s.store.AgentCredentialStatus(machineID)
	if err != nil {
		return fmt.Errorf("operator: machine action credential status: %w", err)
	}
	verdict := func(err error) (machineActionVerdict, error) {
		if err == nil {
			return machineActionVerdict{}, nil
		}
		var rejection *store.OperatorRequestError
		if !errors.As(err, &rejection) {
			return machineActionVerdict{}, err
		}
		switch rejection.Code {
		case store.OperatorCodeMachineRetired:
			return machineActionVerdict{
				blocker: MachineActionBlockerRetired, situation: machineRetiredSituation(req.Lifecycle),
			}, nil
		case store.OperatorCodeAgentCredentialUnavailable:
			situation := "This device has no working Agent credential."
			if status.RevokedAt != nil {
				situation = "This device's Agent credential was revoked at " +
					status.RevokedAt.Local().Format("2006-01-02 15:04") + "."
			}
			return machineActionVerdict{blocker: MachineActionBlockerCredentialUnavailable, situation: situation}, nil
		case store.OperatorCodeMachineMonitorOnly:
			return machineActionVerdict{
				blocker: MachineActionBlockerMonitorOnly, situation: "This device is monitor only.",
			}, nil
		case store.OperatorCodeAgentCredentialRotationPending:
			if status.State == store.AgentCredentialRotationWaitingAgent {
				return machineActionVerdict{
					blocker:   MachineActionBlockerCredentialRotationNeedsAgent,
					situation: "A credential rotation is waiting for an Agent that can rotate its credential.",
				}, nil
			}
			return machineActionVerdict{
				blocker:   MachineActionBlockerCredentialRotationPending,
				situation: "A credential rotation is waiting for the Agent's next check-in.",
			}, nil
		}
		return machineActionVerdict{}, fmt.Errorf("operator: unrecognized credential refusal %q", rejection.Code)
	}
	if req.wants(MachineActionRotateCredential) {
		_, rotateErr := s.store.PreviewAgentCredentialRotation(machineID)
		if out[MachineActionRotateCredential], err = verdict(rotateErr); err != nil {
			return fmt.Errorf("operator: machine action credential rotation preview: %w", err)
		}
	}
	if req.wants(MachineActionRevokeCredential) {
		_, revokeErr := s.store.PreviewAgentCredentialRevocation(machineID)
		if out[MachineActionRevokeCredential], err = verdict(revokeErr); err != nil {
			return fmt.Errorf("operator: machine action credential revocation preview: %w", err)
		}
	}
	return nil
}

// AgentCredentialStatus is one machine's credential as every surface shows
// it. It never carries a credential or a hash.
type AgentCredentialStatus = store.AgentCredentialStatus

// AgentCredentialPreview is what the operator confirms.
type AgentCredentialPreview = store.OperatorAgentCredentialPreview

// AgentCredentialResult is the receipt of a rotation request or revocation.
type AgentCredentialResult = store.OperatorAgentCredentialResult

// AgentCredentialRequest is one rotation or revocation. Revocation also needs
// ConfirmDisplayName.
type AgentCredentialRequest struct {
	MachineID          string
	ConfirmDisplayName string
	PreviewDigest      string
	Reason             string
	IdempotencyKey     string
	Actor              Actor
}

// AgentCredential reads one machine's credential status. A missing machine
// is MACHINE_NOT_FOUND.
func (s *Service) AgentCredential(machineID string) (AgentCredentialStatus, error) {
	status, err := s.store.AgentCredentialStatus(machineID)
	if errors.Is(err, store.ErrNotFound) {
		return AgentCredentialStatus{}, &store.OperatorRequestError{
			Code: store.OperatorCodeMachineNotFound, Detail: "Machine not found.",
		}
	}
	return status, err
}

func (s *Service) PreviewAgentCredentialRotation(machineID string) (AgentCredentialPreview, error) {
	return s.store.PreviewAgentCredentialRotation(machineID)
}

func (s *Service) PreviewAgentCredentialRevocation(machineID string) (AgentCredentialPreview, error) {
	return s.store.PreviewAgentCredentialRevocation(machineID)
}

// RotateAgentCredential asks the machine's Agent to rotate its credential.
func (s *Service) RotateAgentCredential(req AgentCredentialRequest) (AgentCredentialResult, error) {
	return s.applyAgentCredential(req, AgentCredentialActionRotate)
}

// RevokeAgentCredential stops every credential of the machine now.
func (s *Service) RevokeAgentCredential(req AgentCredentialRequest) (AgentCredentialResult, error) {
	return s.applyAgentCredential(req, AgentCredentialActionRevoke)
}

// Agent credential actions as they appear in request digests and receipts.
const (
	AgentCredentialActionRotate = "rotate"
	AgentCredentialActionRevoke = "revoke"
)

func (s *Service) applyAgentCredential(req AgentCredentialRequest, action string) (AgentCredentialResult, error) {
	digest := AgentCredentialSemanticDigest(action, req)
	audit := auditFromActor(req.Actor)
	apply := s.store.ApplyAgentCredentialRotation
	entry := auditFromActor(req.Actor)
	entry.Action = store.AuditAgentCredentialRotate
	if action == AgentCredentialActionRevoke {
		apply = s.store.ApplyAgentCredentialRevocation
		entry.Action = store.AuditAgentCredentialRevoke
	}
	result, err := apply(store.OperatorAgentCredentialRequest{
		MachineID: req.MachineID, ConfirmDisplayName: req.ConfirmDisplayName,
		PreviewDigest: req.PreviewDigest, Reason: req.Reason,
		IdempotencyKey: req.IdempotencyKey, RequestDigest: digest, Audit: audit,
	})
	alreadyAudited := result.Audited
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		alreadyAudited = rejection.Audited
	}
	if alreadyAudited {
		return result, err
	}
	// The store audits everything it decided inside its transaction. What is
	// left is a request it refused before reading the machine.
	entry.MachineID, entry.Subject, entry.Reason = req.MachineID, req.MachineID, req.Reason
	entry.IdempotencyKey, entry.RequestDigest, entry.OK = req.IdempotencyKey, digest, err == nil
	if machine, readErr := s.store.GetMachine(req.MachineID); readErr == nil && machine.DisplayName != "" {
		entry.Subject = machine.DisplayName
	}
	if err != nil {
		entry.Detail = err.Error()
	}
	if auditErr := s.store.RecordAudit(entry); auditErr != nil {
		log.Printf("operator agent credential %s audit write failed machine=%s: %v", action, req.MachineID, auditErr)
	}
	return result, err
}

// AgentCredentialSemanticDigest gives every adapter the same body-conflict
// semantics for one Idempotency-Key.
func AgentCredentialSemanticDigest(action string, req AgentCredentialRequest) string {
	body := struct {
		Action             string `json:"action"`
		MachineID          string `json:"machine_id"`
		ConfirmDisplayName string `json:"confirm_display_name"`
		PreviewDigest      string `json:"preview_digest"`
		Reason             string `json:"reason"`
	}{action, req.MachineID, req.ConfirmDisplayName, req.PreviewDigest, req.Reason}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
