package aipolicy

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func mustObject(t *testing.T, input string) *Object {
	t.Helper()
	doc, err := ParseObject([]byte(input))
	if err != nil {
		t.Fatal("valid settings object refused")
	}
	return doc
}

func checkOrder(t *testing.T, doc *Object, keys ...string) {
	t.Helper()
	got := make([]string, len(doc.Members))
	for i, m := range doc.Members {
		got[i] = m.Key
	}
	if !slices.Equal(got, keys) {
		t.Fatal("member order differs")
	}
}

func TestOrderedObject(t *testing.T) {
	doc := mustObject(t, `{"z-key": [ 1, 2 ],"A":{"x":1},"a b":false}`)
	checkOrder(t, doc, "z-key", "A", "a b")
	if v, ok := doc.Get("z-key"); !ok || string(v) != "[ 1, 2 ]" {
		t.Fatal("raw value changed")
	}
	doc.Set("A", json.RawMessage(`{ "y" : 2 }`))
	doc.Set("new", json.RawMessage(" [ 3 ] "))
	if v, _ := doc.Get("A"); string(v) != `{"y":2}` {
		t.Fatal("replacement was not compact")
	}
	if !doc.Delete("a b") || doc.Delete("a b") {
		t.Fatal("wrong deletion status")
	}
	checkOrder(t, doc, "z-key", "A", "new")
	b, err := doc.Bytes()
	if err != nil || string(b) != `{
  "z-key": [
    1,
    2
  ],
  "A": {
    "y": 2
  },
  "new": [
    3
  ]
}
` {
		t.Fatal("rendered order, indentation or final newline differs")
	}
	checkOrder(t, mustObject(t, string(b)), "z-key", "A", "new")
	for _, input := range []string{`{"x":1,"x":2}`, `{"x":[{"y":1,"\u0079":2}]}`, `[]`, `null`, `42`,
		`{"x":1}x`, `{} {}`, `{"x":1`, "{\"x\":\"\xff\"}"} {
		_, err := ParseObject([]byte(input))
		requireError(t, err, "", "")
	}
}

func TestMergeOwned(t *testing.T) {
	doc := mustObject(t, `{"user":1,"deniedMcpServers":true,"second":2,"env":{"X":"keep","OTEL_METRICS_EXPORTER":"old","Y":0},"last":[1]}`)
	r := testRole()
	r.Requirements = Requirements{MCP: MCP{Allow: &[]MCPEntry{}}, Usage: Usage{ClaudeCodeMetrics: true}}
	target := ClaudeTarget(&r)
	if err := MergeOwned(doc, target, nil); err != nil {
		t.Fatal("merge failed")
	}
	checkOrder(t, doc, "user", "deniedMcpServers", "second", "env", "last", "allowedMcpServers")
	envRaw, _ := doc.Get("env")
	env := mustObject(t, string(envRaw))
	checkOrder(t, env, "X", "OTEL_METRICS_EXPORTER", "Y", "CLAUDE_CODE_ENABLE_TELEMETRY",
		"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", "OTEL_METRICS_INCLUDE_ACCOUNT_UUID", "OTEL_METRICS_INCLUDE_REPOSITORY")
	p, err := Project(doc, target.Keys)
	if err != nil || !Matches(p, target, nil) {
		t.Fatal("owned keys differ after merge")
	}
	before, _ := doc.Bytes()
	if MergeOwned(doc, target, target.Keys) != nil {
		t.Fatal("repeat merge failed")
	}
	after, _ := doc.Bytes()
	if !bytes.Equal(before, after) {
		t.Fatal("merge should be idempotent")
	}

	if MergeOwned(doc, ClaudeTarget(nil), target.Keys) != nil {
		t.Fatal("revocation merge failed")
	}
	checkOrder(t, doc, "user", "second", "env", "last")
	envRaw, _ = doc.Get("env")
	if string(envRaw) != `{"X":"keep","Y":0}` {
		t.Fatal("user env content changed")
	}
	if raw, _ := doc.Get("last"); string(raw) != "[1]" {
		t.Fatal("user value changed")
	}

	doc = mustObject(t, `{"x":true}`)
	if MergeOwned(doc, target, nil) != nil {
		t.Fatal("initial merge failed")
	}
	checkOrder(t, doc, "x", "allowedMcpServers", "deniedMcpServers", "env")
	r.Requirements = Requirements{}
	if MergeOwned(doc, ClaudeTarget(&r), target.Keys) != nil {
		t.Fatal("ownership change failed")
	}
	checkOrder(t, doc, "x", "deniedMcpServers")
	doc = mustObject(t, `{"env":{}}`)
	if MergeOwned(doc, ClaudeTarget(nil), target.Keys) != nil {
		t.Fatal("empty env merge failed")
	}
	checkOrder(t, doc, "env")
	if MergeOwned(mustObject(t, `{"env":false}`), target, nil) == nil {
		t.Fatal("non-object env accepted")
	}
}
