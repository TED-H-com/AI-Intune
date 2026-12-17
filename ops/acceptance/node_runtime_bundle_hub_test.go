//go:build !windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
)

// The Hub must accept the Node runtime the Windows run packs as it would one
// from nodejs.org. Windows reports no execute bits, so node.exe must still be
// packed as a program, or the catalog preview turns the bundle down. The
// Hub's artifact code does not build for Windows, so this runs elsewhere on
// the same fake Windows layout.
func TestWindowsNodeRuntimeBundlePassesTheHubsCheck(t *testing.T) {
	node := fakeWindowsHostNode(t)
	var buf bytes.Buffer
	if err := packNodeRuntime(node)(&buf); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	digest := hex.EncodeToString(sum[:])
	store := t.TempDir()
	if err := os.WriteFile(filepath.Join(store, digest+".tgz"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var targets []artifact.NodeRuntimeTarget
	for _, platform := range nodeRuntimePlatforms {
		goos, goarch, _ := strings.Cut(platform, "-")
		targets = append(targets, artifact.NodeRuntimeTarget{OS: goos, Arch: goarch})
	}
	record := artifact.Sidecar{Name: "node-runtime", Version: node.version, SHA256: digest}
	if err := artifact.ValidateNodeRuntimeBundleTargetsContext(context.Background(), store, record, targets...); err != nil {
		t.Fatalf("the Hub turns the bundle down: %v", err)
	}
}
