package model

import (
	"encoding/hex"
	"errors"
	"strings"
)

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
	// PackageRemovalHermesCapability says the Agent can also remove Hermes
	// Agent: it stops and disables clawctl-hermes.service and deletes
	// AI-Intune's Hermes image before it deletes hermes.env, and it keeps the
	// user's Hermes data. An older Agent refuses a Hermes removal, so the Hub
	// sends it none and says the Agent is too old.
	PackageRemovalHermesCapability = "package_removal_hermes_v1"
	// PackageRemovalOpenClawHandBackCapability says the Agent can also hand
	// OpenClaw back to a user's own openclaw-gateway.service: it takes out
	// AI-Intune's drop-in, restarts the unit on the user's own OpenClaw if it
	// was running and puts the drop-in back if that does not answer, before
	// it deletes the folder. An older Agent refuses such a removal, so the
	// Hub sends it none and says the Agent is too old.
	PackageRemovalOpenClawHandBackCapability = "package_removal_openclaw_handback_v1"
	PackageRemovalSpecSchemaVersion          = 1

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

// OpenClawLaunchdLabel is the launchd label of the OpenClaw gateway on macOS.
// It is upstream's own label, so a Mac runs one gateway per user whether
// upstream's installer or AI-Intune wrote the job, as Linux shares the unit
// name openclaw-gateway.service.
const OpenClawLaunchdLabel = "ai.openclaw.gateway"

// OpenClawLaunchdMarkerKey and OpenClawLaunchdMarker mark the LaunchAgent
// plist AI-Intune writes: EnvironmentVariables.CLAWCTL_MANAGED = openclaw-v1.
// launchd plists have no comment the Agent can read reliably, so the marker
// is an environment entry, the macOS counterpart of OpenClawManagedUnitHeader.
const (
	OpenClawLaunchdMarkerKey = "CLAWCTL_MANAGED"
	OpenClawLaunchdMarker    = "openclaw-v1"
)

// OpenClawServiceLaunchd is OpenClawInstall.Service for a gateway that
// launchd runs as a LaunchAgent (macOS). An empty Service is a systemd user
// unit (Linux, and every Agent that predates the field).
const OpenClawServiceLaunchd = "launchd"

// OpenClawLaunchdCapability says a Mac's Agent can install, upgrade and roll
// back OpenClaw as AI-Intune's own LaunchAgent. An older Mac Agent has no
// OpenClaw executor at all, so the Hub must not send it the job.
const OpenClawLaunchdCapability = "openclaw_launchd_v1"

// OpenClawReleaseDropIn is the drop-in the OpenClaw job writes next to
// openclaw-gateway.service, in ~/.config/systemd/user, to start AI-Intune's
// release instead of the unit's own ExecStart. "zz-" sorts it after every
// other drop-in, so it wins.
const OpenClawReleaseDropIn = "zz-clawctl-release.conf"

// HermesImagePrefix starts every image reference a Hermes job loads; the
// release follows it.
const HermesImagePrefix = "docker.io/nousresearch/hermes-agent:v"

// ParseHermesEnvironment reads the body of ~/.config/clawctl/hermes.env as
// the Hermes job writes it, exactly these two lines:
//
//	HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v<X.Y.Z>
//	HERMES_IMAGE_INDEX=sha256:<64 lowercase hex digits>
//
// and returns the image reference and its release. Anything else is an
// error: AI-Intune did not write it, so nothing removes an image it names.
func ParseHermesEnvironment(body string) (image, release string, err error) {
	lines := strings.Split(body, "\n")
	if len(lines) != 3 || lines[2] != "" {
		return "", "", errors.New("invalid Hermes environment layout")
	}
	image, ok := strings.CutPrefix(lines[0], "HERMES_IMAGE=")
	if !ok || image == "" {
		return "", "", errors.New("missing HERMES_IMAGE")
	}
	release, ok = strings.CutPrefix(image, HermesImagePrefix)
	if !ok || !exactRelease(release) {
		return "", "", errors.New("invalid HERMES_IMAGE")
	}
	index, ok := strings.CutPrefix(lines[1], "HERMES_IMAGE_INDEX=sha256:")
	if !ok || !lowerHexSHA256(index) {
		return "", "", errors.New("invalid HERMES_IMAGE_INDEX")
	}
	return image, release, nil
}

// exactRelease accepts X.Y.Z with decimal parts and no leading zeros.
func exactRelease(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return false
		}
		for _, char := range part {
			if char < '0' || char > '9' {
				return false
			}
		}
	}
	return true
}

func lowerHexSHA256(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
