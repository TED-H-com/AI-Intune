package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/upstream"
)

// TestAgentAcceptsWatchedUpstreamReleases runs each real release pinned in
// ops/upstream/package.json and feeds its --version output to the same check
// an install job uses. If a new release prints its version another way, an
// install of it would fail on every machine; this test fails first, on the
// pull request that Dependabot opens for that release. The upstream workflow
// installs the releases with npm ci and sets AI_INTUNE_UPSTREAM_BIN; without
// it the test is skipped.
func TestAgentAcceptsWatchedUpstreamReleases(t *testing.T) {
	bin := os.Getenv(upstream.BinDirEnv)
	if bin == "" {
		t.Skipf("%s is not set; the upstream workflow installs the pinned releases and sets it", upstream.BinDirEnv)
	}
	pins, err := upstream.ReadPins(filepath.Join("..", "..", filepath.FromSlash(upstream.PinsFile)))
	if err != nil {
		t.Fatal(err)
	}
	accepts := map[string]func(stdout, version string) bool{
		agentadapter.ExecutorKindClaudeCode: claudeCodeVersionMatches,
		agentadapter.ExecutorKindCodex:      codexVersionMatches,
		agentadapter.ExecutorKindGrok:       grokVersionMatches,
	}
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	for _, pin := range pins {
		t.Run(pin.Tool, func(t *testing.T) {
			accept, ok := accepts[pin.PackageID]
			if !ok {
				t.Fatalf("no install version check for package %s", pin.PackageID)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, filepath.Join(bin, pin.Tool), "--version")
			cmd.Env = append(os.Environ(), "PATH="+path)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			t.Logf("%s %s --version: stdout=%q stderr=%q", pin.NPMPackage, pin.Version, out, stderr.String())
			if err != nil {
				t.Fatalf("%s --version: %v", pin.Tool, err)
			}
			if !accept(string(out), pin.Version) {
				t.Fatalf("an install of %s %s would fail: the Agent does not read %q as that version",
					pin.NPMPackage, pin.Version, strings.TrimSpace(string(out)))
			}
		})
	}
}
