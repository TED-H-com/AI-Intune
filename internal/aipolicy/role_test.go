package aipolicy

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func testRole() Role {
	return Role{Schema: RoleSchema, Role: "client", Revision: 1}
}

func canonicalBytes(t *testing.T, r Role) []byte {
	t.Helper()
	b, err := Canonical(r)
	if err != nil {
		t.Fatalf("canonical encoding failed with %s", CodeOf(err))
	}
	return b
}

func textItems(n int) []string {
	list := make([]string, n)
	for i := range list {
		list[i] = "item" + strconv.Itoa(i)
	}
	return list
}

func entries(n int) []MCPEntry {
	out := make([]MCPEntry, n)
	for i := range out {
		out[i] = MCPEntry{ID: "id" + strconv.Itoa(i), URL: "https://example.org/*"}
	}
	return out
}

func TestRoleValidation(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a", 36)
	name32 := strings.Repeat("a", 32)
	name64 := strings.Repeat("Z", 64)
	url512 := "https://" + strings.Repeat("a", 504)
	arg512 := strings.Repeat("\u00e9", 256)
	tool16 := slices.Repeat([]string{"codex"}, 16)
	var nilList []MCPEntry
	for _, tc := range []struct {
		name string
		edit func(*Role)
		path string
	}{
		{"minimal", func(*Role) {}, ""},
		{"schema", func(r *Role) { r.Schema = "" }, "schema"},
		{"one letter", func(r *Role) { r.Role = "a" }, ""},
		{"no name", func(r *Role) { r.Role = "" }, "role"},
		{"name 32", func(r *Role) { r.Role = name32 }, ""},
		{"name 33", func(r *Role) { r.Role = name32 + "a" }, "role"},
		{"name prefix", func(r *Role) { r.Role = "9a" }, "role"},
		{"name upper", func(r *Role) { r.Role = "A" }, "role"},
		{"name hyphen", func(r *Role) { r.Role = "a-1" }, ""},
		{"revision zero", func(r *Role) { r.Revision = 0 }, "revision"},
		{"negative revision", func(r *Role) { r.Revision = -1 }, "revision"},
		{"all tools", func(r *Role) { r.Tools = Tools() }, ""},
		{"tool duplicate", func(r *Role) { r.Tools = []string{"codex", "codex"} }, "tools[1]"},
		{"tool unknown", func(r *Role) { r.Tools = []string{"unknown"} }, "tools[0]"},
		// Only six tools exist. At 16 the entry check runs, at 17 the count fails first.
		{"tools 16", func(r *Role) { r.Tools = tool16 }, "tools[1]"},
		{"tools 17", func(r *Role) { r.Tools = append(tool16, "agy") }, "tools"},
		{"allow empty", func(r *Role) { r.Requirements.MCP.Allow = &[]MCPEntry{} }, ""},
		{"allow nil slice", func(r *Role) { r.Requirements.MCP.Allow = &nilList }, ""},
		{"allow 64", func(r *Role) { list := entries(64); r.Requirements.MCP.Allow = &list }, ""},
		{"allow 65", func(r *Role) { list := entries(65); r.Requirements.MCP.Allow = &list }, "requirements.mcp.allow"},
		{"deny 64", func(r *Role) { r.Requirements.MCP.Deny = entries(64) }, ""},
		{"deny 65", func(r *Role) { r.Requirements.MCP.Deny = entries(65) }, "requirements.mcp.deny"},
		{"id reused", func(r *Role) { list := entries(1); r.Requirements.MCP = MCP{Allow: &list, Deny: list} }, "requirements.mcp.deny[0].id"},
		{"deny duplicate", func(r *Role) { r.Requirements.MCP.Deny = append(entries(1), entries(1)...) }, "requirements.mcp.deny[1].id"},
		{"allow duplicate", func(r *Role) { list := append(entries(1), entries(1)...); r.Requirements.MCP.Allow = &list }, "requirements.mcp.allow[1].id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRole()
			tc.edit(&r)
			_, err := Canonical(r)
			if tc.path != "" {
				requireError(t, err, CodeRoleInvalid, tc.path)
			} else if err != nil {
				t.Fatalf("valid role refused with %s", CodeOf(err))
			}
		})
	}

	for _, tc := range []struct {
		name  string
		allow bool
		entry MCPEntry
		path  string
	}{
		{"allow name only", true, MCPEntry{ID: "a", Name: "x"}, ".name"},
		{"allow name and url", true, MCPEntry{ID: "a", Name: "x", URL: url512}, ".name"},
		{"allow both", true, MCPEntry{ID: "a", URL: url512, Command: []string{"x"}}, "entry"},
		{"allow none", true, MCPEntry{ID: "a"}, "entry"},
		{"deny none", false, MCPEntry{ID: "a"}, "entry"},
		{"deny both", false, MCPEntry{ID: "a", Name: "x", Command: []string{"x"}}, "entry"},
		{"bad id", true, MCPEntry{ID: "A", URL: url512}, ".id"},
		{"missing id", false, MCPEntry{URL: url512}, ".id"},
		{"id 32", true, MCPEntry{ID: name32, URL: url512}, ""},
		{"id 33", true, MCPEntry{ID: name32 + "a", URL: url512}, ".id"},
		{"server 64", false, MCPEntry{ID: "a", Name: name64}, ""},
		{"server 65", false, MCPEntry{ID: "a", Name: name64 + "Z"}, ".name"},
		{"server symbols", false, MCPEntry{ID: "a", Name: "_a-1"}, ""},
		{"bad server", false, MCPEntry{ID: "a", Name: "x y"}, ".name"},
		{"url 512", true, MCPEntry{ID: "a", URL: url512}, ""},
		{"url 513", false, MCPEntry{ID: "a", URL: url512 + "a"}, ".url"},
		{"http wildcard", true, MCPEntry{ID: "a", URL: "http://example.org/*"}, ""},
		{"ftp", true, MCPEntry{ID: "a", URL: "ftp://example.org"}, ".url"},
		{"url space", true, MCPEntry{ID: "a", URL: "https://a b"}, ".url"},
		{"url control", false, MCPEntry{ID: "a", URL: "http://a\x00b"}, ".url"},
		{"url secret", true, MCPEntry{ID: "a", URL: "https://a/" + secret}, ".url"},
		{"empty command", true, MCPEntry{ID: "a", Command: []string{}}, ".command"},
		{"empty argument", false, MCPEntry{ID: "a", Command: []string{""}}, ".command"},
		{"command 32", true, MCPEntry{ID: "a", Command: textItems(32)}, ""},
		{"command 33", true, MCPEntry{ID: "a", Command: textItems(33)}, ".command"},
		{"command 512", true, MCPEntry{ID: "a", Command: []string{arg512}}, ""},
		{"command 513", false, MCPEntry{ID: "a", Command: []string{arg512 + "b"}}, ".command"},
		{"argument control", true, MCPEntry{ID: "a", Command: []string{"x", "a\x00"}}, ".command"},
		{"argument UTF-8", true, MCPEntry{ID: "a", Command: []string{"\xff"}}, ".command"},
		{"argument secret", false, MCPEntry{ID: "a", Command: []string{"x", secret}}, ".command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRole()
			base := "requirements.mcp.deny[0]"
			if tc.allow {
				r.Requirements.MCP.Allow = &[]MCPEntry{tc.entry}
				base = "requirements.mcp.allow[0]"
			} else {
				r.Requirements.MCP.Deny = []MCPEntry{tc.entry}
			}
			_, err := Canonical(r)
			if tc.path != "" {
				requireError(t, err, CodeRoleInvalid, base+strings.TrimPrefix(tc.path, "entry"))
			} else if err != nil {
				t.Fatalf("valid entry refused with %s", CodeOf(err))
			}
		})
	}
}

func TestTextLists(t *testing.T) {
	for _, field := range []struct {
		path string
		set  func(*Role, []string)
	}{
		{"duties", func(r *Role, v []string) { r.Duties = v }},
		{"guidance.allowed", func(r *Role, v []string) { r.Guidance.Allowed = v }},
		{"guidance.forbidden", func(r *Role, v []string) { r.Guidance.Forbidden = v }},
		{"guidance.approval_required", func(r *Role, v []string) { r.Guidance.ApprovalRequired = v }},
	} {
		t.Run(field.path, func(t *testing.T) {
			for _, list := range [][]string{nil, {}, {"a"}, {strings.Repeat("\u00e9", 200)}, textItems(32)} {
				r := testRole()
				field.set(&r, list)
				canonicalBytes(t, r)
			}
			r := testRole()
			field.set(&r, textItems(33))
			_, err := Canonical(r)
			requireError(t, err, CodeRoleInvalid, field.path)
			field.set(&r, []string{"a", "a"})
			_, err = Canonical(r)
			requireError(t, err, CodeRoleInvalid, field.path+"[1]")
			for i, s := range []string{
				"", strings.Repeat("\u00e9", 201), " a", "a ", "a\x01b", "a\u202eb", "a\u200bb", "a\ufeffb",
				"a\ue000b", "a\u2028b", "a\u2029b", "a\ufffdb", "fake ghp_" + strings.Repeat("a", 36),
			} {
				t.Run("invalid"+strconv.Itoa(i), func(t *testing.T) {
					field.set(&r, []string{s})
					_, err := Canonical(r)
					requireError(t, err, CodeRoleInvalid, field.path+"[0]")
				})
			}
		})
	}
}

func TestDecodeDraft(t *testing.T) {
	for _, tc := range []struct{ body, path string }{
		{`{"schema":"ai-role/v1","role":"a","revision":3}`, "revision"},
		{`{"schema":"ai-role/v1","role":"a","revision":null}`, "revision"},
		{`{"schema":"ai-role/v1","role":"a","requirements":{"usage":{"claude_code_metrics":null}}}`, ""},
		{`{"schema":"ai-role/v1","role":"a","requirements":{"usage":{"claude_code_metrics":"false"}}}`, ""},
		{`{"schema":"ai-role/v1","role":"a","requirements":{"mcp":{"allow":[{"id":"fs","name":"fs"}]}}}`, "requirements.mcp.allow[0].name"},
		{`{"schema":"ai-role/v1","role":"a","requirements":{"mcp":{"allow":[{"id":"fs","command":[]}]}}}`, "requirements.mcp.allow[0].command"},
		{`{"schema":"ai-role/v1","role":"a","extra":true}`, ""},
	} {
		_, err := DecodeDraft([]byte(tc.body))
		requireError(t, err, CodeRoleInvalid, tc.path)
	}
	draft := `{"schema":"ai-role/v1","role":"a","revision":0}`
	padded := []byte(draft + strings.Repeat(" ", MaxDraftBytes-len(draft)))
	if _, err := DecodeDraft(padded); err != nil {
		t.Fatal("draft size limit should be inclusive")
	}
	_, err := DecodeDraft(append(padded, ' '))
	requireError(t, err, CodeRoleInvalid, "")

	for _, enabled := range []bool{false, true} {
		input := testRole()
		input.Revision = 0
		input.Requirements = Requirements{MCP: MCP{Allow: &[]MCPEntry{}}, Usage: Usage{ClaudeCodeMetrics: enabled}}
		r, err := DecodeDraft(jsonBytes(t, input))
		if err != nil || !reflect.DeepEqual(r.Requirements, normalizeRole(input).Requirements) {
			t.Fatal("draft requirements changed")
		}
	}
}

func TestCanonicalSizeLimit(t *testing.T) {
	r := normalizeRole(testRole())
	for i := range 2 {
		args := slices.Repeat([]string{strings.Repeat("x", 512)}, 32)
		r.Requirements.MCP.Deny = append(r.Requirements.MCP.Deny, MCPEntry{ID: "x" + strconv.Itoa(i), Command: args})
	}
	// Shorten the first arguments to leave exactly enough room for the JSON.
	args := r.Requirements.MCP.Deny[0].Command
	excess := len(jsonBytes(t, r)) - MaxRoleBytes
	for i := 0; excess > 0; i++ {
		n := min(excess, len(args[i])-1)
		args[i] = args[i][:len(args[i])-n]
		excess -= n
	}
	atLimit := canonicalBytes(t, r)
	if len(atLimit) != MaxRoleBytes {
		t.Fatal("wrong fixture length")
	}
	if _, err := ParseCanonical(atLimit); err != nil {
		t.Fatal("canonical size limit should be inclusive")
	}
	args[0] += "x"
	_, err := Canonical(r)
	requireError(t, err, CodeRoleInvalid, "")
	r.Revision = 0
	_, err = DecodeDraft(jsonBytes(t, r))
	requireError(t, err, CodeRoleInvalid, "")
}

func TestCanonicalRoundTrip(t *testing.T) {
	draft := []byte(`{"schema":"ai-role/v1","role":"client","tools":["codex","agy"],"guidance":{"allowed":["b","a"]}}`)
	r, err := DecodeDraft(draft)
	if err != nil || r.Revision != 0 || !slices.Equal(r.Tools, []string{"agy", "codex"}) || !slices.Equal(r.Guidance.Allowed, []string{"b", "a"}) {
		t.Fatal("draft normalization failed")
	}
	r.Revision = 1
	b := canonicalBytes(t, r)
	got, err := ParseCanonical(b)
	if err != nil || !reflect.DeepEqual(got, r) {
		t.Fatal("canonical role did not round trip")
	}
	want := `{"schema":"ai-role/v1","role":"client","revision":1,"duties":[],"tools":[],"guidance":{"allowed":[],"forbidden":[],"approval_required":[]},"requirements":{"mcp":{"allow":null,"deny":[]},"usage":{"claude_code_metrics":false}}}`
	if string(canonicalBytes(t, testRole())) != want {
		t.Fatal("unexpected canonical fields or list encoding")
	}
	if Digest([]byte("abc")) != "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("wrong SHA-256 wire format")
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, b, "", "  ") != nil {
		t.Fatal("cannot indent canonical role")
	}
	for _, invalid := range [][]byte{
		pretty.Bytes(),
		bytes.Replace(b, []byte(`"schema":"ai-role/v1","role":"client"`), []byte(`"role":"client","schema":"ai-role/v1"`), 1),
		bytes.Replace(b, []byte(`"duties":[]`), []byte(`"duties":null`), 1),
		bytes.Replace(b, []byte(`["agy","codex"]`), []byte(`["codex","agy"]`), 1),
		bytes.Repeat([]byte(" "), MaxRoleBytes+1),
	} {
		_, err := ParseCanonical(invalid)
		requireError(t, err, CodeRoleInvalid, "")
	}
}

func TestSameContentAndDiff(t *testing.T) {
	old := testRole()
	old.Duties = []string{"c", "b", "a"}
	old.Tools = []string{"agy"}
	old.Guidance = Guidance{Allowed: []string{"a"}, Forbidden: []string{"b"}, ApprovalRequired: []string{"c"}}
	old.Requirements.MCP.Deny = []MCPEntry{{ID: "x", Name: "fs"}}
	next := old
	next.Revision++
	if !SameContent(old, next) || bytes.Contains(jsonBytes(t, Diff(old, next)), []byte("null")) {
		t.Fatal("revision-only diff should contain empty lists")
	}
	next.Duties = []string{"b", "e", "d"}
	next.Tools = []string{"claude"}
	next.Guidance = Guidance{Allowed: []string{"d"}, Forbidden: []string{"e"}, ApprovalRequired: []string{"f"}}
	next.Requirements = Requirements{MCP: MCP{Allow: &[]MCPEntry{{ID: "y", Command: []string{"ls"}}}, Deny: []MCPEntry{{ID: "x", Name: "sh"}}}, Usage: Usage{ClaudeCodeMetrics: true}}
	want := RoleDiff{
		Duties:           ListDiff{[]string{"e", "d"}, []string{"c", "a"}},
		Tools:            ListDiff{[]string{"claude"}, []string{"agy"}},
		Allowed:          ListDiff{[]string{"d"}, []string{"a"}},
		Forbidden:        ListDiff{[]string{"e"}, []string{"b"}},
		ApprovalRequired: ListDiff{[]string{"f"}, []string{"c"}},
		MCPAllow:         ListDiff{[]string{`{"id":"y","command":["ls"]}`}, []string{}},
		MCPDeny:          ListDiff{[]string{`{"id":"x","name":"sh"}`}, []string{`{"id":"x","name":"fs"}`}},
		AllowlistChanged: true, MetricsChanged: true,
	}
	if SameContent(old, next) || !reflect.DeepEqual(want, Diff(old, next)) {
		t.Fatal("list diff lost a change or source order")
	}
	next = old
	next.Requirements.MCP.Allow = &[]MCPEntry{}
	if SameContent(old, next) || !Diff(next, old).AllowlistChanged {
		t.Fatal("empty and absent allowlists must differ")
	}
	tools := Tools()
	tools[0] = ""
	if !slices.Equal(Tools(), []string{"agy", "claude", "codex", "gemini", "grok", "openclaw"}) {
		t.Fatal("tool vocabulary must be fresh and sorted")
	}
}
