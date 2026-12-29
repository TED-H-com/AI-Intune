package aipolicy

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestURLAndCommandCharacters(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry MCPEntry
		ok    bool
	}{
		{"ascii url", MCPEntry{ID: "zz", URL: "https://mcp.example.com/docs/*?a=1&b=2"}, true},
		{"non-ascii url", MCPEntry{ID: "zz", URL: "https://例.example/"}, false},
		{"bidi url", MCPEntry{ID: "zz", URL: "https://a‮b.example/"}, false},
		{"delete in url", MCPEntry{ID: "zz", URL: "https://a\x7fb/"}, false},
		{"non-ascii command", MCPEntry{ID: "zz", Command: []string{"/opt/工具/mcp", "--read-only"}}, true},
		{"bidi command", MCPEntry{ID: "zz", Command: []string{"/opt/mcp", "‮--x"}}, false},
		{"zero width command", MCPEntry{ID: "zz", Command: []string{"/opt/m​cp"}}, false},
		{"private use command", MCPEntry{ID: "zz", Command: []string{"/opt/"}}, false},
		{"line separator command", MCPEntry{ID: "zz", Command: []string{"/opt/a b"}}, false},
		{"replacement character command", MCPEntry{ID: "zz", Command: []string{"/opt/a�b"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRole()
			r.Requirements.MCP.Deny = []MCPEntry{tc.entry}
			_, err := Canonical(r)
			switch {
			case tc.ok && err != nil:
				t.Fatalf("valid entry refused with %s", CodeOf(err))
			case !tc.ok && tc.entry.URL != "":
				requireError(t, err, CodeRoleInvalid, "requirements.mcp.deny[0].url")
			case !tc.ok:
				requireError(t, err, CodeRoleInvalid, "requirements.mcp.deny[0].command")
			}
		})
	}
}

func TestUserKeysKeepTheirSpelling(t *testing.T) {
	o, err := ParseObject([]byte(`{"a<b&c":1,"env":{"X":"<y>"}}`))
	if err != nil {
		t.Fatal("parse failed")
	}
	b, err := o.Bytes()
	if err != nil {
		t.Fatal("encode failed")
	}
	if !bytes.Contains(b, []byte(`"a<b&c": 1`)) || !bytes.Contains(b, []byte(`"X": "<y>"`)) {
		t.Fatalf("keys or values were re-escaped: %s", b)
	}
}

// roleAtLimit returns a valid role whose canonical form is exactly
// MaxRoleBytes long.
func roleAtLimit(t *testing.T) Role {
	t.Helper()
	r := normalizeRole(testRole())
	for i := range 2 {
		args := slices.Repeat([]string{strings.Repeat("x", 512)}, 32)
		r.Requirements.MCP.Deny = append(r.Requirements.MCP.Deny, MCPEntry{ID: "x" + strconv.Itoa(i), Command: args})
	}
	args := r.Requirements.MCP.Deny[0].Command
	excess := len(jsonBytes(t, r)) - MaxRoleBytes
	for i := 0; excess > 0; i++ {
		n := min(excess, len(args[i])-1)
		args[i] = args[i][:len(args[i])-n]
		excess -= n
	}
	if len(canonicalBytes(t, r)) != MaxRoleBytes {
		t.Fatal("wrong fixture length")
	}
	return r
}

// The largest role must fit the bundle limit, the role file and the merged
// settings file, because every reader refuses more than 64 KiB.
func TestLargestRoleFitsEveryReader(t *testing.T) {
	const readLimit = 64 << 10
	pub, priv := newKeys(t)
	r := roleAtLimit(t)
	role := canonicalBytes(t, r)
	e, _ := testEnvelope(t, pub)
	e.MachineID = strings.Repeat("m", 64)
	e.Scope, e.ScopeID = "machine", e.MachineID
	e.Role, e.RoleRevision, e.RoleDigest = &r.Role, r.Revision, Digest(role)
	_, signed, _, err := IssueEnvelope(priv, e)
	if err != nil {
		t.Fatalf("issue failed with %s", CodeOf(err))
	}
	b, err := MarshalBundle(signed, role)
	if err != nil || len(b) > readLimit || MaxBundleBytes > readLimit {
		t.Fatalf("bundle of %d bytes does not fit", len(b))
	}
	v, err := OpenBundle(b, pub)
	if err != nil {
		t.Fatalf("open failed with %s", CodeOf(err))
	}
	if err := CheckBundle(&v, e.MachineID, Watermark{}, testTime()); err != nil {
		t.Fatalf("check failed with %s", CodeOf(err))
	}
	file, err := RoleFileBytes(v)
	if err != nil || len(file) > readLimit {
		t.Fatalf("role file of %d bytes does not fit", len(file))
	}
	doc := &Object{}
	target := ClaudeTarget(v.Role)
	if err := MergeOwned(doc, target, nil); err != nil {
		t.Fatal("merge failed")
	}
	settings, err := doc.Bytes()
	if err != nil || len(settings) > readLimit {
		t.Fatalf("settings file of %d bytes does not fit", len(settings))
	}
}
