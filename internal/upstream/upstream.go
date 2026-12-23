// Package upstream reads ops/upstream/package.json: the releases of the AI
// CLIs that the probe and the Agent were last checked against.
//
// Dependabot watches that file and opens a pull request when Claude Code,
// Codex or Grok publishes a new release on npm. The upstream workflow then
// installs the new release and checks that the probe still reads its version
// and that the Agent would accept it on install. Nothing here reaches a Hub or
// a machine: a new release is only detected and only opens a pull request. An
// admin still fetches an exact version into the Hub and rolls it out through a
// deployment.
package upstream

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
)

// PinsFile is the pin file's path from the repository root.
const PinsFile = "ops/upstream/package.json"

// BinDirEnv names the directory that holds the pinned releases, installed
// with npm ci from PinsFile. The release checks in the probe and Agent
// packages run only when it is set; the upstream workflow sets it.
const BinDirEnv = "AI_INTUNE_UPSTREAM_BIN"

// Pin is one watched CLI at the release it was last checked against.
type Pin struct {
	// NPMPackage is the package name on npm, for example @openai/codex.
	NPMPackage string
	// PackageID is the catalog package, for example codex.
	PackageID string
	// Tool is the command the probe looks for, for example codex.
	Tool string
	// Version is an exact major.minor.patch release.
	Version string
	// InstallScript says the pin file allows this package's install script
	// to run when npm installs it.
	InstallScript bool
}

// watched joins each npm package to its catalog package. The probe's command
// name comes from the adapter registry, so the two cannot drift apart.
var watched = []struct{ npm, packageID string }{
	{"@anthropic-ai/claude-code", agentadapter.ExecutorKindClaudeCode},
	{"@openai/codex", agentadapter.ExecutorKindCodex},
	{"@xai-official/grok", agentadapter.ExecutorKindGrok},
}

var exactVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// ReadPins reads the pin file at path. It refuses a file that is not exactly
// the watched packages at exact versions: a range such as ^2.1.0 would let the
// check pass against a release nobody looked at.
//
// allowScripts in the file names the pinned packages whose install script npm
// may run. It takes a pinned package's name and true, nothing else: under
// npm ci --strict-allow-scripts a script of any other package stops the
// install instead of running unseen.
func ReadPins(path string) ([]Pin, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePins(raw)
}

// ParsePins is ReadPins on bytes already read.
func ParsePins(raw []byte) ([]Pin, error) {
	var doc struct {
		Private              bool              `json:"private"`
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
		Scripts              map[string]string `json:"scripts"`
		AllowScripts         map[string]bool   `json:"allowScripts"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", PinsFile, err)
	}
	if !doc.Private {
		return nil, fmt.Errorf(`%s must say "private": true so it can never be published`, PinsFile)
	}
	if len(doc.DevDependencies)+len(doc.OptionalDependencies)+len(doc.PeerDependencies) > 0 {
		return nil, fmt.Errorf("%s lists the watched CLIs under dependencies only", PinsFile)
	}
	if len(doc.Scripts) > 0 {
		return nil, fmt.Errorf("%s must not have scripts", PinsFile)
	}
	known := make(map[string]bool, len(watched))
	pins := make([]Pin, 0, len(watched))
	for _, w := range watched {
		known[w.npm] = true
		version, ok := doc.Dependencies[w.npm]
		if !ok {
			return nil, fmt.Errorf("%s does not pin %s", PinsFile, w.npm)
		}
		if !exactVersion.MatchString(version) {
			return nil, fmt.Errorf("%s pins %s at %q; use an exact major.minor.patch release", PinsFile, w.npm, version)
		}
		contract, ok := agentadapter.ContractForPackage(w.packageID)
		if !ok || contract.ProbeTool == "" {
			return nil, fmt.Errorf("package %s has no probe command in the adapter registry", w.packageID)
		}
		pins = append(pins, Pin{
			NPMPackage: w.npm, PackageID: w.packageID, Tool: contract.ProbeTool, Version: version,
			InstallScript: doc.AllowScripts[w.npm],
		})
	}
	var unknown []string
	for name := range doc.Dependencies {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("%s pins packages that are not watched: %s", PinsFile, strings.Join(unknown, ", "))
	}
	var unpinned, denied []string
	for name, allowed := range doc.AllowScripts {
		switch {
		case !known[name]:
			unpinned = append(unpinned, name)
		case !allowed:
			denied = append(denied, name)
		}
	}
	sort.Strings(unpinned)
	sort.Strings(denied)
	if len(unpinned) > 0 {
		return nil, fmt.Errorf("%s allows install scripts for %s; allowScripts takes the names of pinned packages, without a version",
			PinsFile, strings.Join(unpinned, ", "))
	}
	if len(denied) > 0 {
		return nil, fmt.Errorf("%s denies the install script of %s; a package is under allowScripts only to allow its script",
			PinsFile, strings.Join(denied, ", "))
	}
	return pins, nil
}
