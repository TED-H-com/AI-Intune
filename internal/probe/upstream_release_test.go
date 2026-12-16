package probe

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/upstream"
)

// TestProbeReadsWatchedUpstreamReleases runs the probe's own tool check over
// the real Claude Code, Codex and Grok releases pinned in
// ops/upstream/package.json. When an upstream release changes what --version
// prints, this is where it shows: the probe would mark every machine that
// upgrades as unsupported. The upstream workflow installs the releases with
// npm ci and sets AI_INTUNE_UPSTREAM_BIN; without it the test is skipped.
func TestProbeReadsWatchedUpstreamReleases(t *testing.T) {
	bin := os.Getenv(upstream.BinDirEnv)
	if bin == "" {
		t.Skipf("%s is not set; the upstream workflow installs the pinned releases and sets it", upstream.BinDirEnv)
	}
	if info, err := os.Stat(bin); err != nil || !info.IsDir() {
		t.Fatalf("%s=%q is not a directory: %v", upstream.BinDirEnv, bin, err)
	}
	pins, err := upstream.ReadPins(filepath.Join("..", "..", filepath.FromSlash(upstream.PinsFile)))
	if err != nil {
		t.Fatal(err)
	}
	// The pinned releases come first, the way ~/.local/bin comes first on a
	// person's PATH. The rest of PATH supplies node for the npm launchers.
	sp := searchPath{
		Dirs:   append([]string{bin}, filepath.SplitList(os.Getenv("PATH"))...),
		Source: model.PathSourceLogin,
	}
	for _, pin := range pins {
		t.Run(pin.Tool, func(t *testing.T) {
			tool := cliTool(context.Background(), pin.Tool, nil, model.ProcessScanComplete, sp)
			t.Logf("%s %s: path=%s real=%s raw=%q reported=%q package.json=%q support=%q reason=%q",
				pin.NPMPackage, pin.Version, tool.Path, tool.RealPath, tool.VersionRaw,
				tool.VersionReported, tool.VersionPackageJSON, tool.Support, tool.VersionReason)
			if !tool.Present || !tool.OnPath || filepath.Dir(tool.Path) != filepath.Clean(bin) {
				t.Fatalf("probe found %s at %q, want it in %s", pin.Tool, tool.Path, bin)
			}
			if tool.Support != model.SupportOK {
				t.Fatalf("probe marks %s %s as %q: %s", pin.Tool, pin.Version, tool.Support, tool.VersionReason)
			}
			if tool.VersionReported != pin.Version {
				t.Fatalf("probe reads %s as %q from %q, want %q", pin.Tool, tool.VersionReported, tool.VersionRaw, pin.Version)
			}
			if tool.VersionPackageJSON != "" && tool.VersionPackageJSON != pin.Version {
				t.Fatalf("probe reads %s package.json as %q, want %q", pin.Tool, tool.VersionPackageJSON, pin.Version)
			}
			if tool.SourcesDisagree {
				t.Fatalf("probe says the sources for %s disagree: --version %q, package.json %q",
					pin.Tool, tool.VersionReported, tool.VersionPackageJSON)
			}
		})
	}
}
