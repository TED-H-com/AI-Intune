package aipolicy

import (
	"errors"
	"slices"
	"strings"
)

// CodexServers maps MCP ids to their required identities.
type CodexServers map[string]CodexIdentity

type CodexIdentity struct {
	URL        string
	Executable string
	Args       []string
}

// CodexExpectation reports whether an allowlist can express the role exactly.
func CodexExpectation(r *Role) (CodexServers, bool) {
	if r == nil || r.Requirements.MCP.Allow == nil || len(r.Requirements.MCP.Deny) > 0 {
		return nil, false
	}
	servers := make(CodexServers)
	for _, entry := range *r.Requirements.MCP.Allow {
		switch {
		case strings.Contains(entry.URL, "*"):
			return nil, false
		case entry.URL != "":
			servers[entry.ID] = CodexIdentity{URL: entry.URL}
		case len(entry.Command) > 0:
			servers[entry.ID] = CodexIdentity{Executable: entry.Command[0], Args: slices.Clone(entry.Command[1:])}
		default:
			return nil, false
		}
	}
	return servers, true
}

// CodexContent checks administrator-supplied requirements without changing them.
func CodexContent(file []byte, r *Role) string {
	want, ok := CodexExpectation(r)
	if !ok {
		return "unsupported"
	}
	if file == nil {
		return "not_enforced"
	}
	doc, err := parseTOMLSubset(file)
	if errors.Is(err, errUnsupportedSyntax) {
		return "unsupported_syntax"
	}
	if err != nil {
		return "parse_failed"
	}
	servers, ok := doc["mcp_servers"].(map[string]any)
	if !ok {
		return "not_enforced"
	}
	if len(servers) != len(want) {
		return "drifted"
	}
	for id, expected := range want {
		server, _ := servers[id].(map[string]any)
		got, ok := readIdentity(server["identity"])
		if !ok || got.URL != expected.URL || got.Executable != expected.Executable || !slices.Equal(got.Args, expected.Args) {
			return "drifted"
		}
	}
	return "matches"
}

func readIdentity(value any) (CodexIdentity, bool) {
	identity, _ := value.(map[string]any)
	if len(identity) != 1 {
		return CodexIdentity{}, false
	}
	if url, ok := identity["url"].(string); ok {
		return CodexIdentity{URL: url}, true
	}
	if command, ok := identity["command"].(string); ok {
		return CodexIdentity{Executable: command}, true
	}
	command, _ := identity["command"].(map[string]any)
	executable, ok := command["executable"].(string)
	if !ok {
		return CodexIdentity{}, false
	}
	got := CodexIdentity{Executable: executable}
	args, ok := command["args"].([]any)
	if !ok || len(command) != 2 {
		return CodexIdentity{}, false
	}
	for _, arg := range args {
		item, _ := arg.(map[string]any)
		value, ok := item["value"].(string)
		if len(item) != 2 || item["match"] != "exact" || !ok {
			return CodexIdentity{}, false
		}
		got.Args = append(got.Args, value)
	}
	return got, true
}
