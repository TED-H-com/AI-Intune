package model

// AgentCredentialRotationCapability is the check-in capability an Agent
// advertises when it can exchange its machine credential on request.
const AgentCredentialRotationCapability = "credential_rotation_v1"

// AgentCredentialRequest is the body of POST /v1/agent/credential. The Agent
// sends it with its current credential as the bearer, only after a check-in
// response set CredentialRotationRequested.
type AgentCredentialRequest struct {
	SchemaVersion int `json:"schema_version"`
}

// AgentCredentialResponse carries the new machine credential exactly once.
// The Hub keeps only its hash. The previous credential keeps working until
// the Agent authenticates with this one, then for a short overlap.
type AgentCredentialResponse struct {
	SchemaVersion int    `json:"schema_version"`
	MachineID     string `json:"machine_id"`
	AgentToken    string `json:"agent_token"`
}

// ErrCredentialRotationNotRequested is the machine-plane error code when an
// Agent asks for a new credential that no operator requested, or presents a
// credential that is not its current one.
const ErrCredentialRotationNotRequested = "CREDENTIAL_ROTATION_NOT_REQUESTED"
