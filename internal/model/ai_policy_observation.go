package model

import (
	"regexp"
	"slices"
	"time"
)

const (
	AIFileRestoreJobKind    = "ai-file-restore"
	AIFileRestoreCapability = "ai_file_restore_v1"
)

// Policy helper installation states relayed in ai_policy_apply.
const (
	AIHelperInstalled      = "installed"
	AIHelperNotInstalled   = "not_installed"
	AIHelperConfigUnusable = "config_unusable"
)

// AIFileIDs are the managed AI policy files, in policy order.
var AIFileIDs = []string{"claude-code/managed-settings", "codex/requirements", "clawctl/ai-role"}

// AIHelperStates are the states of an ai-policy-status/v2 document.
var AIHelperStates = []string{"applied", "partial", "expired", "monitor_only", "disabled", "rejected", "no_bundle"}

// AIHelperFileResults are the per-file results of an ai-policy-status/v2 document.
var AIHelperFileResults = []string{
	"applied", "adopted", "out_of_date", "takeover_required", "drifted", "removed", "clear",
	"symlink", "alias", "not_regular", "too_large", "unsafe_permissions", "unreadable",
	"parse_failed", "write_failed", "concurrent_change",
}

// AIPathStates are the states of one managed path.
var AIPathStates = []string{"regular", "absent", "symlink", "alias", "not_regular", "too_large", "unreadable", "unsafe_permissions"}

// AIDriftCategories and AISecretCategories are in report order.
var (
	AIDriftCategories  = []string{"mcp_added", "mcp_removed", "order_changed", "telemetry_changed", "key_missing", "value_invalid"}
	AISecretCategories = []string{"private_key", "token_prefix", "bearer", "jwt", "aws_key"}
)

var (
	aiKeyIDPattern      = regexp.MustCompile(`^aip1-[0-9a-f]{16}$`)
	aiMachinePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	aiVersionPattern    = regexp.MustCompile(`^ver:[0-9a-f]{32}$`)
	aiCheckTokenPattern = regexp.MustCompile(`^ct:[0-9a-f]{24}$`)
)

// AIPolicyApply relays the policy helper's state on this machine
// (observation ai_policy_apply). Helper is not_installed when the helper
// config is absent, config_unusable when it exists but cannot be used, and
// installed otherwise. Except for not_installed, exactly one of Status and
// StatusState is set: Status is the helper's status document, StatusState
// the state of status.json when it cannot be relayed (a path state other
// than regular, or "invalid").
type AIPolicyApply struct {
	Helper      string          `json:"helper"`
	Status      *AIHelperStatus `json:"status,omitempty"`
	StatusState string          `json:"status_state,omitempty"`
}

// AIHelperStatus is the helper's ai-policy-status/v2 document.
type AIHelperStatus struct {
	Schema         string         `json:"schema"`
	HelperVersion  string         `json:"helper_version"`
	State          string         `json:"state"`
	Error          string         `json:"error"`
	Enabled        bool           `json:"enabled"`
	KeyID          string         `json:"key_id"`
	MachineID      string         `json:"machine_id"`
	IssueRevision  int64          `json:"issue_revision"`
	EnvelopeDigest string         `json:"envelope_digest"`
	RejectedDigest string         `json:"rejected_digest"`
	CheckedAt      string         `json:"checked_at"`
	Files          []AIHelperFile `json:"files"`
}

// AIHelperFile is one writable file in a helper status document.
type AIHelperFile struct {
	FileID    string `json:"file_id"`
	Result    string `json:"result"`
	Authority string `json:"authority,omitempty"`
	Version   string `json:"version,omitempty"`
}

// AIFileCheck is the Agent's read-only check of the managed files for the
// envelope it holds (observation ai_file_check, ai-file-check/v1).
type AIFileCheck struct {
	Schema         string            `json:"schema"`
	RulesetVersion string            `json:"ruleset_version"`
	IssueRevision  int64             `json:"issue_revision"`
	EnvelopeDigest string            `json:"envelope_digest"`
	Files          []AIFileCheckFile `json:"files"`
}

// AIFileCheckFile reports one managed file. CheckToken is present only for
// a regular file. Drift is present only when an owned_keys file drifted.
type AIFileCheckFile struct {
	FileID     string       `json:"file_id"`
	PathState  string       `json:"path_state"`
	CheckToken string       `json:"check_token,omitempty"`
	Content    string       `json:"content"`
	Drift      *AIFileDrift `json:"drift,omitempty"`
	Secret     AIFileSecret `json:"secret"`
}

// AIFileDrift counts the differing entries of the keys the role owns.
type AIFileDrift struct {
	Categories []string `json:"categories"`
	Count      int      `json:"count"`
}

// AIFileSecret is the result of the fixed secret ruleset over a whole file.
// Categories and Count are present only when Status is found.
type AIFileSecret struct {
	Status     string   `json:"status"`
	Categories []string `json:"categories,omitempty"`
	Count      int      `json:"count,omitempty"`
}

// aiRegularContents and aiAbsentContents list the content values per file
// for a regular and an absent path. Any other path state is not_checked.
// An absent owned file matches a revocation; an absent Codex file enforces
// nothing unless the role cannot be expressed there.
var (
	aiRegularContents = map[string][]string{
		"claude-code/managed-settings": {"matches", "drifted", "parse_failed"},
		"codex/requirements":           {"matches", "not_enforced", "drifted", "parse_failed", "unsupported_syntax", "unsupported"},
		"clawctl/ai-role":              {"matches", "drifted", "format_only", "parse_failed"},
	}
	aiAbsentContents = map[string][]string{
		"claude-code/managed-settings": {"absent", "matches"},
		"codex/requirements":           {"not_enforced", "unsupported"},
		"clawctl/ai-role":              {"absent", "matches"},
	}
)

// Valid reports whether every field holds a value of its closed set. The
// Hub keeps the previous relay when a batch carries an invalid one.
func (a AIPolicyApply) Valid() bool {
	switch a.Helper {
	case AIHelperNotInstalled:
		return a.Status == nil && a.StatusState == ""
	case AIHelperInstalled, AIHelperConfigUnusable:
	default:
		return false
	}
	if a.Status != nil {
		return a.StatusState == "" && a.Status.Valid()
	}
	return a.StatusState == "invalid" || (a.StatusState != "regular" && slices.Contains(AIPathStates, a.StatusState))
}

// Valid reports whether s is a well-formed ai-policy-status/v2 document.
func (s AIHelperStatus) Valid() bool {
	if s.Schema != "ai-policy-status/v2" || !aiPrintable(s.HelperVersion, 64) ||
		!slices.Contains(AIHelperStates, s.State) ||
		(s.KeyID != "" && !aiKeyIDPattern.MatchString(s.KeyID)) ||
		(s.MachineID != "" && !aiMachinePattern.MatchString(s.MachineID)) ||
		s.IssueRevision < 0 || (s.IssueRevision == 0) != (s.EnvelopeDigest == "") ||
		(s.EnvelopeDigest != "" && !aiPolicyDigestPattern.MatchString(s.EnvelopeDigest)) ||
		(s.RejectedDigest != "" && !aiPolicyDigestPattern.MatchString(s.RejectedDigest)) ||
		!aiTime(s.CheckedAt) {
		return false
	}
	if s.State == "rejected" {
		if s.Error != "config_invalid" && !slices.Contains(AIPolicyRejectCodes, s.Error) {
			return false
		}
	} else if s.Error != "" || s.RejectedDigest != "" {
		return false
	}
	if s.State == "disabled" || s.State == "rejected" || s.State == "no_bundle" {
		return len(s.Files) == 0
	}
	seen := map[string]bool{}
	for _, f := range s.Files {
		if f.FileID == "codex/requirements" || !slices.Contains(AIFileIDs, f.FileID) || seen[f.FileID] ||
			!slices.Contains(AIHelperFileResults, f.Result) ||
			(f.Authority != "" && f.Authority != "created" && f.Authority != "taken_over" && f.Authority != "none") ||
			(f.Version != "" && f.Version != "absent" && !aiVersionPattern.MatchString(f.Version)) {
			return false
		}
		seen[f.FileID] = true
	}
	return true
}

// Valid reports whether c is a well-formed ai-file-check/v1 report with
// one entry per managed file in policy order.
func (c AIFileCheck) Valid() bool {
	if c.Schema != "ai-file-check/v1" || c.RulesetVersion != "ai-file-rules/1" || c.IssueRevision <= 0 ||
		!aiPolicyDigestPattern.MatchString(c.EnvelopeDigest) || len(c.Files) != len(AIFileIDs) {
		return false
	}
	for i, f := range c.Files {
		if f.FileID != AIFileIDs[i] || !f.valid() {
			return false
		}
	}
	return true
}

func (f AIFileCheckFile) valid() bool {
	if !slices.Contains(AIPathStates, f.PathState) || (f.CheckToken != "") != (f.PathState == "regular") ||
		(f.CheckToken != "" && !aiCheckTokenPattern.MatchString(f.CheckToken)) {
		return false
	}
	if !AIFileContentValid(f.FileID, f.PathState, f.Content) {
		return false
	}
	if f.Drift != nil {
		if f.FileID != "claude-code/managed-settings" || f.Content != "drifted" ||
			!aiOrderedSubset(f.Drift.Categories, AIDriftCategories) || f.Drift.Count < len(f.Drift.Categories) {
			return false
		}
	} else if f.FileID == "claude-code/managed-settings" && f.Content == "drifted" {
		return false
	}
	switch f.Secret.Status {
	case "found":
		return f.PathState == "regular" && aiOrderedSubset(f.Secret.Categories, AISecretCategories) &&
			f.Secret.Count >= len(f.Secret.Categories)
	case "none":
		return f.PathState == "regular" && f.Secret.Categories == nil && f.Secret.Count == 0
	case "not_checked":
		return f.PathState != "regular" && f.Secret.Categories == nil && f.Secret.Count == 0
	}
	return false
}

// AIFileContentValid reports whether content is a comparison result for the
// file in this path state.
func AIFileContentValid(fileID, pathState, content string) bool {
	switch pathState {
	case "regular":
		return slices.Contains(aiRegularContents[fileID], content)
	case "absent":
		return slices.Contains(aiAbsentContents[fileID], content)
	}
	return slices.Contains(AIPathStates, pathState) && content == "not_checked"
}

// aiOrderedSubset reports whether got is a non-empty subset of all, without
// repeats and in the order of all.
func aiOrderedSubset(got, all []string) bool {
	if len(got) == 0 {
		return false
	}
	next := 0
	for _, g := range got {
		i := slices.Index(all[next:], g)
		if i < 0 {
			return false
		}
		next += i + 1
	}
	return true
}

func aiPrintable(s string, maxBytes int) bool {
	if len(s) == 0 || len(s) > maxBytes {
		return false
	}
	for i := range len(s) {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func aiTime(s string) bool {
	t, err := time.Parse("2006-01-02T15:04:05Z", s)
	return err == nil && t.Format("2006-01-02T15:04:05Z") == s
}
