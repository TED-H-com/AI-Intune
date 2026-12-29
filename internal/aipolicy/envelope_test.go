package aipolicy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func testTime() time.Time {
	return time.Date(2026, 12, 29, 7, 0, 0, 0, time.UTC)
}

func newKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal("key generation failed")
	}
	return pub, priv
}

func testEnvelope(t *testing.T, pub ed25519.PublicKey) (Envelope, []byte) {
	t.Helper()
	r := testRole()
	role := canonicalBytes(t, r)
	return Envelope{
		Schema: EnvelopeSchema, KeyID: KeyID(pub), MachineID: "host_1.test-0",
		IssueRevision: 12, Execution: ExecutionManaged,
		Role: &r.Role, RoleRevision: r.Revision, RoleDigest: Digest(role),
		Scope: "channel", ScopeID: "canary", AssignmentRevision: 3,
		IssuedAt: FormatTime(testTime()), ExpiresAt: FormatTime(testTime().Add(MaxValidity)),
	}, role
}

func bundleBytes(t *testing.T, s Signed, role []byte) []byte {
	t.Helper()
	b, err := MarshalBundle(s, role)
	if err != nil {
		t.Fatalf("bundle encoding failed with %s", CodeOf(err))
	}
	return b
}

func TestPolicyKeys(t *testing.T) {
	pub, priv := newKeys(t)
	hash := sha256.Sum256(pub)
	if KeyID(pub) != "aip1-"+hex.EncodeToString(hash[:8]) {
		t.Fatal("wrong key id")
	}
	formatted := FormatPublicKey(pub)
	got, err := ParsePublicKey(formatted)
	if err != nil || !got.Equal(pub) || formatted != "ed25519:"+base64.RawURLEncoding.EncodeToString(pub) {
		t.Fatal("public key round trip failed")
	}
	for _, s := range []string{"", formatted + "=", "another:" + formatted[8:], formatted[:len(formatted)-1], formatted[:8] + "!" + formatted[9:]} {
		_, err := ParsePublicKey(s)
		requireError(t, err, CodeKeyMismatch, "")
	}
	b, err := MarshalPrivateKeyPEM(priv)
	if err != nil || !bytes.HasPrefix(b, []byte("-----BEGIN PRIVATE KEY-----")) {
		t.Fatal("private key encoding failed")
	}
	key, err := ParsePrivateKeyPEM(append(append([]byte("\n "), b...), '\t'))
	if err != nil || !key.Equal(priv) {
		t.Fatal("private key round trip failed")
	}
	for _, bad := range [][]byte{
		nil, append(bytes.Clone(b), b...), append([]byte("x"), b...), append(bytes.Clone(b), 'x'),
		bytes.ReplaceAll(b, []byte("PRIVATE KEY"), []byte("OTHER KEY")),
		append(bytes.Repeat([]byte(" "), MaxPrivateKeyPEM), b...),
		[]byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----"),
	} {
		_, err := ParsePrivateKeyPEM(bad)
		requireError(t, err, CodeKeyMismatch, "")
	}
	_, err = MarshalPrivateKeyPEM(nil)
	requireError(t, err, CodeKeyMismatch, "")
}

func TestValidateEnvelope(t *testing.T) {
	pub, priv := newKeys(t)
	base, _ := testEnvelope(t, pub)
	if base.IssuedAt != "2026-12-29T07:00:00Z" || base.ExpiresAt != "2027-01-05T07:00:00Z" ||
		FormatTime(testTime().In(time.FixedZone("local", 3600)).Add(time.Millisecond)) != base.IssuedAt {
		t.Fatal("wrong UTC precision or validity period")
	}
	revoke := func(e *Envelope) { e.Role = nil; e.RoleRevision = 0; e.RoleDigest = "" }
	unscoped := func(e *Envelope) { e.Scope = ""; e.ScopeID = ""; e.AssignmentRevision = 0 }
	for _, tc := range []struct {
		name, path string
		edit       func(*Envelope)
	}{
		{"managed channel", "", func(*Envelope) {}},
		{"monitor machine", "", func(e *Envelope) { e.Execution = ExecutionMonitorOnly; e.Scope = "machine"; e.ScopeID = e.MachineID }},
		{"unscoped revocation", "", func(e *Envelope) { revoke(e); unscoped(e) }},
		{"scoped revocation", "", revoke},
		{"one second", "", func(e *Envelope) { e.ExpiresAt = FormatTime(testTime().Add(time.Second)) }},
		{"schema", "schema", func(e *Envelope) { e.Schema = "other" }},
		{"key id", "key_id", func(e *Envelope) { e.KeyID = "aip1-" + strings.Repeat("A", 16) }},
		{"short key id", "key_id", func(e *Envelope) { e.KeyID = e.KeyID[:20] }},
		{"machine start", "machine_id", func(e *Envelope) { e.MachineID = "-1" }},
		{"machine 64", "", func(e *Envelope) { e.MachineID = strings.Repeat("H", 64) }},
		{"machine 65", "machine_id", func(e *Envelope) { e.MachineID = strings.Repeat("H", 65) }},
		{"issue revision", "issue_revision", func(e *Envelope) { e.IssueRevision = 0 }},
		{"execution", "execution", func(e *Envelope) { e.Execution = "other" }},
		{"role", "role", func(e *Envelope) { s := "A"; e.Role = &s }},
		{"role revision", "role_revision", func(e *Envelope) { e.RoleRevision = 0 }},
		{"role digest", "role_digest", func(e *Envelope) { e.RoleDigest = "sha256:" + strings.Repeat("F", 64) }},
		{"revoked revision", "role_revision", func(e *Envelope) { revoke(e); e.RoleRevision = 1 }},
		{"revoked digest", "role_digest", func(e *Envelope) { revoke(e); e.RoleDigest = base.RoleDigest }},
		{"scope", "scope", func(e *Envelope) { e.Scope = "other" }},
		{"empty scope with role", "role", unscoped},
		{"empty scope id", "scope_id", func(e *Envelope) { revoke(e); unscoped(e); e.ScopeID = "x" }},
		{"empty scope revision", "assignment_revision", func(e *Envelope) { revoke(e); unscoped(e); e.AssignmentRevision = 1 }},
		{"machine id differs", "scope_id", func(e *Envelope) { e.Scope = "machine" }},
		{"channel id", "scope_id", func(e *Envelope) { e.ScopeID = "X" }},
		{"channel revision", "assignment_revision", func(e *Envelope) { e.AssignmentRevision = 0 }},
		{"machine revision", "assignment_revision", func(e *Envelope) { e.Scope = "machine"; e.ScopeID = e.MachineID; e.AssignmentRevision = 0 }},
		{"issued fractional", "issued_at", func(e *Envelope) { e.IssuedAt = "2026-12-29T07:00:00.0Z" }},
		{"issued invalid", "issued_at", func(e *Envelope) { e.IssuedAt = "" }},
		{"expiry invalid", "expires_at", func(e *Envelope) { e.ExpiresAt = "2026-12-29T12:00:00+00:00" }},
		{"zero lifetime", "expires_at", func(e *Envelope) { e.ExpiresAt = e.IssuedAt }},
		{"negative lifetime", "expires_at", func(e *Envelope) { e.ExpiresAt = FormatTime(testTime().Add(-time.Second)) }},
		{"over lifetime", "expires_at", func(e *Envelope) { e.ExpiresAt = FormatTime(testTime().Add(7*24*time.Hour + time.Second)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := base
			tc.edit(&e)
			err := ValidateEnvelope(e)
			if tc.path == "" {
				if err != nil {
					t.Fatalf("valid envelope refused with %s", CodeOf(err))
				}
				return
			}
			requireError(t, err, CodeBundleInvalid, tc.path)
			_, _, _, err = IssueEnvelope(priv, e)
			requireError(t, err, CodeBundleInvalid, tc.path)
		})
	}
}

func TestBundleRoundTrip(t *testing.T) {
	pub, priv := newKeys(t)
	e, role := testEnvelope(t, pub)
	for _, revoked := range []bool{false, true} {
		if revoked {
			e.Role, e.RoleRevision, e.RoleDigest, role = nil, 0, "", nil
		}
		payload, s, digest, err := IssueEnvelope(priv, e)
		if err != nil || digest != Digest(payload) || !bytes.Equal(payload, jsonBytes(t, e)) {
			t.Fatal("issuing envelope failed")
		}
		b := bundleBytes(t, s, role)
		v, err := OpenBundle(b, pub)
		if err != nil || !bytes.Equal(v.Raw, b) || v.Digest != digest || !bytes.Equal(v.Payload, payload) || v.Role != nil {
			t.Fatalf("opening bundle failed with %s", CodeOf(err))
		}
		if err := CheckBundle(&v, e.MachineID, Watermark{}, testTime()); err != nil {
			t.Fatalf("valid bundle refused with %s", CodeOf(err))
		}
		if revoked {
			if v.Role != nil || v.RoleBytes != nil {
				t.Fatal("revoked role retained")
			}
		} else if v.Role == nil || !SameContent(*v.Role, testRole()) || !bytes.Equal(v.RoleBytes, role) {
			t.Fatal("checked bundle lost role or canonical bytes")
		}
	}
}

func TestOpenBundle(t *testing.T) {
	pub, priv := newKeys(t)
	otherPub, otherPriv := newKeys(t)
	e, role := testEnvelope(t, pub)
	payload, s, _, err := IssueEnvelope(priv, e)
	if err != nil {
		t.Fatal("fixture issue failed")
	}
	b := bundleBytes(t, s, role)
	other := e
	other.KeyID = KeyID(otherPub)
	_, _, _, err = IssueEnvelope(priv, other)
	requireError(t, err, CodeKeyMismatch, "")
	encode := func(sig Signed) []byte { return bundleBytes(t, sig, role) }
	// The last four bits of the second base64 digit must be zero.
	const badPadding = "AB=="
	for _, tc := range []struct {
		name  string
		input []byte
		code  Code
	}{
		{"oversize", append(bytes.Repeat([]byte(" "), MaxBundleBytes+1-len(b)), b...), CodeBundleInvalid},
		{"unknown field", append([]byte(`{"other":0,`), b[1:]...), CodeBundleInvalid},
		{"wrong schema", bytes.Replace(b, []byte(BundleSchema), []byte("other"), 1), CodeBundleInvalid},
		{"payload unknown field", encode(Sign(priv, DomainAssignment, append([]byte(`{"other":0,`), payload[1:]...))), CodeBundleInvalid},
		{"payload whitespace", encode(Sign(priv, DomainAssignment, append([]byte(" "), payload...))), CodeBundleInvalid},
		{"payload base64", encode(Signed{Payload: badPadding, Signature: s.Signature}), CodeBundleInvalid},
		{"role base64", jsonBytes(t, Bundle{Schema: BundleSchema, Envelope: s, Role: badPadding}), CodeBundleInvalid},
		{"missing role", jsonBytes(t, map[string]any{"schema": BundleSchema, "envelope": s}), CodeBundleInvalid},
		{"null role", jsonBytes(t, map[string]any{"schema": BundleSchema, "envelope": s, "role": nil}), CodeBundleInvalid},
		{"signature base64", encode(Signed{Payload: s.Payload, Signature: badPadding}), CodeBundleInvalid},
		{"short signature", encode(Signed{Payload: s.Payload, Signature: "AA=="}), CodeSignatureInvalid},
		{"other signer", encode(Sign(otherPriv, DomainAssignment, payload)), CodeSignatureInvalid},
		{"other key id", encode(Sign(priv, DomainAssignment, jsonBytes(t, other))), CodeKeyMismatch},
		{"missing domain", encode(Sign(priv, "", payload)), CodeSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := OpenBundle(tc.input, pub)
			requireError(t, err, tc.code, "")
		})
	}
	v, err := OpenBundle(bundleBytes(t, s, []byte("bad")), pub)
	if err != nil {
		t.Fatal("role check ran before bundle checks")
	}
	requireError(t, CheckBundle(&v, e.MachineID, Watermark{}, testTime()), CodeRoleInvalid, "")
}

func TestDomainSeparation(t *testing.T) {
	pub, priv := newKeys(t)
	payload := []byte("payload")
	s := Sign(priv, DomainAssignment, payload)
	verified, err := Verify(pub, DomainAssignment, s)
	if err != nil || !bytes.Equal(payload, verified) {
		t.Fatal("signature round trip failed")
	}
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil || !ed25519.Verify(pub, append([]byte("clawctl-ai-assignment/v1\x00"), payload...), sig) {
		t.Fatal("assignment signature domain differs")
	}
	s.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, payload))
	_, err = Verify(pub, DomainAssignment, s)
	requireError(t, err, CodeSignatureInvalid, "")
	_, err = Verify(pub, DomainAssignment, Signed{Payload: "AB=="})
	requireError(t, err, CodeBundleInvalid, "")
}

func TestCheckBundle(t *testing.T) {
	pub, priv := newKeys(t)
	e, role := testEnvelope(t, pub)
	_, s, digest, err := IssueEnvelope(priv, e)
	if err != nil {
		t.Fatal("fixture issue failed")
	}
	v, err := OpenBundle(bundleBytes(t, s, role), pub)
	if err != nil {
		t.Fatal("fixture open failed")
	}
	now := testTime()
	same := Watermark{IssueRevision: e.IssueRevision, Digest: digest}
	higher := Watermark{IssueRevision: e.IssueRevision + 1, Digest: digest}
	requireError(t, CheckBundle(&v, "other", higher, now.Add(-time.Hour)), CodeMachineMismatch, "")
	requireError(t, CheckBundle(&v, e.MachineID, higher, now.Add(-time.Hour)), CodeRevisionRollback, "")
	requireError(t, CheckBundle(&v, e.MachineID, Watermark{e.IssueRevision, Digest(nil)}, now), CodeRevisionRollback, "")
	requireError(t, CheckBundle(&v, e.MachineID, same, now.Add(-11*time.Minute)), CodeNotYetValid, "")
	for _, delta := range []time.Duration{-10 * time.Minute, -9 * time.Minute, 0, MaxValidity} {
		if err := CheckBundle(&v, e.MachineID, same, now.Add(delta)); err != nil {
			t.Fatalf("permitted replay refused with %s", CodeOf(err))
		}
	}
	at := now.Add(MaxValidity)
	if !Expired(v, at) || Expired(v, at.Add(-time.Second)) {
		t.Fatal("wrong expiry boundary")
	}
}

func TestCheckRole(t *testing.T) {
	pub, _ := newKeys(t)
	e, role := testEnvelope(t, pub)
	revoked := e
	revoked.Role, revoked.RoleRevision, revoked.RoleDigest = nil, 0, ""
	if r, err := CheckRole(revoked, nil); err != nil || r != nil {
		t.Fatal("valid revocation refused")
	}
	bad := revoked
	bad.RoleRevision = 1
	_, err := CheckRole(bad, nil)
	requireError(t, err, CodeRoleInvalid, "")
	bad = revoked
	bad.RoleDigest = e.RoleDigest
	_, err = CheckRole(bad, nil)
	requireError(t, err, CodeRoleInvalid, "")
	_, err = CheckRole(revoked, role)
	requireError(t, err, CodeRoleInvalid, "")

	different := "other"
	noncanonical := append(bytes.Clone(role), '\n')
	for _, tc := range []struct {
		name string
		edit func(*Envelope)
		data []byte
	}{
		{"digest", func(v *Envelope) { v.RoleDigest = Digest(nil) }, role},
		{"noncanonical", func(v *Envelope) { v.RoleDigest = Digest(noncanonical) }, noncanonical},
		{"name", func(v *Envelope) { v.Role = &different }, role},
		{"revision", func(v *Envelope) { v.RoleRevision++ }, role},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := e
			tc.edit(&bad)
			_, err := CheckRole(bad, tc.data)
			requireError(t, err, CodeRoleInvalid, "")
		})
	}
}
