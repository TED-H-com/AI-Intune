package aipolicy

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func projected(t *testing.T, input string) Projection {
	t.Helper()
	p, err := Project(mustObject(t, input), ClaudeUniverse())
	if err != nil {
		t.Fatal("projection failed")
	}
	return p
}

func TestClaudeTarget(t *testing.T) {
	keys := []string{"allowedMcpServers", "deniedMcpServers", "env.CLAUDE_CODE_ENABLE_TELEMETRY",
		"env.OTEL_METRICS_EXPORTER", "env.OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "env.OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"env.OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", "env.OTEL_METRICS_INCLUDE_ACCOUNT_UUID", "env.OTEL_METRICS_INCLUDE_REPOSITORY"}
	if !slices.Equal(ClaudeUniverse(), keys) {
		t.Fatal("wrong key universe")
	}
	if target := ClaudeTarget(nil); len(target.Keys) != 0 || len(target.Values) != 0 || target.Digest() != Digest([]byte("{}")) {
		t.Fatal("nil role should own no keys")
	}
	r := testRole()
	target := ClaudeTarget(&r)
	if !slices.Equal(target.Keys, keys[1:2]) || string(target.Values[keys[1]]) != "[]" {
		t.Fatal("unexpected ownership for minimal role")
	}
	r.Requirements.MCP.Allow = &[]MCPEntry{}
	target = ClaudeTarget(&r)
	if !slices.Equal(target.Keys, keys[:2]) || string(target.Values[keys[0]]) != "[]" {
		t.Fatal("empty allowlist must be owned")
	}
	r.Requirements.MCP.Allow = &[]MCPEntry{{ID: "a", URL: "http://example.org/*"}, {ID: "b", Command: []string{"fs", "--ro"}}}
	r.Requirements.MCP.Deny = []MCPEntry{{ID: "c", Name: "shell"}, {ID: "d", Command: []string{"sh"}}, {ID: "e", URL: "https://example.org"}}
	r.Requirements.Usage.ClaudeCodeMetrics = true
	target = ClaudeTarget(&r)
	values := []string{
		`[{"serverUrl":"http://example.org/*"},{"serverCommand":["fs","--ro"]}]`,
		`[{"serverName":"shell"},{"serverCommand":["sh"]},{"serverUrl":"https://example.org"}]`,
		`"1"`, `"otlp"`, `"http/json"`, `"http://127.0.0.1:19877/v1/metrics"`, `"delta"`, `"false"`, `"false"`,
	}
	if !slices.Equal(target.Keys, keys) || len(target.Values) != len(keys) {
		t.Fatal("wrong complete target")
	}
	for i, key := range keys {
		if string(target.Values[key]) != values[i] {
			t.Fatalf("mapping differs for %s", key)
		}
	}
}

func TestProjectAndMatches(t *testing.T) {
	p := projected(t, `{"other":0,"env":{"USER":"x","OTEL_METRICS_EXPORTER":"otlp"},"deniedMcpServers":[{"z":9007199254740993,"a":1}]}`)
	canonical := `{"deniedMcpServers":[{"a":1,"z":9007199254740993}],"env":{"OTEL_METRICS_EXPORTER":"otlp"}}`
	q := projected(t, canonical)
	if p.Digest() != Digest([]byte(canonical)) || p.Digest() != q.Digest() || !Matches(p, q, nil) {
		t.Fatal("canonical projection differs")
	}
	q.Values[denyKey] = json.RawMessage("[]")
	if p.Digest() == q.Digest() || Matches(p, q, nil) {
		t.Fatal("changed value overlooked")
	}
	for _, s := range []string{`{"env":"text"}`, `{"env":null}`, `{"env":[]}`} {
		if _, err := Project(mustObject(t, s), nil); err == nil {
			t.Fatal("invalid env accepted")
		}
	}
	r := testRole()
	target := ClaudeTarget(&r)
	p = projected(t, `{"allowedMcpServers":[],"deniedMcpServers":[],"other":true}`)
	if !Matches(p, target, nil) || Matches(p, target, ClaudeUniverse()) {
		t.Fatal("unexpected extra-key match")
	}
	delete(p.Values, allowKey)
	if !Matches(p, target, ClaudeUniverse()) || p.Digest() != target.Digest() {
		t.Fatal("absent extra key must match")
	}
	delete(p.Values, denyKey)
	if Matches(p, target, nil) {
		t.Fatal("required key absent")
	}
}

func TestClaudeDrift(t *testing.T) {
	r := testRole()
	r.Requirements.MCP.Deny = []MCPEntry{{ID: "a", Name: "a"}, {ID: "b", Name: "b"}, {ID: "c", Name: "b"}}
	target := ClaudeTarget(&r)
	for _, tc := range []struct {
		name, input string
		categories  []string
		count       int
	}{
		{"unowned", `{"deniedMcpServers":[{"serverName":"a"},{"serverName":"b"},{"serverName":"b"}],"allowedMcpServers":false,"env":{"OTEL_METRICS_EXPORTER":1},"x":0}`, nil, 0},
		{"missing", `{}`, []string{"key_missing"}, 1},
		{"string", `{"deniedMcpServers":"x"}`, []string{"value_invalid"}, 1},
		{"null", `{"deniedMcpServers":null}`, []string{"value_invalid"}, 1},
		{"invalid item", `{"deniedMcpServers":[{},null]}`, []string{"value_invalid"}, 1},
		{"order", `{"deniedMcpServers":[{"serverName":"b"},{"serverName":"a"},{"serverName":"b"}]}`, []string{"order_changed"}, 1},
		{"extra", `{"deniedMcpServers":[{"serverName":"b"},{"serverName":"b"},{"serverName":"a"},{}]}`, []string{"mcp_added"}, 1},
		{"removed", `{"deniedMcpServers":[]}`, []string{"mcp_removed"}, 3},
		{"multiset", `{"deniedMcpServers":[{"serverName":"a"},{"serverName":"a"},{"serverName":"b"}]}`, []string{"mcp_added", "mcp_removed"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := ClaudeDrift(projected(t, tc.input), target)
			if !slices.Equal(d.Categories, tc.categories) || d.Count != tc.count {
				t.Fatalf("wrong drift categories or count %d", d.Count)
			}
		})
	}
	r.Requirements.Usage.ClaudeCodeMetrics = true
	target = ClaudeTarget(&r)
	p := ClaudeTarget(&r)
	p.Values["env.OTEL_METRICS_EXPORTER"] = json.RawMessage(`"changed"`)
	d := ClaudeDrift(p, target)
	if d.Count != 1 || !slices.Equal(d.Categories, []string{"telemetry_changed"}) {
		t.Fatal("env change overlooked")
	}
	delete(p.Values, "env.CLAUDE_CODE_ENABLE_TELEMETRY")
	p.Values[denyKey] = json.RawMessage("true")
	d = ClaudeDrift(p, target)
	if d.Count != 3 || !slices.Equal(d.Categories, []string{"telemetry_changed", "key_missing", "value_invalid"}) {
		t.Fatal("wrong mixed drift order or count")
	}
}

func TestTargetDigest(t *testing.T) {
	pub, priv := newKeys(t)
	e, role := testEnvelope(t, pub)
	_, signed, _, err := IssueEnvelope(priv, e)
	if err != nil {
		t.Fatal(err)
	}
	v, err := OpenBundle(bundleBytes(t, signed, role), pub)
	if err != nil || CheckBundle(&v, e.MachineID, Watermark{}, testTime()) != nil {
		t.Fatal("invalid fixture")
	}
	body, err := RoleFileBytes(v)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[FileID]string{FileClaudeSettings: ClaudeTarget(v.Role).Digest(), FileRole: Digest(body)} {
		if got, err := TargetDigest(v, id); err != nil || got != want {
			t.Fatalf("%s: %s, %v", id, got, err)
		}
	}
	for _, id := range []FileID{"unknown", FileCodexRequirements} {
		if _, err := TargetDigest(v, id); err == nil {
			t.Fatalf("accepted %s", id)
		}
	}
}

func TestRoleFile(t *testing.T) {
	pub, priv := newKeys(t)
	e, role := testEnvelope(t, pub)
	_, s, _, err := IssueEnvelope(priv, e)
	if err != nil {
		t.Fatal("fixture issue failed")
	}
	v, err := OpenBundle(bundleBytes(t, s, role), pub)
	if err != nil || CheckBundle(&v, e.MachineID, Watermark{}, testTime()) != nil {
		t.Fatal("fixture check failed")
	}
	want, err := RoleFileBytes(v)
	if err != nil || !bytes.HasSuffix(want, []byte("}\n")) {
		t.Fatal("role file encoding failed")
	}
	var f RoleFile
	offline := RoleFileOffline{true, "refuse", "keep_restrictions_drop_grants"}
	if decodeStrict(want, &f) != nil || f.Schema != RoleFileSchema || f.MachineID != e.MachineID ||
		f.IssueRevision != e.IssueRevision || f.IssuedAt != e.IssuedAt || f.ExpiresAt != e.ExpiresAt ||
		f.RoleDigest != e.RoleDigest || f.Offline != offline || !bytes.Equal(f.Role, role) {
		t.Fatal("role file fields differ")
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, want, "", "    ") != nil {
		t.Fatal("cannot indent fixture")
	}
	f.IssueRevision++
	for _, tc := range []struct {
		data   []byte
		status string
	}{
		{want, "matches"},
		{pretty.Bytes(), "format_only"},
		{bytes.Replace(want, []byte(`"schema":"ai-role/v1","role":"client"`), []byte(`"role":"client","schema":"ai-role/v1"`), 1), "format_only"},
		{jsonBytes(t, f), "drifted"},
		{bytes.Replace(want, []byte(`"claude_code_metrics":false`), nil, 1), "drifted"},
		{bytes.Replace(want, []byte(`"allow":null,`), nil, 1), "drifted"},
		{[]byte("{"), "parse_failed"},
		{append([]byte(`{"extra":1,`), want[1:]...), "parse_failed"},
	} {
		if got := RoleFileContent(tc.data, want); got != tc.status {
			t.Errorf("got %s, want %s", got, tc.status)
		}
	}
	if b, err := RoleFileBytes(Verified{}); err != nil || b != nil {
		t.Fatal("revocation must not render a file")
	}
}
