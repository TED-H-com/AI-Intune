package agentadapter

import "testing"

func TestVersionOutputReports(t *testing.T) {
	cases := []struct {
		name    string
		kind    string
		stdout  string
		version string
		want    bool
	}{
		{"Node prints v and the version", ExecutorKindNodeRuntime, "v24.15.0\n", "24.15.0", true},
		{"Node, another version", ExecutorKindNodeRuntime, "v24.15.1\n", "24.15.0", false},
		{"Node, the version without v", ExecutorKindNodeRuntime, "24.15.0\n", "24.15.0", false},
		{"Node, a second line", ExecutorKindNodeRuntime, "v24.15.0\nwarning\n", "24.15.0", false},

		{"Claude Code prints the version first", ExecutorKindClaudeCode, "2.1.353 (Claude Code)\n", "2.1.353", true},
		{"Claude Code after blank lines", ExecutorKindClaudeCode, "\n \n2.1.353 (Claude Code)\n", "2.1.353", true},
		{"Claude Code, another version", ExecutorKindClaudeCode, "2.1.354 (Claude Code)\n", "2.1.353", false},
		{"Claude Code, the version not first", ExecutorKindClaudeCode, "Claude Code 2.1.353\n", "2.1.353", false},
		{"Claude Code, a longer version that starts the same", ExecutorKindClaudeCode, "2.1.3530 (Claude Code)\n", "2.1.353", false},

		{"Codex prints the version last", ExecutorKindCodex, "codex-cli 0.155.1\n", "0.155.1", true},
		{"Codex, only the first line counts", ExecutorKindCodex, "codex-cli 0.155.1\nupdate available 0.156.0\n", "0.156.0", false},
		{"Codex, a word after the version", ExecutorKindCodex, "0.155.1 trailing\n", "0.155.1", false},
		{"Codex, another version", ExecutorKindCodex, "codex-cli 0.155.2\n", "0.155.1", false},

		{"Grok prints its name, then the version", ExecutorKindGrok, "\n\ngrok 1.0.40 (eb1a2256660d) [stable]\n", "1.0.40", true},
		{"Grok, name and version swapped", ExecutorKindGrok, "1.0.40 grok\n", "1.0.40", false},
		{"Grok, another program's name", ExecutorKindGrok, "grokx 1.0.40\n", "1.0.40", false},
		{"Grok, another version", ExecutorKindGrok, "grok 1.0.41 (eb1a2256660d) [stable]\n", "1.0.40", false},
		{"Grok, the name alone", ExecutorKindGrok, "grok\n", "1.0.40", false},
		{"Grok, the version further along the line", ExecutorKindGrok, "grok 1.0.41 (replaces 1.0.40)\n", "1.0.40", false},

		{"Antigravity prints the version alone", ExecutorKindAntigravity, "1.2.2\n", "1.2.2", true},
		{"Antigravity with Windows line ends", ExecutorKindAntigravity, "\r\n1.2.2\r\n", "1.2.2", true},
		{"Antigravity, a word before the version", ExecutorKindAntigravity, "agy 1.2.2\n", "1.2.2", false},
		{"Antigravity, a word after the version", ExecutorKindAntigravity, "1.2.2 beta\n", "1.2.2", false},
		{"Antigravity, only the first line counts", ExecutorKindAntigravity, "1.2.3\n1.2.2\n", "1.2.2", false},

		{"no output", ExecutorKindCodex, "", "0.155.1", false},
		{"blank output", ExecutorKindAntigravity, " \n\t\n", "1.2.2", false},
		{"no version asked for", ExecutorKindAntigravity, "1.2.2\n", "", false},
		{"a kind judged another way", ExecutorKindBATServer, "0.9.0\n", "0.9.0", false},
		{"an unknown kind", "other", "1.0.0\n", "1.0.0", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := VersionOutputReports(tc.kind, tc.stdout, tc.version); got != tc.want {
				t.Errorf("VersionOutputReports(%q, %q, %q) = %v, want %v", tc.kind, tc.stdout, tc.version, got, tc.want)
			}
		})
	}
}

// The Hub finishes an install of these kinds only on evidence the Agent
// measured. A kind added to the registry with that requirement and no rule for
// its evidence would never finish an install, on any machine. This test names
// the rule each such kind has, so the new kind fails here first.
func TestEveryMeasuredKindHasItsEvidenceRule(t *testing.T) {
	// Kinds whose evidence is a --version output, with one output each accepts.
	versionOutput := map[string][2]string{
		ExecutorKindNodeRuntime: {"v24.15.0\n", "24.15.0"},
		ExecutorKindClaudeCode:  {"2.1.353 (Claude Code)\n", "2.1.353"},
		ExecutorKindCodex:       {"codex-cli 0.155.1\n", "0.155.1"},
		ExecutorKindGrok:        {"grok 1.0.40 (eb1a2256660d) [stable]\n", "1.0.40"},
		ExecutorKindAntigravity: {"1.2.2\n", "1.2.2"},
	}
	// Kinds whose evidence is something else.
	otherEvidence := map[string]string{
		ExecutorKindBATServer: "the release marker, the binary, the unit and the endpoint of the installed server",
	}
	measured := map[string]bool{}
	for _, contract := range Contracts() {
		if !contract.RequiresMeasuredEvidence {
			continue
		}
		kind := contract.ExecutorKind
		measured[kind] = true
		example, reads := versionOutput[kind]
		_, other := otherEvidence[kind]
		switch {
		case reads == other:
			t.Errorf("%s requires measured evidence: name its rule in exactly one of the two tables", kind)
		case reads && !VersionOutputReports(kind, example[0], example[1]):
			t.Errorf("%s: VersionOutputReports does not read %q as %s", kind, example[0], example[1])
		case other && VersionOutputReports(kind, "1.0.0\n", "1.0.0"):
			t.Errorf("%s is listed with other evidence and VersionOutputReports reads a version line for it", kind)
		}
	}
	for kind := range versionOutput {
		if !measured[kind] {
			t.Errorf("%s has a --version rule and no contract that requires measured evidence", kind)
		}
	}
	for kind := range otherEvidence {
		if !measured[kind] {
			t.Errorf("%s is listed with other evidence and no contract requires measured evidence of it", kind)
		}
	}
}
