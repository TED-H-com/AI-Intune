package aipolicy

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func restoreFixture() (ed25519.PublicKey, ed25519.PrivateKey, RestoreGrant) {
	priv := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	g := RestoreGrant{
		Schema: RestoreGrantSchema, KeyID: KeyID(pub), MachineID: "m-1",
		JobID: "t1", RestoreID: strings.Repeat("f", 32), FileID: FileClaudeSettings,
		Operation: "restore", Precondition: "ver:" + strings.Repeat("c", 32),
		TargetDigest: "sha256:" + strings.Repeat("a", 64), IssueRevision: 42,
		RoleDigest: "sha256:" + strings.Repeat("b", 64),
		IssuedAt:   "2026-12-29T18:00:00Z", ExpiresAt: "2026-12-29T18:03:00Z",
	}
	g.TupleDigest = g.Tuple().Digest()
	return pub, priv, g
}

func restoreJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRestoreGrant(t *testing.T) {
	pub, priv, g := restoreFixture()
	want := `{"machine_id":"m-1","file_id":"claude-code/managed-settings","operation":"restore","precondition":"ver:cccccccccccccccccccccccccccccccc","target_digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","issue_revision":42,"role_digest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`
	if string(restoreJSON(t, g.Tuple())) != want || g.Tuple().Digest() != Digest([]byte(want)) {
		t.Fatal("approval tuple or digest differs from the wire contract")
	}
	raw, err := SignRestoreGrant(priv, g)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenRestoreGrant(raw, pub); err != nil || got != g {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	end, _ := time.Parse(time.RFC3339, g.ExpiresAt)
	if RestoreGrantExpired(g, end.Add(-time.Second)) || !RestoreGrantExpired(g, end) {
		t.Fatal("wrong expiry boundary")
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	if _, err := SignRestoreGrant(other, g); err == nil {
		t.Fatal("signed with another key")
	}
	// A valid signature over a payload that names another key is refused.
	misnamed := g
	misnamed.KeyID = KeyID(other.Public().(ed25519.PublicKey))
	forged := restoreJSON(t, Sign(priv, DomainRestoreGrant, restoreJSON(t, misnamed)))
	if _, err := OpenRestoreGrant(forged, pub); CodeOf(err) != CodeGrantInvalid {
		t.Fatalf("grant naming another key: %v", err)
	}
}

func TestRestoreInvalid(t *testing.T) {
	pub, priv, g := restoreFixture()
	payload := restoreJSON(t, g)
	s := Sign(priv, DomainRestoreGrant, payload)
	raw := restoreJSON(t, s)
	refuse := func(label string, b []byte, key ed25519.PublicKey) {
		t.Helper()
		_, err := OpenRestoreGrant(b, key)
		if e, ok := err.(*Error); !ok || e.Code != CodeGrantInvalid {
			t.Errorf("%s: got %v", label, err)
		}
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	refuse("key", raw, other)
	sig, _ := base64.StdEncoding.DecodeString(s.Signature)
	sig[0] ^= 1
	s.Signature = base64.StdEncoding.EncodeToString(sig)
	refuse("signature", restoreJSON(t, s), pub)
	refuse("domain", restoreJSON(t, Sign(priv, DomainAssignment, payload)), pub)
	refuse("oversize", append(raw, bytes.Repeat([]byte(" "), MaxRestoreGrantBytes+1-len(raw))...), pub)
	refuse("outer duplicate", append([]byte(`{"payload":"",`), raw[1:]...), pub)
	refuse("outer unknown", append([]byte(`{"other":0,`), raw[1:]...), pub)
	refuse("base64", restoreJSON(t, Signed{Payload: "!", Signature: s.Signature}), pub)
	order := `"machine_id":"m-1","job_id":"t1"`
	for label, b := range map[string][]byte{
		"order":     bytes.Replace(payload, []byte(order), []byte(`"job_id":"t1","machine_id":"m-1"`), 1),
		"space":     append([]byte(" "), payload...),
		"unknown":   append([]byte(`{"other":0,`), payload[1:]...),
		"duplicate": append([]byte(`{"job_id":"t1",`), payload[1:]...),
	} {
		refuse(label, restoreJSON(t, Sign(priv, DomainRestoreGrant, b)), pub)
	}
	for label, change := range map[string]func(*RestoreGrant){
		"schema":       func(g *RestoreGrant) { g.Schema = "wrong" },
		"key_id":       func(g *RestoreGrant) { g.KeyID = "bad" },
		"machine_id":   func(g *RestoreGrant) { g.MachineID = "/machine" },
		"job_id":       func(g *RestoreGrant) { g.JobID = "t" + strings.Repeat("0", 21) },
		"restore_id":   func(g *RestoreGrant) { g.RestoreID = strings.Repeat("F", 32) },
		"file_id":      func(g *RestoreGrant) { g.FileID = FileCodexRequirements },
		"operation":    func(g *RestoreGrant) { g.Operation = "remove" },
		"precondition": func(g *RestoreGrant) { g.Precondition = g.Precondition[:35] },
		"target":       func(g *RestoreGrant) { g.TargetDigest = "sha256:" + strings.Repeat("A", 64) },
		"revision":     func(g *RestoreGrant) { g.IssueRevision = 0 },
		"role":         func(g *RestoreGrant) { g.RoleDigest = "sha256:" + strings.Repeat("B", 64) },
		"equal":        func(g *RestoreGrant) { g.ExpiresAt = g.IssuedAt },
		"lifetime":     func(g *RestoreGrant) { g.ExpiresAt = "2026-12-29T18:03:01Z" },
		"fraction":     func(g *RestoreGrant) { g.IssuedAt = "2026-12-29T18:00:00.0Z" },
		"expiry":       func(g *RestoreGrant) { g.ExpiresAt = "2026-12-29T18:02:59.9Z" },
		"tuple":        func(g *RestoreGrant) { g.Operation = "takeover" },
	} {
		bad := g
		change(&bad)
		if label != "tuple" {
			bad.TupleDigest = bad.Tuple().Digest()
		}
		if ValidateRestoreGrant(bad) == nil {
			t.Errorf("%s: passed validation", label)
		}
		if _, err := SignRestoreGrant(priv, bad); err == nil {
			t.Errorf("%s: signed", label)
		}
		refuse(label, restoreJSON(t, Sign(priv, DomainRestoreGrant, restoreJSON(t, bad))), pub)
	}
}

func TestRestoreSpec(t *testing.T) {
	_, _, g := restoreFixture()
	s := RestoreJobSpec{RestoreJobKind, g.RestoreID, g.FileID, g.TupleDigest}
	b, err := MarshalRestoreJobSpec(s)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ParseRestoreJobSpec(b); err != nil || got != s {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	for _, bad := range [][]byte{
		bytes.Replace(b, []byte(s.Kind), []byte("noop"), 1),
		append(b, ' '), append([]byte(`{"extra":true,`), b[1:]...),
		bytes.Replace(b, []byte(s.RestoreID), []byte("x"), 1),
		bytes.Replace(b, []byte(s.FileID), []byte(FileCodexRequirements), 1),
		bytes.Replace(b, []byte(s.TupleDigest), []byte("x"), 1),
	} {
		if _, err := ParseRestoreJobSpec(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestRestoreResults(t *testing.T) {
	sets := [][]string{RestoreTerminalOutcomes, RestoreTransientOutcomes, RestoreAgentOutcomes}
	all := slices.Concat(sets...)
	slices.Sort(all)
	if !slices.Equal(all, RestoreOutcomes()) || len(all) != 21 || len(slices.Compact(all)) != 21 {
		t.Fatal("outcomes must be a disjoint union")
	}
	for _, set := range sets {
		if !slices.IsSorted(set) {
			t.Fatal("unsorted outcome set")
		}
		for _, o := range set {
			pass := o == "restored" || o == "not_needed"
			if RestorePassed(o) != pass {
				t.Errorf("passed: %s", o)
			}
			for _, v := range []string{"", VersionAbsent, "ver:bad", "ver:" + strings.Repeat("0", 32)} {
				want := pass && len(v) == 36 || !pass && v == ""
				r := RestoreResult{RestoreResultSchema, "t1", o, v}
				if (ValidateRestoreResult(r) == nil) != want {
					t.Errorf("version rule: %+v", r)
				}
			}
		}
	}
	for _, r := range []RestoreResult{
		{"wrong", "t1", "alias", ""}, {RestoreResultSchema, "bad", "alias", ""}, {RestoreResultSchema, "t1", "unknown", ""},
	} {
		if ValidateRestoreResult(r) == nil || RestorePassed(r.Outcome) {
			t.Errorf("accepted %+v", r)
		}
	}
}
