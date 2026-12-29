package aipolicy

import (
	"bytes"
	"crypto/ed25519"
	"testing"
)

// Readers on endpoints parse files written by other programs. These fuzz
// targets pin that no input panics and that accepted input round-trips.

func FuzzParseObject(f *testing.F) {
	for _, s := range []string{`{}`, `{"a":1,"env":{"X":"1"}}`, `{"a":[1,{"b":null}],"c":"\u00e9"}`,
		`[]`, `{"a":1,"a":2}`, `{"a<b":"\u2028"}`, `{"a":1.50e+2}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		o, err := ParseObject(b)
		if err != nil {
			return
		}
		out, err := o.Bytes()
		if err != nil {
			t.Fatal("a parsed object does not encode")
		}
		again, err := ParseObject(out)
		if err != nil || len(again.Members) != len(o.Members) {
			t.Fatal("an encoded object does not parse to the same members")
		}
		for i, m := range o.Members {
			want, err1 := canonicalValue(m.Value)
			got, err2 := canonicalValue(again.Members[i].Value)
			if again.Members[i].Key != m.Key || err1 != nil || err2 != nil || !bytes.Equal(got, want) {
				t.Fatal("a member changed in the round trip")
			}
		}
	})
}

func FuzzMergeOwned(f *testing.F) {
	for _, s := range []string{`{}`, `{"env":{"A":"1"},"deniedMcpServers":[{"serverName":"x"}]}`,
		`{"allowedMcpServers":[],"env":{"OTEL_METRICS_EXPORTER":"none"},"z":true}`, `{"env":{}}`} {
		f.Add([]byte(s), true, true)
		f.Add([]byte(s), false, false)
	}
	f.Fuzz(func(t *testing.T, b []byte, metrics, allow bool) {
		doc, err := ParseObject(b)
		if err != nil {
			return
		}
		r := testRole()
		r.Requirements.Usage.ClaudeCodeMetrics = metrics
		r.Requirements.MCP.Deny = []MCPEntry{{ID: "d", Name: "shell"}}
		if allow {
			r.Requirements.MCP.Allow = &[]MCPEntry{{ID: "a", URL: "https://mcp.example.com/*"}}
		}
		target := ClaudeTarget(&r)
		if _, err := Project(doc, ClaudeUniverse()); err != nil {
			return
		}
		if err := MergeOwned(doc, target, ClaudeUniverse()); err != nil {
			t.Fatal("merge failed on a document that projects")
		}
		out, err := doc.Bytes()
		if err != nil {
			t.Fatal("a merged document does not encode")
		}
		again, err := ParseObject(out)
		if err != nil {
			t.Fatal("a merged document does not parse")
		}
		p, err := Project(again, ClaudeUniverse())
		if err != nil || !Matches(p, target, ClaudeUniverse()) {
			t.Fatal("a merged document does not match its target")
		}
	})
}

func FuzzParseTOMLSubset(f *testing.F) {
	for _, s := range []string{"[mcp_servers.docs]\nidentity = { url = \"https://a\" }\n",
		"[mcp_servers.fs.identity]\ncommand = { executable = \"/x\", args = [ { match = \"exact\", value = \"-r\" } ] }\n",
		"a = 1\nb = 'x'\n[t]\nc = [1, 2]\n", "[[x]]\n", "a = \"\\u00e9\"\n"} {
		f.Add([]byte(s))
	}
	r := testRole()
	r.Requirements.MCP.Allow = &[]MCPEntry{{ID: "docs", URL: "https://a"}}
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = parseTOMLSubset(b)
		_ = CodexContent(b, &r)
	})
}

func FuzzOpenBundle(f *testing.F) {
	seed := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	pub := seed.Public().(ed25519.PublicKey)
	r := testRole()
	role, err := Canonical(r)
	if err != nil {
		f.Fatal("fixture role")
	}
	e := Envelope{
		Schema: EnvelopeSchema, KeyID: KeyID(pub), MachineID: "m1", IssueRevision: 5,
		Execution: ExecutionManaged, Role: &r.Role, RoleRevision: r.Revision, RoleDigest: Digest(role),
		Scope: "machine", ScopeID: "m1", AssignmentRevision: 1,
		IssuedAt: FormatTime(testTime()), ExpiresAt: FormatTime(testTime().Add(MaxValidity)),
	}
	_, signed, _, err := IssueEnvelope(seed, e)
	if err != nil {
		f.Fatal("fixture envelope")
	}
	b, err := MarshalBundle(signed, role)
	if err != nil {
		f.Fatal("fixture bundle")
	}
	f.Add(b)
	f.Add([]byte(`{"schema":"ai-policy-bundle/v1","envelope":{"payload":"","signature":""},"role":""}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		v, err := OpenBundle(b, pub)
		if err != nil {
			return
		}
		_ = CheckBundle(&v, "m1", Watermark{}, testTime())
		_, _ = RoleFileBytes(v)
	})
}

func FuzzDecodeDraft(f *testing.F) {
	for _, s := range []string{`{"schema":"ai-role/v1","role":"a"}`,
		`{"schema":"ai-role/v1","role":"a","tools":["codex","claude"],"requirements":{"mcp":{"allow":[{"id":"x","url":"https://a"}],"deny":[]},"usage":{"claude_code_metrics":true}}}`,
		`{"schema":"ai-role/v1","role":"a","revision":0,"duties":["x"]}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := DecodeDraft(b)
		if err != nil {
			return
		}
		r.Revision = 1
		canonical, err := Canonical(r)
		if err != nil {
			t.Fatal("an accepted draft has no canonical form")
		}
		parsed, err := ParseCanonical(canonical)
		if err != nil || !SameContent(parsed, r) {
			t.Fatal("the canonical form does not parse back to the same role")
		}
	})
}
