package aipolicy

import "errors"

type Code string

const (
	CodeRoleInvalid      Code = "role_invalid"
	CodeBundleInvalid    Code = "bundle_invalid"
	CodeSignatureInvalid Code = "signature_invalid"
	CodeKeyMismatch      Code = "key_mismatch"
	CodeMachineMismatch  Code = "machine_mismatch"
	CodeRevisionRollback Code = "revision_rollback"
	CodeNotYetValid      Code = "not_yet_valid"
	CodeExpired          Code = "expired"
	CodeGrantInvalid     Code = "grant_invalid"
	CodeGrantExpired     Code = "grant_expired"
)

// Error identifies a failure by code and, for document errors, field path.
// Neither field includes data from the document.
type Error struct {
	Code Code
	Path string
}

func (e *Error) Error() string {
	if e.Path == "" {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Path
}

func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
