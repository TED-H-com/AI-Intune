package aipolicy

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	RestoreGrantSchema   = "ai-restore-grant/v1"
	DomainRestoreGrant   = "clawctl-ai-restore/v1\x00"
	RestoreResultSchema  = "ai-restore-result/v2"
	RestoreJobKind       = "ai-file-restore"
	RestoreRuleID        = "ai_file_restore"
	RestoreCommand       = "ai-file-restore"
	MaxRestoreGrantBytes = 8192
	RestoreGrantLifetime = 3 * time.Minute

	RestoreOperationRestore  = "restore"
	RestoreOperationTakeover = "takeover"
	RestoreOperationRecreate = "recreate"
)

var (
	restoreIDPattern      = regexp.MustCompile(`^([0-9a-f]{32}|t[0-9]{1,20})$`)
	restoreVersionPattern = regexp.MustCompile(`^ver:[0-9a-f]{32}$`)
)

func ValidRestoreID(id string) bool {
	return restoreIDPattern.MatchString(id)
}

// RestoreTuple is the ordered approval input pinned by the job spec.
type RestoreTuple struct {
	MachineID     string `json:"machine_id"`
	FileID        FileID `json:"file_id"`
	Operation     string `json:"operation"`
	Precondition  string `json:"precondition"`
	TargetDigest  string `json:"target_digest"`
	IssueRevision int64  `json:"issue_revision"`
	RoleDigest    string `json:"role_digest"`
}

func (t RestoreTuple) Digest() string {
	b, _ := json.Marshal(t)
	return Digest(b)
}

func (t RestoreTuple) Valid() bool {
	switch t.Operation {
	case RestoreOperationRestore, RestoreOperationTakeover, RestoreOperationRecreate:
	default:
		return false
	}
	target, ok := TargetByID(t.FileID)
	return ok && target.Writable() && ValidMachineID(t.MachineID) &&
		(t.Precondition == VersionAbsent || restoreVersionPattern.MatchString(t.Precondition)) &&
		digestPattern.MatchString(t.TargetDigest) && t.IssueRevision > 0 && digestPattern.MatchString(t.RoleDigest)
}

// RestoreGrant is the canonical signed payload. Job identifiers precede
// file_id on the wire, so the tuple cannot be embedded here.
type RestoreGrant struct {
	Schema        string `json:"schema"`
	KeyID         string `json:"key_id"`
	MachineID     string `json:"machine_id"`
	JobID         string `json:"job_id"`
	RestoreID     string `json:"restore_id"`
	FileID        FileID `json:"file_id"`
	Operation     string `json:"operation"`
	Precondition  string `json:"precondition"`
	TargetDigest  string `json:"target_digest"`
	IssueRevision int64  `json:"issue_revision"`
	RoleDigest    string `json:"role_digest"`
	TupleDigest   string `json:"tuple_digest"`
	IssuedAt      string `json:"issued_at"`
	ExpiresAt     string `json:"expires_at"`
}

func (g RestoreGrant) Tuple() RestoreTuple {
	return RestoreTuple{g.MachineID, g.FileID, g.Operation, g.Precondition, g.TargetDigest, g.IssueRevision, g.RoleDigest}
}

func ValidateRestoreGrant(g RestoreGrant) error {
	t := g.Tuple()
	if g.Schema != RestoreGrantSchema || !keyIDPattern.MatchString(g.KeyID) || !t.Valid() ||
		!ValidRestoreID(g.JobID) || !ValidRestoreID(g.RestoreID) || g.TupleDigest != t.Digest() {
		return &Error{Code: CodeGrantInvalid}
	}
	issued, err := time.Parse(timeLayout, g.IssuedAt)
	if err != nil || FormatTime(issued) != g.IssuedAt {
		return &Error{Code: CodeGrantInvalid}
	}
	expires, err := time.Parse(timeLayout, g.ExpiresAt)
	if err != nil || FormatTime(expires) != g.ExpiresAt || !expires.After(issued) || expires.Sub(issued) > RestoreGrantLifetime {
		return &Error{Code: CodeGrantInvalid}
	}
	return nil
}

func SignRestoreGrant(priv ed25519.PrivateKey, g RestoreGrant) ([]byte, error) {
	if err := ValidateRestoreGrant(g); err != nil {
		return nil, err
	}
	if len(priv) != ed25519.PrivateKeySize || g.KeyID != KeyID(priv.Public().(ed25519.PublicKey)) {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	payload, err := json.Marshal(g)
	if err != nil {
		return nil, &Error{Code: CodeGrantInvalid}
	}
	raw, err := json.Marshal(Sign(priv, DomainRestoreGrant, payload))
	if err != nil || len(raw) > MaxRestoreGrantBytes {
		return nil, &Error{Code: CodeGrantInvalid}
	}
	return raw, nil
}

// OpenRestoreGrant authenticates the grant independently of expiry so the
// helper can answer a replay before checking the grant's deadline.
func OpenRestoreGrant(raw []byte, pub ed25519.PublicKey) (RestoreGrant, error) {
	var s Signed
	if len(raw) > MaxRestoreGrantBytes || decodeStrict(raw, &s) != nil ||
		strings.ContainsAny(s.Payload, "\r\n") || strings.ContainsAny(s.Signature, "\r\n") {
		return RestoreGrant{}, &Error{Code: CodeGrantInvalid}
	}
	payload, err := strictBase64.DecodeString(s.Payload)
	var g RestoreGrant
	if err != nil || decodeStrict(payload, &g) != nil {
		return RestoreGrant{}, &Error{Code: CodeGrantInvalid}
	}
	canonical, err := json.Marshal(g)
	if err != nil || !bytes.Equal(canonical, payload) || ValidateRestoreGrant(g) != nil ||
		g.KeyID != KeyID(pub) || verifySignature(pub, DomainRestoreGrant, payload, s.Signature) != nil {
		return RestoreGrant{}, &Error{Code: CodeGrantInvalid}
	}
	return g, nil
}

func RestoreGrantExpired(g RestoreGrant, now time.Time) bool {
	expires, _ := time.Parse(timeLayout, g.ExpiresAt)
	return !now.Before(expires)
}

type RestoreJobSpec struct {
	Kind        string `json:"kind"`
	RestoreID   string `json:"restore_id"`
	FileID      FileID `json:"file_id"`
	TupleDigest string `json:"tuple_digest"`
}

func MarshalRestoreJobSpec(s RestoreJobSpec) ([]byte, error) {
	target, ok := TargetByID(s.FileID)
	if s.Kind != RestoreJobKind || !ValidRestoreID(s.RestoreID) ||
		!ok || !target.Writable() || !digestPattern.MatchString(s.TupleDigest) {
		return nil, &Error{Code: CodeGrantInvalid}
	}
	return json.Marshal(s)
}

func ParseRestoreJobSpec(raw []byte) (RestoreJobSpec, error) {
	var s RestoreJobSpec
	if decodeStrict(raw, &s) != nil {
		return RestoreJobSpec{}, &Error{Code: CodeGrantInvalid}
	}
	canonical, err := MarshalRestoreJobSpec(s)
	if err != nil || !bytes.Equal(canonical, raw) {
		return RestoreJobSpec{}, &Error{Code: CodeGrantInvalid}
	}
	return s, nil
}

type RestoreResult struct {
	Schema       string `json:"schema"`
	JobID        string `json:"job_id"`
	Outcome      string `json:"outcome"`
	VersionAfter string `json:"version_after"`
}

func ValidateRestoreResult(r RestoreResult) error {
	if r.Schema != RestoreResultSchema || !ValidRestoreID(r.JobID) ||
		!slices.Contains(RestoreOutcomes(), r.Outcome) {
		return &Error{Code: CodeGrantInvalid}
	}
	if RestorePassed(r.Outcome) {
		if !restoreVersionPattern.MatchString(r.VersionAfter) {
			return &Error{Code: CodeGrantInvalid}
		}
	} else if r.VersionAfter != "" {
		return &Error{Code: CodeGrantInvalid}
	}
	return nil
}

var (
	RestoreTerminalOutcomes = []string{
		"alias", "assignment_changed", "concurrent_change", "monitor_only", "no_role",
		"not_needed", "not_regular", "parse_failed", "precondition_changed", "restored",
		"symlink", "target_changed", "too_large", "unreadable", "unsafe_permissions", "write_failed",
	}
	RestoreTransientOutcomes = []string{string(CodeGrantExpired), string(CodeGrantInvalid)}
	RestoreAgentOutcomes     = []string{"grant_unavailable", "helper_not_installed", "helper_timeout"}
)

func RestoreOutcomes() []string {
	all := slices.Concat(RestoreTerminalOutcomes, RestoreTransientOutcomes, RestoreAgentOutcomes)
	slices.Sort(all)
	return all
}

func RestorePassed(outcome string) bool {
	return outcome == "restored" || outcome == "not_needed"
}
