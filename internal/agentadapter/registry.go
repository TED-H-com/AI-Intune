// Package agentadapter is the single registry joining catalog manifests,
// Hub job resource kinds, and clawctl-agent executor dispatch.
package agentadapter

import (
	"sort"

	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const (
	ExecutorKindOpenClaw    = "openclaw"
	ExecutorKindNodeRuntime = "node-runtime"
	ExecutorKindHermes      = "hermes-agent"
	ExecutorKindClaudeCode  = "claude-code"
	ExecutorKindCodex       = "codex"
	ExecutorKindGrok        = "grok"
	ExecutorKindBATServer   = "bat-server"
	ExecutorKindAntigravity = "antigravity"
)

type Contract struct {
	Adapter   appcatalog.Adapter
	PackageID string
	// Title is the product name, the same in every language.
	Title                    string
	PackageKind              appcatalog.PackageKind
	ExecutorKind             string
	RequiresMeasuredEvidence bool
	Platforms                []appcatalog.Platform
	// ProbeTool is the command name a probe observation uses for this package.
	// Empty means observations of this package are not joined by tool name.
	ProbeTool string
	// RemovalOS lists the operating systems where the Agent can remove the
	// copy of this package that AI-Intune installed. Empty means removal is
	// not supported for this package.
	RemovalOS []string
	// RemovalCapability is the check-in capability an Agent must also report,
	// beyond package_removal_v1, before the Hub sends it a removal of this
	// package. Empty means package_removal_v1 is enough.
	RemovalCapability string
}

var registered = []Contract{
	{
		Adapter:   appcatalog.Adapter{Name: "node-runtime", Version: 1},
		PackageID: "node-runtime", Title: "Node runtime", PackageKind: appcatalog.KindRuntime,
		ExecutorKind: ExecutorKindNodeRuntime, RequiresMeasuredEvidence: true,
		RemovalOS:         []string{"linux", "darwin", "windows"},
		RemovalCapability: model.PackageRemovalNodeRuntimeCapability,
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
			{OS: "darwin", Arch: "amd64"},
			{OS: "darwin", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"},
			{OS: "windows", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "openclaw", Version: 1},
		PackageID: "openclaw", Title: "OpenClaw", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindOpenClaw, RequiresMeasuredEvidence: false,
		ProbeTool: "openclaw",
		// A Mac or Windows Agent from before removal there reports no
		// package_removal_openclaw_v1, so the Hub sends it none.
		RemovalOS:         []string{"linux", "darwin", "windows"},
		RemovalCapability: model.PackageRemovalOpenClawCapability,
		// A Mac runs OpenClaw as AI-Intune's own LaunchAgent, and only an
		// Agent that reports model.OpenClawLaunchdCapability can. Windows
		// runs it in the installer's task \clawctl\openclaw-gateway, and only
		// an Agent that reports model.OpenClawScheduledTaskCapability, on a
		// device whose measurement found that task, can. The Store checks
		// both before it plans, assigns or hands out the job.
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
			{OS: "darwin", Arch: "amd64"},
			{OS: "darwin", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"},
			{OS: "windows", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "hermes-agent", Version: 1},
		PackageID: "hermes-agent", Title: "Hermes Agent", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindHermes, RequiresMeasuredEvidence: false,
		RemovalOS:         []string{"linux"},
		RemovalCapability: model.PackageRemovalHermesCapability,
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "claude-code", Version: 1},
		PackageID: "claude-code", Title: "Claude Code", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindClaudeCode, RequiresMeasuredEvidence: true,
		ProbeTool: "claude",
		RemovalOS: []string{"linux", "darwin", "windows"},
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
			{OS: "darwin", Arch: "amd64"},
			{OS: "darwin", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"},
			{OS: "windows", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "codex", Version: 1},
		PackageID: "codex", Title: "Codex", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindCodex, RequiresMeasuredEvidence: true,
		ProbeTool: "codex",
		RemovalOS: []string{"linux", "darwin", "windows"},
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
			{OS: "darwin", Arch: "amd64"},
			{OS: "darwin", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"},
			{OS: "windows", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "grok", Version: 1},
		PackageID: "grok", Title: "Grok", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindGrok, RequiresMeasuredEvidence: true,
		ProbeTool: "grok",
		RemovalOS: []string{"linux", "darwin", "windows"},
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
			{OS: "darwin", Arch: "amd64"},
			{OS: "darwin", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"},
			{OS: "windows", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "bat-server", Version: 1},
		PackageID: "bat-server", Title: "BAT Server", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindBATServer, RequiresMeasuredEvidence: true,
		RemovalOS:         []string{"linux"},
		RemovalCapability: model.PackageRemovalBATServerCapability,
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
		},
	},
	{
		Adapter:   appcatalog.Adapter{Name: "antigravity", Version: 1},
		PackageID: "antigravity", Title: "Antigravity", PackageKind: appcatalog.KindApp,
		ExecutorKind: ExecutorKindAntigravity, RequiresMeasuredEvidence: true,
		ProbeTool: "agy",
		RemovalOS: []string{"linux", "darwin", "windows"},
		Platforms: []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"},
			{OS: "linux", Arch: "arm64"},
			{OS: "darwin", Arch: "amd64"},
			{OS: "darwin", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"},
			{OS: "windows", Arch: "arm64"},
		},
	},
}

func Contracts() []Contract {
	result := make([]Contract, len(registered))
	for i, contract := range registered {
		result[i] = contract
		result[i].Platforms = append([]appcatalog.Platform{}, contract.Platforms...)
		result[i].RemovalOS = append([]string(nil), contract.RemovalOS...)
	}
	return result
}

// ContractForPackage returns the contract whose package ID is packageID.
func ContractForPackage(packageID string) (Contract, bool) {
	for _, contract := range registered {
		if contract.PackageID == packageID {
			contract.Platforms = append([]appcatalog.Platform{}, contract.Platforms...)
			contract.RemovalOS = append([]string(nil), contract.RemovalOS...)
			return contract, true
		}
	}
	return Contract{}, false
}

// RemovalSupported says whether the Agent can remove packageID's managed copy
// on goos.
func RemovalSupported(packageID, goos string) bool {
	contract, ok := ContractForPackage(packageID)
	if !ok {
		return false
	}
	for _, supported := range contract.RemovalOS {
		if supported == goos {
			return true
		}
	}
	return false
}

// RemovablePackages lists, in registry order, the packages whose managed copy
// the Agent can remove on at least one operating system.
func RemovablePackages() []string {
	var out []string
	for _, contract := range registered {
		if len(contract.RemovalOS) > 0 {
			out = append(out, contract.PackageID)
		}
	}
	return out
}

func Lookup(adapter appcatalog.Adapter) (Contract, bool) {
	for _, contract := range registered {
		if contract.Adapter == adapter {
			contract.Platforms = append([]appcatalog.Platform{}, contract.Platforms...)
			return contract, true
		}
	}
	return Contract{}, false
}

func SupportsManifest(manifest appcatalog.Manifest) bool {
	contract, ok := Lookup(manifest.Adapter)
	if !ok || manifest.ID != contract.PackageID || manifest.Kind != contract.PackageKind {
		return false
	}
	supported := make(map[appcatalog.Platform]struct{}, len(contract.Platforms))
	for _, platform := range contract.Platforms {
		supported[platform] = struct{}{}
	}
	for _, platform := range manifest.Platforms {
		if _, ok := supported[platform]; !ok {
			return false
		}
	}
	return true
}

func HasExecutorForPlatform(platform appcatalog.Platform) bool {
	for _, contract := range registered {
		for _, supported := range contract.Platforms {
			if supported == platform {
				return true
			}
		}
	}
	return false
}

func ExecutorAvailableOnGOOS(kind, goos string) bool {
	if kind == "" || goos == "" {
		return false
	}
	for _, contract := range registered {
		if contract.ExecutorKind != kind {
			continue
		}
		for _, platform := range contract.Platforms {
			if platform.OS == goos {
				return true
			}
		}
	}
	return false
}

func ExecutorKindRegistered(kind string) bool {
	if kind == "" {
		return false
	}
	for _, contract := range registered {
		if contract.ExecutorKind == kind {
			return true
		}
	}
	return false
}

// PackageForProbeTool returns the package ID for a probe tool name.
// Names the registry does not declare are left unmapped.
func PackageForProbeTool(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	var found string
	for _, contract := range registered {
		if contract.ProbeTool != name {
			continue
		}
		if found != "" {
			return "", false
		}
		found = contract.PackageID
	}
	if found == "" {
		return "", false
	}
	return found, true
}

func ExecutorKinds() []string {
	seen := make(map[string]struct{}, len(registered))
	for _, contract := range registered {
		seen[contract.ExecutorKind] = struct{}{}
	}
	result := make([]string, 0, len(seen))
	for kind := range seen {
		result = append(result, kind)
	}
	sort.Strings(result)
	return result
}
