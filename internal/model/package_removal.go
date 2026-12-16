package model

import "strings"

// Removing a package that AI-Intune installed.
//
// A removal is a desired state on the package's own resource (the same
// resource_kind and resource_id an install uses), so installs and removals
// share one revision band and the latest one wins. Its spec kind is
// package-removal; the Agent dispatches on that kind, not on the resource.

const (
	PackageRemovalJobKind    = "package-removal"
	PackageRemovalCapability = "package_removal_v1"
	// PackageRemovalBATServerCapability says the Agent can also take BAT
	// Server's user service out of systemd before it deletes the folder. An
	// older Agent with only package_removal_v1 refuses a BAT Server removal,
	// so the Hub sends it none and says the Agent is too old.
	PackageRemovalBATServerCapability = "package_removal_bat_server_v1"
	// PackageRemovalNodeRuntimeCapability says the Agent can also remove
	// AI-Intune's Node runtime, and first checks that no user service on the
	// device still runs on it. An older Agent refuses a Node runtime removal,
	// so the Hub sends it none and says the Agent is too old.
	PackageRemovalNodeRuntimeCapability = "package_removal_node_runtime_v1"
	// PackageRemovalOpenClawCapability says the Agent can also remove
	// OpenClaw where it runs on the Agent installer's unit: it stops and
	// disables that unit and takes out AI-Intune's drop-in before it deletes
	// the folder. An older Agent refuses an OpenClaw removal, so the Hub
	// sends it none and says the Agent is too old.
	PackageRemovalOpenClawCapability = "package_removal_openclaw_v1"
	PackageRemovalSpecSchemaVersion  = 1

	// PackageRemovalTimeoutSeconds is the execution timeout of a removal job.
	// Removing a directory tree is local and quick; the bound only keeps a
	// stuck filesystem from holding the lease forever.
	PackageRemovalTimeoutSeconds = 300

	// PackageRemovalVerificationRuleID names the executor evidence a removal
	// job sends: the managed root no longer exists.
	PackageRemovalVerificationRuleID = "package-removal-absent"
	// PackageRemovalVerificationStdout is the evidence's stdout.
	PackageRemovalVerificationStdout = "absent"
)

// PackageRemovalSpec is the whole job: remove the copy of PackageID that
// AI-Intune installed on a TargetOS machine. It carries no path; the Agent
// derives the managed root itself, so a spec cannot point it anywhere else.
type PackageRemovalSpec struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	PackageID     string `json:"package_id"`
	TargetOS      string `json:"target_os"`
}

// PackageRemovalVerificationCommand is the command the evidence names for a
// managed root. The Hub checks the root's shape, not the home directory.
func PackageRemovalVerificationCommand(root string) string {
	return "test ! -e " + root
}

// ManagedPackage is the Agent's measurement of the copy of one package that
// AI-Intune installed. Root is the absolute managed root on that machine.
//
// Present means the managed root exists. Current is the release the current
// link points to, empty when there is none. Releases counts release
// directories that carry AI-Intune's artifact marker. Error says why the
// measurement could not be made; Present is then false and means nothing.
type ManagedPackage struct {
	PackageID string `json:"package_id"`
	Root      string `json:"root"`
	Present   bool   `json:"present"`
	Current   string `json:"current,omitempty"`
	Releases  int    `json:"releases"`
	Error     string `json:"error,omitempty"`
}

// OpenClawManagedUnitHeader is the first line of the openclaw-gateway.service
// that ops/install-agent.sh writes on every Linux machine. The installer
// replaces only a unit with this line, so it is what tells that unit from one
// the user wrote.
const OpenClawManagedUnitHeader = "# AI-Intune managed OpenClaw unit v1"

// IsManagedOpenClawUnit says whether a unit file's body is the one the Agent
// installer wrote: some line, without its line ending, is the header.
func IsManagedOpenClawUnit(body []byte) bool {
	for _, line := range strings.Split(string(body), "\n") {
		if strings.TrimRight(line, "\r") == OpenClawManagedUnitHeader {
			return true
		}
	}
	return false
}
