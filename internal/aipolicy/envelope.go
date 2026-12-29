package aipolicy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"regexp"
	"time"
)

const (
	EnvelopeSchema   = "ai-assignment/v1"
	BundleSchema     = "ai-policy-bundle/v1"
	DomainAssignment = "clawctl-ai-assignment/v1\x00"
	MaxBundleBytes   = 64 << 10
	MaxPrivateKeyPEM = 4 << 10
	MaxValidity      = 7 * 24 * time.Hour
	ClockSkew        = 10 * time.Minute
)

func KeyID(pub ed25519.PublicKey) string {
	hash := sha256.Sum256(pub)
	return "aip1-" + hex.EncodeToString(hash[:8])
}

func FormatPublicKey(pub ed25519.PublicKey) string {
	return "ed25519:" + base64.RawURLEncoding.EncodeToString(pub)
}

func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	const prefix = "ed25519:"
	if len(s) != len(prefix)+base64.RawURLEncoding.EncodedLen(ed25519.PublicKeySize) || s[:len(prefix)] != prefix {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	pub, err := base64.RawURLEncoding.Strict().DecodeString(s[len(prefix):])
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	return ed25519.PublicKey(pub), nil
}

func MarshalPrivateKeyPEM(priv ed25519.PrivateKey) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func ParsePrivateKeyPEM(b []byte) (ed25519.PrivateKey, error) {
	if len(b) > MaxPrivateKeyPEM {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	b = bytes.TrimSpace(b)
	// pem.Decode can skip a malformed block or leading text.
	if !bytes.HasPrefix(b, []byte("-----BEGIN PRIVATE KEY-----")) || bytes.Count(b, []byte("-----BEGIN ")) != 1 {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" || len(rest) != 0 {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	priv, ok := key.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, &Error{Code: CodeKeyMismatch}
	}
	return priv, nil
}

type Signed struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

func Sign(priv ed25519.PrivateKey, domain string, payload []byte) Signed {
	sig := ed25519.Sign(priv, append([]byte(domain), payload...))
	return Signed{
		Payload:   base64.StdEncoding.EncodeToString(payload),
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
}

var strictBase64 = base64.StdEncoding.Strict()

// Verify authenticates the payload with its domain prefix.
func Verify(pub ed25519.PublicKey, domain string, s Signed) ([]byte, error) {
	payload, err := strictBase64.DecodeString(s.Payload)
	if err != nil {
		return nil, bundleError("")
	}
	if err := verifySignature(pub, domain, payload, s.Signature); err != nil {
		return nil, err
	}
	return payload, nil
}

func verifySignature(pub ed25519.PublicKey, domain string, payload []byte, signature string) error {
	sig, err := strictBase64.DecodeString(signature)
	if err != nil {
		return bundleError("")
	}
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize ||
		!ed25519.Verify(pub, append([]byte(domain), payload...), sig) {
		return &Error{Code: CodeSignatureInvalid}
	}
	return nil
}

type Envelope struct {
	Schema             string  `json:"schema"`
	KeyID              string  `json:"key_id"`
	MachineID          string  `json:"machine_id"`
	IssueRevision      int64   `json:"issue_revision"`
	Execution          string  `json:"execution"`
	Role               *string `json:"role"`
	RoleRevision       int64   `json:"role_revision"`
	RoleDigest         string  `json:"role_digest"`
	Scope              string  `json:"scope"`
	ScopeID            string  `json:"scope_id"`
	AssignmentRevision int64   `json:"assignment_revision"`
	IssuedAt           string  `json:"issued_at"`
	ExpiresAt          string  `json:"expires_at"`
}

const (
	ExecutionManaged     = "managed"
	ExecutionMonitorOnly = "monitor_only"
	timeLayout           = "2006-01-02T15:04:05Z"
)

var (
	keyIDPattern     = regexp.MustCompile(`^aip1-[0-9a-f]{16}$`)
	machineIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	digestPattern    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

func FormatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

func bundleError(path string) error {
	return &Error{Code: CodeBundleInvalid, Path: path}
}

// ValidateEnvelope checks the signed fields independently of the receiving machine.
func ValidateEnvelope(e Envelope) error {
	switch {
	case e.Schema != EnvelopeSchema:
		return bundleError("schema")
	case !keyIDPattern.MatchString(e.KeyID):
		return bundleError("key_id")
	case !machineIDPattern.MatchString(e.MachineID):
		return bundleError("machine_id")
	case e.IssueRevision < 1:
		return bundleError("issue_revision")
	case e.Execution != ExecutionManaged && e.Execution != ExecutionMonitorOnly:
		return bundleError("execution")
	}
	if e.Role == nil {
		if e.RoleRevision != 0 {
			return bundleError("role_revision")
		}
		if e.RoleDigest != "" {
			return bundleError("role_digest")
		}
	} else {
		if !validName(*e.Role) {
			return bundleError("role")
		}
		if e.RoleRevision < 1 {
			return bundleError("role_revision")
		}
		if !digestPattern.MatchString(e.RoleDigest) {
			return bundleError("role_digest")
		}
	}
	switch e.Scope {
	case "":
		if e.ScopeID != "" {
			return bundleError("scope_id")
		}
		if e.AssignmentRevision != 0 {
			return bundleError("assignment_revision")
		}
		if e.Role != nil {
			return bundleError("role")
		}
	case "machine":
		if e.ScopeID != e.MachineID {
			return bundleError("scope_id")
		}
	case "channel":
		if !validName(e.ScopeID) {
			return bundleError("scope_id")
		}
	default:
		return bundleError("scope")
	}
	if e.Scope != "" && e.AssignmentRevision < 1 {
		return bundleError("assignment_revision")
	}
	issued, err := time.Parse(timeLayout, e.IssuedAt)
	if err != nil || FormatTime(issued) != e.IssuedAt {
		return bundleError("issued_at")
	}
	expires, err := time.Parse(timeLayout, e.ExpiresAt)
	if err != nil || FormatTime(expires) != e.ExpiresAt || !expires.After(issued) || expires.Sub(issued) > MaxValidity {
		return bundleError("expires_at")
	}
	return nil
}

func IssueEnvelope(priv ed25519.PrivateKey, e Envelope) (payload []byte, s Signed, digest string, err error) {
	if err := ValidateEnvelope(e); err != nil {
		return nil, Signed{}, "", err
	}
	payload, err = json.Marshal(e)
	if err != nil {
		return nil, Signed{}, "", bundleError("")
	}
	if len(priv) != ed25519.PrivateKeySize || e.KeyID != KeyID(priv.Public().(ed25519.PublicKey)) {
		return nil, Signed{}, "", &Error{Code: CodeKeyMismatch}
	}
	return payload, Sign(priv, DomainAssignment, payload), EnvelopeDigest(payload), nil
}

func EnvelopeDigest(payload []byte) string {
	return Digest(payload)
}

type Bundle struct {
	Schema   string `json:"schema"`
	Envelope Signed `json:"envelope"`
	Role     string `json:"role"`
}

func MarshalBundle(s Signed, role []byte) ([]byte, error) {
	b, err := json.Marshal(Bundle{
		Schema:   BundleSchema,
		Envelope: s,
		Role:     base64.StdEncoding.EncodeToString(role),
	})
	if err != nil || len(b) > MaxBundleBytes {
		return nil, bundleError("")
	}
	return b, nil
}

type Verified struct {
	Envelope  Envelope
	Payload   []byte
	Digest    string
	Role      *Role
	RoleBytes []byte
	Raw       []byte
}

// OpenBundle authenticates the envelope. CheckBundle binds the role bytes
// to it after checking the recipient, watermark and time of issue.
func OpenBundle(b []byte, pub ed25519.PublicKey) (Verified, error) {
	// Even a revocation carries a string. A missing or null role is not
	// the empty base64 encoding.
	var bundle struct {
		Bundle
		Role *string `json:"role"`
	}
	if len(b) > MaxBundleBytes || decodeStrict(b, &bundle) != nil || bundle.Schema != BundleSchema || bundle.Role == nil {
		return Verified{}, bundleError("")
	}
	payload, err := strictBase64.DecodeString(bundle.Envelope.Payload)
	if err != nil {
		return Verified{}, bundleError("")
	}
	var role []byte
	if *bundle.Role != "" {
		role, err = strictBase64.DecodeString(*bundle.Role)
		if err != nil {
			return Verified{}, bundleError("")
		}
	}
	var e Envelope
	if decodeStrict(payload, &e) != nil {
		return Verified{}, bundleError("")
	}
	if err := ValidateEnvelope(e); err != nil {
		return Verified{}, err
	}
	canonical, err := json.Marshal(e)
	if err != nil || !bytes.Equal(canonical, payload) {
		return Verified{}, bundleError("")
	}
	if e.KeyID != KeyID(pub) {
		return Verified{}, &Error{Code: CodeKeyMismatch}
	}
	if err := verifySignature(pub, DomainAssignment, payload, bundle.Envelope.Signature); err != nil {
		return Verified{}, err
	}
	return Verified{
		Envelope:  e,
		Payload:   payload,
		Digest:    EnvelopeDigest(payload),
		RoleBytes: role,
		Raw:       bytes.Clone(b),
	}, nil
}

// Watermark records the last accepted envelope. Revision zero means none.
type Watermark struct {
	IssueRevision int64
	Digest        string
}

func CheckBundle(v *Verified, machineID string, w Watermark, now time.Time) error {
	e := v.Envelope
	if e.MachineID != machineID {
		return &Error{Code: CodeMachineMismatch}
	}
	if e.IssueRevision < w.IssueRevision || (e.IssueRevision == w.IssueRevision && v.Digest != w.Digest) {
		return &Error{Code: CodeRevisionRollback}
	}
	issued, _ := time.Parse(timeLayout, e.IssuedAt)
	if issued.After(now.Add(ClockSkew)) {
		return &Error{Code: CodeNotYetValid}
	}
	role, err := CheckRole(e, v.RoleBytes)
	if err != nil {
		return err
	}
	v.Role = role
	if role == nil {
		v.RoleBytes = nil
	}
	return nil
}

func Expired(v Verified, now time.Time) bool {
	expires, _ := time.Parse(timeLayout, v.Envelope.ExpiresAt)
	return !now.Before(expires)
}

// CheckRole checks the role binding for both assignments and revocations.
func CheckRole(e Envelope, roleBytes []byte) (*Role, error) {
	if e.Role == nil {
		if e.RoleRevision != 0 || e.RoleDigest != "" || len(roleBytes) != 0 {
			return nil, roleError("")
		}
		return nil, nil
	}
	if Digest(roleBytes) != e.RoleDigest {
		return nil, roleError("")
	}
	r, err := ParseCanonical(roleBytes)
	if err != nil {
		return nil, err
	}
	if r.Role != *e.Role || r.Revision != e.RoleRevision {
		return nil, roleError("")
	}
	return &r, nil
}
