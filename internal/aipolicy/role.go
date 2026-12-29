package aipolicy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
)

const (
	RoleSchema    = "ai-role/v1"
	MaxRoleBytes  = 32 << 10
	MaxDraftBytes = 256 << 10
)

type Role struct {
	Schema       string       `json:"schema"`
	Role         string       `json:"role"`
	Revision     int64        `json:"revision"`
	Duties       []string     `json:"duties"`
	Tools        []string     `json:"tools"`
	Guidance     Guidance     `json:"guidance"`
	Requirements Requirements `json:"requirements"`
}

type Guidance struct {
	Allowed          []string `json:"allowed"`
	Forbidden        []string `json:"forbidden"`
	ApprovalRequired []string `json:"approval_required"`
}

type Requirements struct {
	MCP   MCP   `json:"mcp"`
	Usage Usage `json:"usage"`
}

type MCP struct {
	// A nil pointer leaves the allowlist unowned. An empty list allows no server.
	Allow *[]MCPEntry `json:"allow"`
	Deny  []MCPEntry  `json:"deny"`
}

type MCPEntry struct {
	ID      string   `json:"id"`
	Name    string   `json:"name,omitempty"`
	URL     string   `json:"url,omitempty"`
	Command []string `json:"command,omitempty"`
}

type Usage struct {
	ClaudeCodeMetrics bool `json:"claude_code_metrics"`
}

func roleError(path string) error {
	return &Error{Code: CodeRoleInvalid, Path: path}
}

// DecodeDraft validates operator input and normalizes lists before publishing.
func DecodeDraft(b []byte) (Role, error) {
	// encoding/json silently accepts null for integer and boolean fields.
	// Distinguish omitted draft defaults from explicit nulls.
	var draft struct {
		Role
		Revision     json.RawMessage `json:"revision"`
		Requirements struct {
			MCP   MCP `json:"mcp"`
			Usage struct {
				Metrics *bool `json:"claude_code_metrics"`
			} `json:"usage"`
		} `json:"requirements"`
	}
	draft.Requirements.Usage.Metrics = new(bool)
	if len(b) > MaxDraftBytes || decodeStrict(b, &draft) != nil || draft.Requirements.Usage.Metrics == nil {
		return Role{}, roleError("")
	}
	if draft.Revision != nil {
		var revision *int64
		if json.Unmarshal(draft.Revision, &revision) != nil || revision == nil || *revision != 0 {
			return Role{}, roleError("revision")
		}
	}
	draft.Role.Requirements.MCP = draft.Requirements.MCP
	draft.Role.Requirements.Usage.ClaudeCodeMetrics = *draft.Requirements.Usage.Metrics
	r, _, err := canonicalRole(draft.Role, true)
	return r, err
}

// Canonical validates a published role and returns its canonical JSON.
func Canonical(r Role) ([]byte, error) {
	_, data, err := canonicalRole(r, false)
	return data, err
}

func canonicalRole(r Role, draft bool) (Role, []byte, error) {
	if err := validateRole(r, draft); err != nil {
		return Role{}, nil, err
	}
	r = normalizeRole(r)
	b, err := json.Marshal(r)
	if err != nil || len(b) > MaxRoleBytes {
		return Role{}, nil, roleError("")
	}
	return r, b, nil
}

// ParseCanonical only accepts the exact encoding of a published role.
func ParseCanonical(b []byte) (Role, error) {
	var r Role
	if len(b) > MaxRoleBytes || decodeStrict(b, &r) != nil {
		return Role{}, roleError("")
	}
	canonical, err := Canonical(r)
	if err != nil {
		return Role{}, err
	}
	if !bytes.Equal(b, canonical) {
		return Role{}, roleError("")
	}
	return r, nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func normalizeRole(r Role) Role {
	r.Duties = nonNil(r.Duties)
	r.Tools = slices.Clone(nonNil(r.Tools))
	slices.Sort(r.Tools)
	r.Guidance.Allowed = nonNil(r.Guidance.Allowed)
	r.Guidance.Forbidden = nonNil(r.Guidance.Forbidden)
	r.Guidance.ApprovalRequired = nonNil(r.Guidance.ApprovalRequired)
	mcp := &r.Requirements.MCP
	if mcp.Allow != nil {
		allow := nonNil(*mcp.Allow)
		mcp.Allow = &allow
	}
	mcp.Deny = nonNil(mcp.Deny)
	return r
}

func validateRole(r Role, draft bool) error {
	if r.Schema != RoleSchema {
		return roleError("schema")
	}
	if !validName(r.Role) {
		return roleError("role")
	}
	if !draft && r.Revision < 1 {
		return roleError("revision")
	}
	tools := Tools()
	if err := checkList("duties", r.Duties, 32, validText); err != nil {
		return err
	}
	if err := checkList("tools", r.Tools, 16, func(s string) bool { return slices.Contains(tools, s) }); err != nil {
		return err
	}
	if err := checkList("guidance.allowed", r.Guidance.Allowed, 32, validText); err != nil {
		return err
	}
	if err := checkList("guidance.forbidden", r.Guidance.Forbidden, 32, validText); err != nil {
		return err
	}
	if err := checkList("guidance.approval_required", r.Guidance.ApprovalRequired, 32, validText); err != nil {
		return err
	}
	mcp := r.Requirements.MCP
	ids := make(map[string]bool)
	if mcp.Allow != nil {
		if err := checkEntries("requirements.mcp.allow", *mcp.Allow, true, ids); err != nil {
			return err
		}
	}
	return checkEntries("requirements.mcp.deny", mcp.Deny, false, ids)
}

func indexed(path string, i int) string {
	return path + "[" + strconv.Itoa(i) + "]"
}

func checkList(path string, list []string, max int, valid func(string) bool) error {
	if len(list) > max {
		return roleError(path)
	}
	seen := make(map[string]bool, len(list))
	for i, s := range list {
		if seen[s] || !valid(s) {
			return roleError(indexed(path, i))
		}
		seen[s] = true
	}
	return nil
}

func checkEntries(path string, list []MCPEntry, allow bool, ids map[string]bool) error {
	if len(list) > 64 {
		return roleError(path)
	}
	for i, entry := range list {
		base := indexed(path, i)
		if !validName(entry.ID) || ids[entry.ID] {
			return roleError(base + ".id")
		}
		ids[entry.ID] = true
		if allow && entry.Name != "" {
			return roleError(base + ".name")
		}
		fields := 0
		if entry.Name != "" {
			fields++
		}
		if entry.URL != "" {
			fields++
		}
		if entry.Command != nil {
			fields++
		}
		switch {
		case fields != 1:
			return roleError(base)
		case entry.Name != "" && !validServerName(entry.Name):
			return roleError(base + ".name")
		case entry.URL != "" && !validURL(entry.URL):
			return roleError(base + ".url")
		case entry.Command != nil && !validCommand(entry.Command):
			return roleError(base + ".command")
		}
	}
	return nil
}

// Digest returns the SHA-256 document digest in wire format.
func Digest(b []byte) string {
	hash := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(hash[:])
}

// SameContent compares normalized role content independently of revision.
func SameContent(a, b Role) bool {
	a.Revision, b.Revision = 0, 0
	left, _ := json.Marshal(normalizeRole(a))
	right, _ := json.Marshal(normalizeRole(b))
	return bytes.Equal(left, right)
}

type ListDiff struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

type RoleDiff struct {
	Duties           ListDiff `json:"duties"`
	Tools            ListDiff `json:"tools"`
	Allowed          ListDiff `json:"allowed"`
	Forbidden        ListDiff `json:"forbidden"`
	ApprovalRequired ListDiff `json:"approval_required"`
	MCPAllow         ListDiff `json:"mcp_allow"`
	MCPDeny          ListDiff `json:"mcp_deny"`
	AllowlistChanged bool     `json:"allowlist_changed"`
	MetricsChanged   bool     `json:"metrics_changed"`
}

// Diff reports additions and removals in the order of their source lists.
func Diff(old, new Role) RoleDiff {
	a, b := old.Requirements, new.Requirements
	return RoleDiff{
		Duties:           listDiff(old.Duties, new.Duties),
		Tools:            listDiff(old.Tools, new.Tools),
		Allowed:          listDiff(old.Guidance.Allowed, new.Guidance.Allowed),
		Forbidden:        listDiff(old.Guidance.Forbidden, new.Guidance.Forbidden),
		ApprovalRequired: listDiff(old.Guidance.ApprovalRequired, new.Guidance.ApprovalRequired),
		MCPAllow:         listDiff(entryStrings(a.MCP.Allow), entryStrings(b.MCP.Allow)),
		MCPDeny:          listDiff(entryStrings(&a.MCP.Deny), entryStrings(&b.MCP.Deny)),
		AllowlistChanged: (a.MCP.Allow == nil) != (b.MCP.Allow == nil),
		MetricsChanged:   a.Usage.ClaudeCodeMetrics != b.Usage.ClaudeCodeMetrics,
	}
}

func entryStrings(entries *[]MCPEntry) []string {
	if entries == nil {
		return nil
	}
	out := make([]string, len(*entries))
	for i, entry := range *entries {
		b, _ := json.Marshal(entry)
		out[i] = string(b)
	}
	return out
}

func listDiff(old, new []string) ListDiff {
	d := ListDiff{Added: []string{}, Removed: []string{}}
	for _, s := range new {
		if !slices.Contains(old, s) {
			d.Added = append(d.Added, s)
		}
	}
	for _, s := range old {
		if !slices.Contains(new, s) {
			d.Removed = append(d.Removed, s)
		}
	}
	return d
}
