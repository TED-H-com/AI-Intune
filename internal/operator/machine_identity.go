package operator

import "github.com/TED-H-com/AI-Intune/internal/store"

type MachineIdentityPreviewInput struct {
	KeptHint string `json:"kept_hint,omitempty"`
}

type MachineIdentityInput struct {
	KeptHint           string `json:"kept_hint"`
	ConfirmDisplayName string `json:"confirm_display_name"`
	PreviewDigest      string `json:"preview_digest"`
	Reason             string `json:"reason"`
}

type MachineIdentityPreviewResult = store.OperatorMachineIdentityPreviewResult
type MachineIdentityResult = store.OperatorMachineIdentityResult

func (s *Service) PreviewMachineIdentity(machineID string, input MachineIdentityPreviewInput) (MachineIdentityPreviewResult, error) {
	return s.store.PreviewOperatorMachineIdentity(machineID, input.KeptHint)
}

func (s *Service) AcceptMachineIdentity(machineID, key string, input MachineIdentityInput, actor Actor) (MachineIdentityResult, error) {
	digest := semanticDigestOf(struct {
		MachineID string `json:"machine_id"`
		MachineIdentityInput
	}{machineID, input})
	return s.store.ApplyOperatorMachineIdentity(store.OperatorMachineIdentityRequest{
		MachineID: machineID, KeptHint: input.KeptHint, ConfirmDisplayName: input.ConfirmDisplayName,
		Reason: input.Reason, PreviewDigest: input.PreviewDigest, IdempotencyKey: key, RequestDigest: digest, Audit: auditFromActor(actor),
	})
}
