package aipolicy

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

const (
	allowKey = "allowedMcpServers"
	denyKey  = "deniedMcpServers"
)

var metricsSettings = []struct{ path, value string }{
	{"env.CLAUDE_CODE_ENABLE_TELEMETRY", "1"},
	{"env.OTEL_METRICS_EXPORTER", "otlp"},
	{"env.OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "http/json"},
	{"env.OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "http://" + UsageReceiverAddr + UsageReceiverPath},
	{"env.OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE", "delta"},
	{"env.OTEL_METRICS_INCLUDE_ACCOUNT_UUID", "false"},
	{"env.OTEL_METRICS_INCLUDE_REPOSITORY", "false"},
}

// Projection stores paths in policy order and canonical values for present keys.
// A path in Keys with no entry in Values denotes absence.
type Projection struct {
	Keys   []string
	Values map[string]json.RawMessage
}

func ClaudeUniverse() []string {
	keys := []string{allowKey, denyKey}
	for _, setting := range metricsSettings {
		keys = append(keys, setting.path)
	}
	return keys
}

// ClaudeTarget derives all owned paths and their values from a role.
func ClaudeTarget(r *Role) Projection {
	t := Projection{Keys: []string{}, Values: make(map[string]json.RawMessage)}
	if r == nil {
		return t
	}
	mcp := r.Requirements.MCP
	if mcp.Allow != nil {
		t.Keys = append(t.Keys, allowKey)
		t.Values[allowKey] = claudeServers(*mcp.Allow)
	}
	t.Keys = append(t.Keys, denyKey)
	t.Values[denyKey] = claudeServers(mcp.Deny)
	if r.Requirements.Usage.ClaudeCodeMetrics {
		for _, setting := range metricsSettings {
			t.Keys = append(t.Keys, setting.path)
			t.Values[setting.path], _ = json.Marshal(setting.value)
		}
	}
	return t
}

func claudeServers(entries []MCPEntry) json.RawMessage {
	servers := make([]map[string]any, len(entries))
	for i, entry := range entries {
		switch {
		case entry.Name != "":
			servers[i] = map[string]any{"serverName": entry.Name}
		case entry.URL != "":
			servers[i] = map[string]any{"serverUrl": entry.URL}
		default:
			servers[i] = map[string]any{"serverCommand": entry.Command}
		}
	}
	b, _ := json.Marshal(servers)
	return b
}

func envObject(doc *Object) (*Object, error) {
	if raw, ok := doc.Get("env"); ok {
		return ParseObject(raw)
	}
	return &Object{}, nil
}

func canonicalValue(raw json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if dec.Decode(&value) != nil {
		return nil, &Error{}
	}
	b, err := json.Marshal(value)
	if err != nil {
		return nil, &Error{}
	}
	return b, nil
}

// Project reads only the requested paths, preserving the spelling of numbers.
func Project(doc *Object, keys []string) (Projection, error) {
	env, err := envObject(doc)
	if err != nil {
		return Projection{}, err
	}
	p := Projection{Keys: slices.Clone(keys), Values: make(map[string]json.RawMessage)}
	for _, path := range keys {
		obj, key := doc, path
		if name, ok := strings.CutPrefix(path, "env."); ok {
			obj, key = env, name
		}
		if raw, ok := obj.Get(key); ok {
			p.Values[path], err = canonicalValue(raw)
			if err != nil {
				return Projection{}, err
			}
		}
	}
	return p, nil
}

// Digest hashes the nested JSON object formed from present keys only.
func (p Projection) Digest() string {
	root := make(map[string]any)
	env := make(map[string]json.RawMessage)
	for _, path := range p.Keys {
		value, present := p.Values[path]
		if !present {
			continue
		}
		if name, ok := strings.CutPrefix(path, "env."); ok {
			env[name] = value
		} else {
			root[path] = value
		}
	}
	if len(env) > 0 {
		root["env"] = env
	}
	b, _ := json.Marshal(root)
	return Digest(b)
}

// Matches also requires the absence of any extra path no longer owned.
func Matches(p, t Projection, extra []string) bool {
	for _, key := range t.Keys {
		got, present := p.Values[key]
		want, required := t.Values[key]
		if present != required || !bytes.Equal(got, want) {
			return false
		}
	}
	for _, key := range extra {
		if _, present := p.Values[key]; present && !slices.Contains(t.Keys, key) {
			return false
		}
	}
	return true
}

type Drift struct {
	Categories []string `json:"categories"`
	Count      int      `json:"count"`
}

// ClaudeDrift compares only currently owned keys, counting differing entries.
func ClaudeDrift(p, t Projection) Drift {
	counts := make(map[string]int)
	for _, key := range t.Keys {
		got, present := p.Values[key]
		want := t.Values[key]
		switch {
		case !present:
			counts["key_missing"]++
		case strings.HasPrefix(key, "env."):
			if !bytes.Equal(got, want) {
				counts["telemetry_changed"]++
			}
		default:
			countServerDrift(counts, got, want)
		}
	}
	d := Drift{Categories: []string{}}
	for _, category := range []string{"mcp_added", "mcp_removed", "order_changed", "telemetry_changed", "key_missing", "value_invalid"} {
		if n := counts[category]; n > 0 {
			d.Categories = append(d.Categories, category)
			d.Count += n
		}
	}
	return d
}

// Both projections already contain canonical JSON, including array elements.
func countServerDrift(counts map[string]int, got, want json.RawMessage) {
	var actual, expected []json.RawMessage
	if json.Unmarshal(got, &actual) != nil || actual == nil {
		counts["value_invalid"]++
		return
	}
	delta := make(map[string]int)
	for _, element := range actual {
		if element[0] != '{' {
			counts["value_invalid"]++
			return
		}
		delta[string(element)]++
	}
	if bytes.Equal(got, want) {
		return
	}
	if json.Unmarshal(want, &expected) != nil {
		counts["value_invalid"]++
		return
	}
	for _, element := range expected {
		delta[string(element)]--
	}
	same := true
	for _, n := range delta {
		switch {
		case n > 0:
			counts["mcp_added"] += n
			same = false
		case n < 0:
			counts["mcp_removed"] -= n
			same = false
		}
	}
	if same {
		counts["order_changed"]++
	}
}

// MergeOwned replaces members in place and appends new ones in projection order.
func MergeOwned(doc *Object, t Projection, prevOwned []string) error {
	env, err := envObject(doc)
	if err != nil {
		return err
	}
	envChanged := false
	for _, path := range t.Keys {
		value, present := t.Values[path]
		if name, ok := strings.CutPrefix(path, "env."); ok {
			if present {
				env.Set(name, value)
				envChanged = true
			} else if env.Delete(name) {
				envChanged = true
			}
		} else if present {
			doc.Set(path, value)
		} else {
			doc.Delete(path)
		}
	}
	for _, path := range prevOwned {
		if slices.Contains(t.Keys, path) {
			continue
		}
		if name, ok := strings.CutPrefix(path, "env."); ok {
			if env.Delete(name) {
				envChanged = true
			}
		} else {
			doc.Delete(path)
		}
	}
	if envChanged {
		if len(env.Members) == 0 {
			doc.Delete("env")
		} else {
			value, err := env.Bytes()
			if err != nil {
				return err
			}
			doc.Set("env", value)
		}
	}
	return nil
}

const RoleFileSchema = "clawctl-ai-role-file/v1"

type RoleFileOffline struct {
	KeepLastGood        bool   `json:"keep_last_good"`
	ApprovalRequiredOps string `json:"approval_required_ops"`
	OnExpiry            string `json:"on_expiry"`
}

type RoleFile struct {
	Schema        string          `json:"schema"`
	MachineID     string          `json:"machine_id"`
	IssueRevision int64           `json:"issue_revision"`
	IssuedAt      string          `json:"issued_at"`
	ExpiresAt     string          `json:"expires_at"`
	RoleDigest    string          `json:"role_digest"`
	Offline       RoleFileOffline `json:"offline"`
	Role          json.RawMessage `json:"role"`
}

// RoleFileBytes renders the complete owned file for an accepted assignment.
func RoleFileBytes(v Verified) ([]byte, error) {
	if v.Role == nil {
		return nil, nil
	}
	e := v.Envelope
	file := RoleFile{
		Schema:        RoleFileSchema,
		MachineID:     e.MachineID,
		IssueRevision: e.IssueRevision,
		IssuedAt:      e.IssuedAt,
		ExpiresAt:     e.ExpiresAt,
		RoleDigest:    e.RoleDigest,
		Offline: RoleFileOffline{
			KeepLastGood:        true,
			ApprovalRequiredOps: "refuse",
			OnExpiry:            "keep_restrictions_drop_grants",
		},
		Role: v.RoleBytes,
	}
	b, err := json.Marshal(file)
	if err != nil {
		return nil, roleError("")
	}
	return append(b, '\n'), nil
}

// TargetDigest is the projection_digest recorded after writing an assignment.
func TargetDigest(v Verified, id FileID) (string, error) {
	target, ok := TargetByID(id)
	if !ok || !target.Writable() {
		return "", roleError("")
	}
	if target.Mode == ModeOwnedKeys {
		return ClaudeTarget(v.Role).Digest(), nil
	}
	body, err := RoleFileBytes(v)
	if err != nil {
		return "", err
	}
	return Digest(body), nil
}

// RoleFileContent distinguishes formatting changes from changes to owned data.
func RoleFileContent(file, want []byte) string {
	if bytes.Equal(file, want) {
		return "matches"
	}
	var f RoleFile
	if decodeStrict(file, &f) != nil {
		return "parse_failed"
	}
	// RawMessage retains the role's key order. Compare it as JSON before
	// restoring that order, so omitted fields cannot acquire zero values.
	var expected RoleFile
	if json.Unmarshal(want, &expected) != nil {
		return "drifted"
	}
	actualRole, actualErr := canonicalValue(f.Role)
	expectedRole, expectedErr := canonicalValue(expected.Role)
	if actualErr != nil || expectedErr != nil || !bytes.Equal(actualRole, expectedRole) {
		return "drifted"
	}
	f.Role = expected.Role
	b, err := json.Marshal(f)
	if err == nil && bytes.Equal(append(b, '\n'), want) {
		return "format_only"
	}
	return "drifted"
}
