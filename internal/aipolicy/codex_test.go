package aipolicy

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func codexRole() Role {
	r := testRole()
	r.Requirements.MCP.Allow = &[]MCPEntry{
		{ID: "docs", URL: "https://example.org"},
		{ID: "shell", Command: []string{"sh"}},
		{ID: "fs-ro", Command: []string{"fs", "--read", "x"}},
	}
	return r
}

func TestCodexExpectation(t *testing.T) {
	r := codexRole()
	want := CodexServers{
		"docs":  {URL: "https://example.org"},
		"shell": {Executable: "sh", Args: []string{}},
		"fs-ro": {Executable: "fs", Args: []string{"--read", "x"}},
	}
	got, ok := CodexExpectation(&r)
	if !ok || !reflect.DeepEqual(want, got) {
		t.Fatal("wrong Codex identities")
	}
	noList := testRole()
	wildcard := codexRole()
	(*wildcard.Requirements.MCP.Allow)[0].URL += "/*"
	deny := codexRole()
	deny.Requirements.MCP.Deny = []MCPEntry{{ID: "other", Name: "other"}}
	for _, role := range []*Role{nil, &noList, &wildcard, &deny} {
		if _, ok := CodexExpectation(role); ok || CodexContent(nil, role) != "unsupported" ||
			CodexContent([]byte("[["), role) != "unsupported" {
			t.Fatal("unsupported expectation was compared")
		}
	}
	empty := testRole()
	empty.Requirements.MCP.Allow = &[]MCPEntry{}
	if got, ok := CodexExpectation(&empty); !ok || len(got) != 0 ||
		CodexContent([]byte("[mcp_servers]"), &empty) != "matches" {
		t.Fatal("explicit empty list should be expressible")
	}
}

func TestCodexContent(t *testing.T) {
	r := codexRole()
	const file = `# requirements
[other]
label = "ignored"
[mcp_servers.docs]
identity = { url = "https://example.org" }
enabled = true
[mcp_servers.'shell']
identity = { command = 'sh' }
[mcp_servers."fs-ro".identity]
command = { executable = "fs", args = [
	{match = "exact", value = "--read"}, # flag
	{value = 'x', match = 'exact'},
] }
`
	change := func(old, new string) []byte { return []byte(strings.Replace(file, old, new, 1)) }
	for _, tc := range []struct {
		name string
		file []byte
		want string
	}{
		{"absent", nil, "not_enforced"},
		{"empty", []byte{}, "not_enforced"},
		{"unrelated", []byte("[other]\nx=true"), "not_enforced"},
		{"all identities", []byte(file), "matches"},
		{"no arguments", change("command = 'sh'", "command = {executable='sh',args=[]}"), "matches"},
		{"new server", []byte(file + "\n[mcp_servers.other]\nidentity.command='other'"), "drifted"},
		{"removed", change(`[mcp_servers.'shell']`, `[other.shell]`), "drifted"},
		{"other id", change(`[mcp_servers.'shell']`, `[mcp_servers.s]`), "drifted"},
		{"url", change("example.org", "example.net"), "drifted"},
		{"executable", change("command = 'sh'", "command = 'bash'"), "drifted"},
		{"changed args", change("--read", "--write"), "drifted"},
		{"arg order", []byte(strings.NewReplacer("--read", "x", "'x'", "'--read'").Replace(file)), "drifted"},
		{"match type", change("exact", "prefix"), "drifted"},
		{"invalid identity", change("{ command = 'sh' }", "true"), "drifted"},
		{"unknown identity", change("command = 'sh'", "name = 'sh'"), "drifted"},
		{"extra identity key", change("command = 'sh'", "command = 'sh', url = 'x'"), "drifted"},
		{"wrong args type", change("command = 'sh'", "command = {executable='sh',args=['a']}"), "drifted"},
		{"array of tables", []byte("[[x]]"), "unsupported_syntax"},
		{"float", []byte("x=1.5"), "unsupported_syntax"},
		{"duplicate", []byte("x=1\nx=2"), "unsupported_syntax"},
		{"multiline", []byte(`x="""abc"""`), "unsupported_syntax"},
		{"unterminated", []byte(`x="abc`), "parse_failed"},
		{"malformed", []byte("!"), "parse_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CodexContent(tc.file, &r); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestTOMLSubset(t *testing.T) {
	const input = `# comment
foo-bar_5 = -1_234
"plus" = +15
'a.b'.b = true
'a.b'.c = false
str = "\"\\\n\t\r\u03a9\U0001f642"
literal = '\n#'
words = [
 "x", # quoted
 'y',
]
[ one . "two" . 'three' ]
k = { attr.path = "z", list = [{a = 1}, {a = 2}] }
`
	got, err := parseTOMLSubset([]byte(strings.ReplaceAll(input, "\n", "\r\n")))
	want := map[string]any{
		"foo-bar_5": int64(-1234), "plus": int64(15), "a.b": map[string]any{"b": true, "c": false},
		"str": "\"\\\n\t\r\u03a9\U0001f642", "literal": `\n#`, "words": []any{"x", "y"},
		"one": map[string]any{"two": map[string]any{"three": map[string]any{
			"k": map[string]any{"attr": map[string]any{"path": "z"}, "list": []any{map[string]any{"a": int64(1)}, map[string]any{"a": int64(2)}}},
		}}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("TOML subset values differ")
	}
	for i, input := range []string{
		`x="""`, `x='''`, "[[a.b]]", "x=-1.2", "x=1e6", "x=+inf", "x=-nan", "x=2026-12-29", "x=07:00:00",
		"x=2026-12-29T07:00:00Z", "x=0x12", "x=0o72", "x=0b10", "x=[1,2]", "x=['s',{}]",
		"[a]\n[a]", "a=1\na.b=2", "a.b=1\na=2", "a.b=1\n[a]", "a.b=1\na.'b'=2",
		"a={b=1}\na.c=1", "a={b=1,b=2}", "a=1\n[a.b]",
	} {
		if _, err := parseTOMLSubset([]byte(input)); !errors.Is(err, errUnsupportedSyntax) {
			t.Errorf("unsupported syntax case %d misclassified", i)
		}
	}
	for i, input := range []string{
		"\xff", "[a", "a..b=true", "a=", "one two", "x=unknown", "x=1__2", "x=1_", "x=1 #ok\n?",
		"x='", "x=\"\n\"", "x='a\nb'", `x="\q"`, `x="\u123"`, `x="\ud800"`, `x="\U00110000"`, `x="\U80000000"`, `x="\UFFFFFFFF"`,
		"x={a=1,}", "x={a=1", "x=['a' 'b']", "x=['a',", "x=1 y=2", "x='a'\x00",
	} {
		if _, err := parseTOMLSubset([]byte(input)); !errors.Is(err, errParse) {
			t.Errorf("parse error case %d misclassified", i)
		}
	}
}
