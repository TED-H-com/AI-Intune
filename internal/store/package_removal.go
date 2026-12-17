package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
)

// Removing an app from devices.
//
// A removal is a desired state on the package's own resource, one per
// device, at machine scope: the same ledger and revision band an install
// uses, so the latest of install and removal wins and the Agent's watermark
// refuses an older install after it. A channel target is resolved to its
// devices when the operator previews; the preview digest binds that list, so
// a device joining or leaving the channel before the apply makes it stale.
//
// Each device is decided on its own. A device that cannot take the removal
// is refused with a reason and gets nothing; the others go ahead. Removal is
// confirmed only by a later observation of the managed root, never by the
// job's own evidence (see PackageRemovalStatus).

// AuditPackageRemoval records one removal request, one row per device it
// changed, plus the usual rows for refusals and replays.
const AuditPackageRemoval AuditAction = "package-removal"

const (
	OperatorCodePackageNotFound            = "PACKAGE_NOT_FOUND"
	OperatorCodePackageRemovalBadTarget    = "PACKAGE_REMOVAL_BAD_TARGET"
	OperatorCodePackageRemovalTooMany      = "PACKAGE_REMOVAL_TOO_MANY_DEVICES"
	OperatorCodePackageRemovalNoDevice     = "PACKAGE_REMOVAL_NO_DEVICE"
	operatorPackageRemovalOperationVersion = "package-removal-v1"
)

// MaxPackageRemovalDevices bounds one request. Larger channels need their
// devices removed in parts; batching is not part of this first version.
const MaxPackageRemovalDevices = 50

// PackageRemovalOutcome is what a removal does to one device.
type PackageRemovalOutcome string

const (
	// PackageRemovalRemove: AI-Intune's copy is there and the device gets a
	// removal job.
	PackageRemovalRemove PackageRemovalOutcome = "remove"
	// PackageRemovalAlreadyAbsent: there is no copy to remove. The intent is
	// still recorded; no job runs.
	PackageRemovalAlreadyAbsent PackageRemovalOutcome = "already_absent"
	// PackageRemovalRefused: the device cannot take the removal; Refusal says
	// why. Nothing is recorded for it.
	PackageRemovalRefused PackageRemovalOutcome = "refused"
)

// PackageRemovalRefusal is why one device is refused. The order of the
// constants is the order they are checked in.
type PackageRemovalRefusal string

const (
	PackageRemovalRefusedRetired            PackageRemovalRefusal = "retired"
	PackageRemovalRefusedMonitorOnly        PackageRemovalRefusal = "monitor_only"
	PackageRemovalRefusedNeededBy           PackageRemovalRefusal = "needed_by"
	PackageRemovalRefusedUnsupportedPackage PackageRemovalRefusal = "unsupported_package"
	PackageRemovalRefusedUnsupportedOS      PackageRemovalRefusal = "unsupported_os"
	PackageRemovalRefusedNoCheckin          PackageRemovalRefusal = "no_checkin"
	PackageRemovalRefusedJobsDisabled       PackageRemovalRefusal = "jobs_disabled"
	PackageRemovalRefusedAgentTooOld        PackageRemovalRefusal = "agent_too_old"
	PackageRemovalRefusedJobPending         PackageRemovalRefusal = "job_pending"
	PackageRemovalRefusedNotMeasured        PackageRemovalRefusal = "not_measured"
	PackageRemovalRefusedMeasurementFailed  PackageRemovalRefusal = "measurement_failed"
	PackageRemovalRefusedInstalledElsewhere PackageRemovalRefusal = "installed_elsewhere"
	// PackageRemovalRefusedOwnService: AI-Intune's copy runs from a service
	// of the user's own (OpenClaw on the user's own openclaw-gateway.service),
	// and the Agent could not read how that service starts OpenClaw without
	// AI-Intune's drop-in, so it cannot hand OpenClaw back to it.
	PackageRemovalRefusedOwnService PackageRemovalRefusal = "own_service"
)

// PackageRemovalRefusals lists every refusal in the order it is checked.
func PackageRemovalRefusals() []PackageRemovalRefusal {
	return []PackageRemovalRefusal{
		PackageRemovalRefusedRetired, PackageRemovalRefusedMonitorOnly, PackageRemovalRefusedNeededBy,
		PackageRemovalRefusedUnsupportedPackage, PackageRemovalRefusedUnsupportedOS,
		PackageRemovalRefusedNoCheckin, PackageRemovalRefusedJobsDisabled, PackageRemovalRefusedAgentTooOld,
		PackageRemovalRefusedJobPending, PackageRemovalRefusedNotMeasured,
		PackageRemovalRefusedMeasurementFailed, PackageRemovalRefusedInstalledElsewhere,
		PackageRemovalRefusedOwnService,
	}
}

// PackageRemovalDevice is one device in a removal preview.
//
// Detail is the English sentence for the API and the CLI. NeededBy, Path,
// OS and Release are the facts the sentence names, so the console can say
// the same in its own language.
type PackageRemovalDevice struct {
	MachineID   string                `json:"machine_id"`
	DisplayName string                `json:"display_name"`
	Outcome     PackageRemovalOutcome `json:"outcome"`
	Refusal     PackageRemovalRefusal `json:"refusal,omitempty"`
	Detail      string                `json:"detail"`
	// NeededBy is the package ID of an assigned package that needs this one.
	NeededBy string `json:"needed_by,omitempty"`
	// Path is where a copy that AI-Intune did not install was found, or the
	// user's own service file that AI-Intune's copy runs from.
	Path string `json:"path,omitempty"`
	// OS is the device's operating system family when it is unsupported, or
	// when what the removal does depends on it (OpenClaw on macOS runs from
	// a LaunchAgent, not a systemd unit).
	OS string `json:"os,omitempty"`
	// Release is the release AI-Intune's copy runs, when there is one.
	Release string `json:"release,omitempty"`
	// HandBack is true when the removal hands the app back to the user's
	// own service at Path (OpenClaw on the user's own
	// openclaw-gateway.service). OwnVersion and OwnNode are the version of
	// the user's own copy and the Node it runs on; HandBackCaveat is
	// "own_version_older" or "version_order_unknown" when the user's own
	// version is older than Release or cannot be compared with it.
	HandBack       bool   `json:"hand_back,omitempty"`
	OwnVersion     string `json:"own_version,omitempty"`
	OwnNode        string `json:"own_node,omitempty"`
	HandBackCaveat string `json:"hand_back_caveat,omitempty"`
	// OwnReason is why the Agent could not read how the user's own service
	// starts the app, for the own_service refusal.
	OwnReason string `json:"own_reason,omitempty"`
	// MeasuredAt is when the Hub received the managed-root measurement the
	// decision used.
	MeasuredAt *time.Time `json:"measured_at,omitempty"`
	// targetOS is the device's operating system family, which the job spec
	// names: the Agent rejects a spec for another system.
	targetOS string
}

// OperatorPackageRemovalPreview is what the operator confirms.
type OperatorPackageRemovalPreview struct {
	PackageID     string                 `json:"package_id"`
	PackageTitle  string                 `json:"package_title"`
	ScopeType     string                 `json:"scope_type"`
	ScopeID       string                 `json:"scope_id"`
	Devices       []PackageRemovalDevice `json:"devices"`
	Removing      int                    `json:"removing"`
	AlreadyAbsent int                    `json:"already_absent"`
	Refused       int                    `json:"refused"`
	PreviewedAt   time.Time              `json:"previewed_at"`
	PreviewDigest string                 `json:"preview_digest"`
}

// OperatorPackageRemovalRequest is one confirmed removal.
type OperatorPackageRemovalRequest struct {
	PackageID      string
	ScopeType      string
	ScopeID        string
	PreviewDigest  string
	Reason         string
	IdempotencyKey string
	RequestDigest  string
	Audit          AuditEntry
}

// PackageRemovalResultDevice is what the apply did to one device. JobID is
// empty when there was nothing to remove.
type PackageRemovalResultDevice struct {
	MachineID   string                `json:"machine_id"`
	DisplayName string                `json:"display_name"`
	Outcome     PackageRemovalOutcome `json:"outcome"`
	DesiredID   string                `json:"desired_id"`
	Revision    int64                 `json:"revision"`
	JobID       string                `json:"job_id,omitempty"`
}

// OperatorPackageRemovalResult is the receipt. Devices lists only the
// devices the apply changed; refused devices are in the preview.
type OperatorPackageRemovalResult struct {
	PackageID     string                       `json:"package_id"`
	PackageTitle  string                       `json:"package_title"`
	ScopeType     string                       `json:"scope_type"`
	ScopeID       string                       `json:"scope_id"`
	Devices       []PackageRemovalResultDevice `json:"devices"`
	Refused       int                          `json:"refused"`
	AppliedAt     time.Time                    `json:"applied_at"`
	PreviewDigest string                       `json:"preview_digest"`
	Replayed      bool                         `json:"replayed"`
	Audited       bool                         `json:"-"`
}

// packageRemovalFacts is everything one device's decision reads.
type packageRemovalFacts struct {
	MachineID, DisplayName string
	Retired, MonitorOnly   bool
	OSFamily               string
	CheckedIn, JobsEnabled bool
	Capability             bool
	PendingJob             bool
	NeededBy               string
	Managed                *model.ManagedPackage
	ManagedReceivedAt      time.Time
	Tool                   *model.CLITool
	// OwnService is the user's own unit file that AI-Intune's copy runs
	// from (OpenClaw only), or "". OwnVersion, OwnNode and OwnReason are what
	// the Agent read of how that unit starts OpenClaw without AI-Intune's
	// drop-in; HandBack is the Agent's capability to hand OpenClaw back.
	OwnService, OwnVersion, OwnNode, OwnReason string
	HandBack                                   bool
}

// evaluatePackageRemoval decides one device. It is a pure function of the
// facts, so every surface and the apply decide the same way.
func evaluatePackageRemoval(contract agentadapter.Contract, f packageRemovalFacts) PackageRemovalDevice {
	d := PackageRemovalDevice{MachineID: f.MachineID, DisplayName: f.DisplayName, Outcome: PackageRemovalRefused,
		targetOS: f.OSFamily}
	title := contract.Title
	refuse := func(r PackageRemovalRefusal, detail string) PackageRemovalDevice {
		d.Refusal, d.Detail = r, detail
		return d
	}
	if f.Managed != nil && !f.ManagedReceivedAt.IsZero() {
		at := f.ManagedReceivedAt.UTC()
		d.MeasuredAt = &at
	}
	switch {
	case f.Retired:
		return refuse(PackageRemovalRefusedRetired, "This device is retired.")
	case f.MonitorOnly:
		return refuse(PackageRemovalRefusedMonitorOnly, "This device is monitor only, so AI-Intune does not change it.")
	case f.NeededBy != "":
		d.NeededBy = f.NeededBy
		return refuse(PackageRemovalRefusedNeededBy, fmt.Sprintf("%s on this device needs %s, so %s stays.",
			packageTitle(f.NeededBy), title, title))
	case len(contract.RemovalOS) == 0:
		return refuse(PackageRemovalRefusedUnsupportedPackage, fmt.Sprintf(
			"Removing %s is not supported yet. AI-Intune can remove %s.", title, removablePackageList()))
	case !agentadapter.RemovalSupported(contract.PackageID, f.OSFamily):
		d.OS = f.OSFamily
		if f.OSFamily == "" {
			return refuse(PackageRemovalRefusedUnsupportedOS, fmt.Sprintf(
				"The Hub does not know this device's operating system yet, and removing %s works on %s only.",
				title, osTitleList(contract.RemovalOS)))
		}
		return refuse(PackageRemovalRefusedUnsupportedOS, fmt.Sprintf("Removing %s works on %s only; this device runs %s.",
			title, osTitleList(contract.RemovalOS), osTitle(f.OSFamily)))
	case !f.CheckedIn:
		return refuse(PackageRemovalRefusedNoCheckin, "This device has not checked in yet.")
	case !f.JobsEnabled:
		return refuse(PackageRemovalRefusedJobsDisabled, "This device's Agent does not run jobs.")
	case !f.Capability:
		return refuse(PackageRemovalRefusedAgentTooOld, fmt.Sprintf(
			"This device's Agent is too old to remove %s. Update the Agent first.", title))
	case f.PendingJob:
		return refuse(PackageRemovalRefusedJobPending, fmt.Sprintf(
			"Another change to %s on this device has not finished yet. Wait for it to finish.", title))
	case f.Managed == nil:
		return refuse(PackageRemovalRefusedNotMeasured,
			"The Agent has not yet measured the apps AI-Intune installed on this device. Wait for its next report.")
	case f.Managed.Error != "":
		return refuse(PackageRemovalRefusedMeasurementFailed, fmt.Sprintf(
			"The Agent could not measure %s on this device: %s", title, f.Managed.Error))
	}
	if path, elsewhere := installedElsewhere(f.Tool, f.Managed.Root); elsewhere {
		d.Path = path
		where := "at an unknown path"
		if path != "" {
			where = "at " + path
		}
		return refuse(PackageRemovalRefusedInstalledElsewhere, fmt.Sprintf(
			"%s on this device was not installed by AI-Intune (found %s). AI-Intune removes only its own copy.", title, where))
	}
	if !f.Managed.Present {
		d.Outcome = PackageRemovalAlreadyAbsent
		d.Detail = fmt.Sprintf("AI-Intune's copy of %s is not on this device. Nothing is removed; the removal is recorded.", title)
		return d
	}
	if f.OwnService != "" {
		d.Path = f.OwnService
		switch {
		case !f.HandBack:
			return refuse(PackageRemovalRefusedAgentTooOld, fmt.Sprintf(
				"This device's Agent is too old to hand %s back to a service of your own (%s). Update the Agent first.",
				title, f.OwnService))
		case f.OwnReason != "":
			d.OwnReason = f.OwnReason
			return refuse(PackageRemovalRefusedOwnService, fmt.Sprintf(
				"%s on this device runs from a service of your own (%s), and AI-Intune could not read how that service "+
					"starts %s without AI-Intune's drop-in: %s. %s stays. To hand it back yourself, delete %s from the "+
					"service's drop-in folder, run systemctl --user daemon-reload and restart the service.",
				title, f.OwnService, title, f.OwnReason, title, model.OpenClawReleaseDropIn))
		case f.OwnVersion == "" || f.OwnNode == "":
			return refuse(PackageRemovalRefusedNotMeasured, fmt.Sprintf(
				"The Agent has not yet reported how your own service starts %s. Wait for its next report.", title))
		}
		d.Outcome, d.Release, d.HandBack = PackageRemovalRemove, f.Managed.Current, true
		d.OwnVersion, d.OwnNode = f.OwnVersion, f.OwnNode
		d.HandBackCaveat = handBackCaveat(f.OwnVersion, f.Managed.Current)
		d.Detail = OpenClawHandBackSentence(f.OwnVersion, f.OwnNode, f.Managed.Current, d.HandBackCaveat)
		return d
	}
	d.Outcome, d.Release = PackageRemovalRemove, f.Managed.Current
	d.Detail = fmt.Sprintf("AI-Intune removes its copy of %s. Sign-in state, tokens and settings stay.", title)
	switch PackageRemovalEffect(contract.PackageID) {
	case PackageRemovalEffectBATServer:
		d.Detail = BATServerRemovalSentence
	case PackageRemovalEffectNodeRuntime:
		d.Detail = NodeRuntimeRemovalSentence
	case PackageRemovalEffectOpenClaw:
		d.Detail = OpenClawRemovalSentence
		switch f.OSFamily {
		case "darwin":
			d.OS, d.Detail = f.OSFamily, OpenClawLaunchdRemovalSentence
		case "windows":
			d.OS, d.Detail = f.OSFamily, OpenClawTaskRemovalSentence
		}
	case PackageRemovalEffectHermes:
		d.Detail = HermesRemovalSentence
	}
	return d
}

// NodeRuntimeRemovalSentence says what removing the Node runtime does. It is
// a runtime, not a tool someone signs in to, so the sentence names the Node a
// user installed some other way instead of sign-in state.
const NodeRuntimeRemovalSentence = "AI-Intune deletes its copy of Node runtime. A Node of your own, and the apps that run on it, stay."

// Removal effects that need their own sentence. The default effect deletes
// AI-Intune's copy and keeps sign-in state, tokens and settings.
const (
	PackageRemovalEffectBATServer   = "bat_server"
	PackageRemovalEffectNodeRuntime = "node_runtime"
	PackageRemovalEffectOpenClaw    = "openclaw"
	PackageRemovalEffectHermes      = "hermes"
)

// PackageRemovalEffect names what removing the package does beyond deleting
// AI-Intune's copy, or "" when it does nothing more. The console picks the
// sentence it shows from it.
func PackageRemovalEffect(packageID string) string {
	switch packageID {
	case agentadapter.ExecutorKindBATServer:
		return PackageRemovalEffectBATServer
	case agentadapter.ExecutorKindNodeRuntime:
		return PackageRemovalEffectNodeRuntime
	case agentadapter.ExecutorKindOpenClaw:
		return PackageRemovalEffectOpenClaw
	case agentadapter.ExecutorKindHermes:
		return PackageRemovalEffectHermes
	}
	return ""
}

// OpenClawRemovalSentence says what removing OpenClaw does. AI-Intune removes
// it only where it runs on the service the Agent installer wrote; the
// service stays, stopped and disabled, and the user's own data stays.
const OpenClawRemovalSentence = "AI-Intune stops OpenClaw, takes it out of systemd and deletes its copy, " +
	"including its rollback copies. Your OpenClaw data in ~/.openclaw stays, and OpenClaw does not run again until it is installed again."

// OpenClawLaunchdRemovalSentence says what removing OpenClaw does on a Mac,
// where it runs from AI-Intune's own LaunchAgent ai.openclaw.gateway.
const OpenClawLaunchdRemovalSentence = "AI-Intune stops OpenClaw, takes its LaunchAgent out of launchd, deletes that " +
	"LaunchAgent and deletes its copy, including its rollback copies. Your OpenClaw data in ~/.openclaw stays, and " +
	"OpenClaw does not run again until it is installed again."

// OpenClawTaskRemovalSentence says what removing OpenClaw does on Windows,
// where it runs in the Agent installer's task \clawctl\openclaw-gateway. The
// Agent cannot unregister that task, so it stays, disabled, as the installer
// left it.
const OpenClawTaskRemovalSentence = "AI-Intune stops OpenClaw, ends its gateway, disables the task " +
	model.OpenClawWindowsTask + " and deletes its copy, including its rollback copies. Your OpenClaw data in " +
	`%USERPROFILE%\.openclaw stays, and OpenClaw does not run again until it is installed again.`

// Caveats on handing OpenClaw back to the user's own install.
const (
	HandBackCaveatOwnVersionOlder     = "own_version_older"
	HandBackCaveatVersionOrderUnknown = "version_order_unknown"
)

// OpenClawHandBackSentence says what removing OpenClaw does where it runs
// from the user's own openclaw-gateway.service: the unit goes back to the
// user's own OpenClaw, and AI-Intune's release and drop-in go.
func OpenClawHandBackSentence(ownVersion, ownNode, release, caveat string) string {
	what := "its own copy"
	if release != "" {
		what = "its release " + release
	}
	s := fmt.Sprintf("AI-Intune hands OpenClaw back to your own install (version %s on %s) and deletes %s and its drop-in. "+
		"Your configuration and data in ~/.openclaw stay, including gateway.mode=local.", ownVersion, ownNode, what)
	switch caveat {
	case HandBackCaveatOwnVersionOlder:
		s += " Your own version is older than AI-Intune's release, which may have changed this data."
	case HandBackCaveatVersionOrderUnknown:
		s += " AI-Intune cannot tell whether your own version is older than its release."
	default:
		return s
	}
	return s + " If OpenClaw is running and your own version does not start, AI-Intune puts its release back and deletes nothing."
}

// handBackCaveat compares the user's own OpenClaw version with AI-Intune's
// release. Versions are dotted numbers (2026.6.10); anything else, or a
// release the Agent did not name, cannot be compared.
func handBackCaveat(own, release string) string {
	a, aok := dottedVersion(own)
	b, bok := dottedVersion(release)
	if !aok || !bok {
		return HandBackCaveatVersionOrderUnknown
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return HandBackCaveatOwnVersionOlder
			}
			return ""
		}
	}
	return ""
}

func dottedVersion(v string) ([]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil, false
	}
	var parts []int
	for _, segment := range strings.Split(v, ".") {
		n, err := strconv.Atoi(segment)
		if err != nil || n < 0 || strconv.Itoa(n) != segment {
			return nil, false
		}
		parts = append(parts, n)
	}
	return parts, true
}

// HermesRemovalSentence says what removing Hermes Agent does. What AI-Intune
// keeps for it is its settings file and its image; the data the user set up
// in Hermes is in its own folder and stays.
const HermesRemovalSentence = "AI-Intune stops Hermes Agent, takes it out of systemd and deletes its image and settings. " +
	"Your Hermes data in ~/.local/share/clawctl/hermes/data stays, and Hermes Agent does not run again until it is installed again."

// BATServerRemovalSentence says what removing BAT Server does. Unlike the
// AI CLIs, everything BAT Server keeps (its access token and data) is in
// AI-Intune's own folder, so it goes with the folder.
const BATServerRemovalSentence = "AI-Intune stops BAT Server, takes its service out of systemd and deletes its folder, " +
	"including the access token and data AI-Intune made there. A bat-server.service of your own stays."

// PackageRemovalStopsService says whether removing the package also stops
// and disables a service AI-Intune set up for it (BAT Server's user unit,
// the installer's openclaw-gateway.service and clawctl-hermes.service).
func PackageRemovalStopsService(packageID string) bool {
	return packageID == agentadapter.ExecutorKindBATServer || packageID == agentadapter.ExecutorKindOpenClaw ||
		packageID == agentadapter.ExecutorKindHermes
}

// installedElsewhere says whether the tool observation found a copy of the
// package that is not AI-Intune's, and where. A copy reached by name is
// judged by where its name resolves; a copy seen only as a running process
// is judged by its executable and script.
func installedElsewhere(tool *model.CLITool, root string) (string, bool) {
	if tool == nil || !tool.Present {
		return "", false
	}
	if tool.OnPath {
		path := firstNonEmptyPath(tool.RealPath, tool.Path)
		return path, !underManagedRoot(path, root)
	}
	if underManagedRoot(tool.RunningExe, root) || underManagedRoot(tool.RunningScript, root) ||
		underManagedRoot(tool.RealPath, root) {
		return "", false
	}
	return firstNonEmptyPath(tool.RealPath, tool.RunningScript, tool.RunningExe), true
}

func firstNonEmptyPath(paths ...string) string {
	for _, p := range paths {
		if p != "" {
			return p
		}
	}
	return ""
}

func underManagedRoot(p, root string) bool {
	if p == "" || root == "" {
		return false
	}
	// A Windows Agent's paths: drive paths, compared without case as
	// Windows compares them.
	if windowsPath(root) {
		p = strings.ReplaceAll(p, "/", `\`)
		if !windowsPath(p) {
			return false
		}
		p, root = strings.ToLower(p), strings.ToLower(root)
		return p == root || strings.HasPrefix(p, root+`\`)
	}
	if !strings.HasPrefix(p, "/") || !strings.HasPrefix(root, "/") {
		return false
	}
	p, root = path.Clean(p), path.Clean(root)
	return p == root || strings.HasPrefix(p, root+"/")
}

// PackageTitle is the name people know the package by, or its ID when the
// Hub has no title for it.
func PackageTitle(packageID string) string { return packageTitle(packageID) }

func packageTitle(packageID string) string {
	if contract, ok := agentadapter.ContractForPackage(packageID); ok && contract.Title != "" {
		return contract.Title
	}
	return packageID
}

// RemovablePackages lists the IDs of every app AI-Intune can remove, in
// order.
func RemovablePackages() []string { return agentadapter.RemovablePackages() }

// RemovablePackageTitles names every app AI-Intune can remove, in order.
func RemovablePackageTitles() []string {
	var titles []string
	for _, id := range agentadapter.RemovablePackages() {
		titles = append(titles, packageTitle(id))
	}
	return titles
}

// RemovalOS lists the operating systems where removing the package works.
func RemovalOS(packageID string) []string {
	contract, _ := agentadapter.ContractForPackage(packageID)
	return append([]string(nil), contract.RemovalOS...)
}

// osTitle is an operating system family as people write it.
func osTitle(family string) string {
	switch family {
	case "linux":
		return "Linux"
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	}
	return family
}

// osTitleList names operating system families as a sentence does: "Linux",
// "Linux and macOS", "Linux, macOS and Windows".
func osTitleList(families []string) string {
	titles := make([]string, len(families))
	for i, family := range families {
		titles[i] = osTitle(family)
	}
	if len(titles) < 2 {
		return strings.Join(titles, "")
	}
	return strings.Join(titles[:len(titles)-1], ", ") + " and " + titles[len(titles)-1]
}

func removablePackageList() string {
	titles := RemovablePackageTitles()
	if len(titles) < 2 {
		return strings.Join(titles, "")
	}
	return strings.Join(titles[:len(titles)-1], ", ") + " and " + titles[len(titles)-1]
}

type packageRemovalQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// planPackageRemoval reads and decides every target device.
func planPackageRemoval(q packageRemovalQueryer, packageID, scopeType, scopeID string) (agentadapter.Contract, []PackageRemovalDevice, error) {
	contract, ok := agentadapter.ContractForPackage(packageID)
	if !ok {
		return contract, nil, operatorError(OperatorCodePackageNotFound, "No package with this ID is known to this Hub.")
	}
	var machineIDs []string
	switch scopeType {
	case "machine":
		var id string
		err := q.QueryRow(`SELECT machine_id FROM machine_registry WHERE machine_id=?`, scopeID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) || scopeID == "" {
			return contract, nil, operatorError(OperatorCodeMachineNotFound, "Machine not found.")
		}
		if err != nil {
			return contract, nil, fmt.Errorf("store: read removal target: %w", err)
		}
		machineIDs = []string{id}
	case "channel":
		if scopeID != "canary" && scopeID != "stable" {
			return contract, nil, operatorError(OperatorCodePackageRemovalBadTarget,
				"A channel target must be canary or stable.")
		}
		rows, err := q.Query(`SELECT machine_id FROM machine_registry
		 WHERE channel=? AND retired_at IS NULL ORDER BY display_name, machine_id`, scopeID)
		if err != nil {
			return contract, nil, fmt.Errorf("store: read removal channel: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return contract, nil, fmt.Errorf("store: scan removal channel: %w", err)
			}
			machineIDs = append(machineIDs, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return contract, nil, fmt.Errorf("store: read removal channel: %w", err)
		}
	default:
		return contract, nil, operatorError(OperatorCodePackageRemovalBadTarget,
			"The target must be one device (machine) or one channel.")
	}
	if len(machineIDs) > MaxPackageRemovalDevices {
		return contract, nil, operatorError(OperatorCodePackageRemovalTooMany, fmt.Sprintf(
			"The target has %d devices; one removal can change at most %d.", len(machineIDs), MaxPackageRemovalDevices))
	}
	devices := make([]PackageRemovalDevice, 0, len(machineIDs))
	for _, id := range machineIDs {
		facts, err := readPackageRemovalFacts(q, contract, id)
		if err != nil {
			return contract, nil, err
		}
		devices = append(devices, evaluatePackageRemoval(contract, facts))
	}
	return contract, devices, nil
}

func readPackageRemovalFacts(q packageRemovalQueryer, contract agentadapter.Contract, machineID string) (packageRemovalFacts, error) {
	f := packageRemovalFacts{MachineID: machineID}
	var retiredAt, osName, channel sql.NullString
	if err := q.QueryRow(`SELECT display_name, retired_at, os, channel FROM machine_registry WHERE machine_id=?`,
		machineID).Scan(&f.DisplayName, &retiredAt, &osName, &channel); err != nil {
		return f, fmt.Errorf("store: read removal device: %w", err)
	}
	f.Retired = retiredAt.Valid && retiredAt.String != ""
	f.OSFamily = scriptcatalog.OSFamily(osName.String)
	policy, err := readExecutionPolicy(q, machineID)
	if err != nil {
		return f, err
	}
	f.MonitorOnly = policy.Mode != model.ExecutionManaged

	// A package with its own removal capability (BAT Server) needs that one
	// too; otherwise the base capability is asked for twice.
	packageCapability := contract.RemovalCapability
	if packageCapability == "" {
		packageCapability = model.PackageRemovalCapability
	}
	var jobsEnabled, capability, packageSupported sql.NullInt64
	err = q.QueryRow(`SELECT c.jobs_enabled, cap.supported, pkg.supported
	  FROM machine_checkins c
	  LEFT JOIN machine_job_capabilities cap
	    ON cap.machine_id=c.machine_id AND cap.sent_at=c.sent_at AND cap.capability=?
	  LEFT JOIN machine_job_capabilities pkg
	    ON pkg.machine_id=c.machine_id AND pkg.sent_at=c.sent_at AND pkg.capability=?
	 WHERE c.machine_id=? ORDER BY c.received_at DESC, c.rowid DESC LIMIT 1`,
		model.PackageRemovalCapability, packageCapability, machineID).Scan(&jobsEnabled, &capability, &packageSupported)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return f, fmt.Errorf("store: read removal check-in: %w", err)
	default:
		f.CheckedIn = true
		// An Agent that predates the field reports nothing; it runs jobs.
		f.JobsEnabled = !jobsEnabled.Valid || jobsEnabled.Int64 == 1
		f.Capability = capability.Valid && capability.Int64 == 1 &&
			packageSupported.Valid && packageSupported.Int64 == 1
	}

	var pending int
	if err := q.QueryRow(`SELECT COUNT(*) FROM jobs j JOIN desired_state d ON d.desired_id=j.desired_id
	 WHERE j.machine_id=? AND d.resource_kind=? AND d.resource_id=?
	   AND j.state NOT IN (?,?,?,?,?)`, machineID, contract.ExecutorKind, contract.PackageID,
		deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention).Scan(&pending); err != nil {
		return f, fmt.Errorf("store: read removal pending jobs: %w", err)
	}
	f.PendingJob = pending > 0

	if f.NeededBy, err = packageNeededBy(q, machineID, channel.String, contract.PackageID); err != nil {
		return f, err
	}
	if f.NeededBy == "" && contract.PackageID == agentadapter.ExecutorKindNodeRuntime {
		if f.NeededBy, err = openClawRunsOnManagedNode(q, machineID); err != nil {
			return f, err
		}
	}

	var payload, receivedAt string
	err = q.QueryRow(`SELECT payload, received_at FROM observed_latest WHERE machine_id=? AND kind=? AND subject=?`,
		machineID, KindManagedPackage, contract.PackageID).Scan(&payload, &receivedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return f, fmt.Errorf("store: read managed package: %w", err)
	default:
		var m model.ManagedPackage
		if json.Unmarshal([]byte(payload), &m) != nil || m.PackageID != contract.PackageID {
			m = model.ManagedPackage{PackageID: contract.PackageID, Error: "the stored measurement could not be read"}
		}
		f.Managed, f.ManagedReceivedAt = &m, parseTime(receivedAt)
	}
	if contract.PackageID == agentadapter.ExecutorKindOpenClaw {
		own, err := openClawOwnService(q, machineID)
		if err != nil {
			return f, err
		}
		if own != nil {
			f.OwnService, f.OwnVersion, f.OwnNode, f.OwnReason = own.UnitPath, own.OwnVersion, own.OwnNodePath, own.OwnReason
		}
		if f.OwnService != "" && f.CheckedIn {
			var handBack sql.NullInt64
			err := q.QueryRow(`SELECT cap.supported FROM machine_checkins c
			  JOIN machine_job_capabilities cap
			    ON cap.machine_id=c.machine_id AND cap.sent_at=c.sent_at AND cap.capability=?
			 WHERE c.machine_id=? ORDER BY c.received_at DESC, c.rowid DESC LIMIT 1`,
				model.PackageRemovalOpenClawHandBackCapability, machineID).Scan(&handBack)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return f, fmt.Errorf("store: read OpenClaw hand-back capability: %w", err)
			}
			f.HandBack = handBack.Valid && handBack.Int64 == 1
		}
	}
	// An openclaw command on the PATH is a CLI the user installed; AI-Intune's
	// OpenClaw is the gateway's release folder, which the managed-root
	// measurement covers, so the CLI does not hold its removal back.
	if contract.ProbeTool != "" && contract.PackageID != agentadapter.ExecutorKindOpenClaw {
		err = q.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind=? AND subject=?`,
			machineID, KindCLITool, contract.ProbeTool).Scan(&payload)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return f, fmt.Errorf("store: read tool observation: %w", err)
		default:
			var tool model.CLITool
			if json.Unmarshal([]byte(payload), &tool) == nil {
				f.Tool = &tool
			}
		}
	}
	return f, nil
}

// openClawRunsOnManagedNode returns "openclaw" when the latest OpenClaw
// measurement on the device found its gateway set up on AI-Intune's Node
// runtime with OpenClaw there to run, and "" otherwise. OpenClaw can stay on
// a device after its assignment is gone and still need that Node; the
// assignment check alone would miss it.
//
// The Agent installer writes an openclaw-gateway.service on AI-Intune's Node
// on every Linux machine, whether or not OpenClaw was ever installed. That
// unit alone does not need the Node: it counts only while its gateway runs
// (a main PID) or the OpenClaw folder it starts exists. The Agent checks its
// user services again before it deletes anything.
func openClawRunsOnManagedNode(q packageRemovalQueryer, machineID string) (string, error) {
	var payload string
	err := q.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind=? AND subject=?`,
		machineID, KindOpenClaw, KindOpenClaw).Scan(&payload)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("store: read OpenClaw measurement: %w", err)
	}
	var oc model.OpenClaw
	if json.Unmarshal([]byte(payload), &oc) != nil || oc.Install == nil {
		return "", nil
	}
	// On a Mac, AI-Intune writes its OpenClaw LaunchAgent only when it
	// installs OpenClaw, and always on its own Node runtime. The measurement
	// names that Node only while launchd has the job loaded, so AI-Intune's
	// property list alone counts.
	if oc.Install.Service == model.OpenClawServiceLaunchd && oc.Install.UnitFound && oc.Install.UnitManaged {
		return agentadapter.ExecutorKindOpenClaw, nil
	}
	// On Windows the Agent installer registers \clawctl\openclaw-gateway on
	// every device, and the launcher it runs only ever names AI-Intune's
	// Node. As on Linux, that task alone does not need the Node: it counts
	// while its gateway runs or the OpenClaw folder it starts exists.
	if oc.Install.Service == model.OpenClawServiceScheduledTask {
		if oc.Install.UnitFound && oc.Install.UnitManaged && (oc.Install.MainPID != 0 || oc.Install.RunningDirExists) {
			return agentadapter.ExecutorKindOpenClaw, nil
		}
		return "", nil
	}
	root := managedRootSuffix(agentadapter.ExecutorKindNodeRuntime) + "/"
	onManagedNode := strings.Contains(oc.Install.NodePath, root) || strings.Contains(oc.Install.ExecStart, root)
	if onManagedNode && (oc.Install.MainPID != 0 || oc.Install.RunningDirExists) {
		return agentadapter.ExecutorKindOpenClaw, nil
	}
	return "", nil
}

// openClawOwnService returns the latest OpenClaw measurement's install facts
// when they found the user's own openclaw-gateway.service, and nil when the
// unit is the one the Agent installer wrote, is missing, or was not measured.
// AI-Intune's OpenClaw on the user's own unit replaced that unit's ExecStart
// with a drop-in; removing it hands OpenClaw back to the unit's own command,
// which the measurement read. The Agent reads the unit again before it
// changes anything.
func openClawOwnService(q packageRemovalQueryer, machineID string) (*model.OpenClawInstall, error) {
	var payload string
	err := q.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind=? AND subject=?`,
		machineID, KindOpenClaw, KindOpenClaw).Scan(&payload)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("store: read OpenClaw measurement: %w", err)
	}
	var oc model.OpenClaw
	if json.Unmarshal([]byte(payload), &oc) != nil || oc.Install == nil {
		return nil, nil
	}
	// Hand-back reads a systemd user unit; a macOS LaunchAgent is not one.
	if oc.Install.Service == "" && oc.Install.UnitFound && !oc.Install.UnitManaged && oc.Install.UnitPath != "" {
		return oc.Install, nil
	}
	return nil, nil
}

// packageNeededBy returns the ID of a package assigned to the device whose
// catalog manifest depends on packageID, or "". Assigned means the latest
// desired state for that package's resource, on the device or its channel,
// installs it (a later removal unassigns it).
func packageNeededBy(q packageRemovalQueryer, machineID, channel, packageID string) (string, error) {
	rows, err := q.Query(`SELECT resource_kind, resource_id, spec FROM desired_state
	 WHERE (scope_type='machine' AND scope_id=?) OR (scope_type='channel' AND scope_id=?)
	 ORDER BY revision DESC, rowid DESC`, machineID, channel)
	if err != nil {
		return "", fmt.Errorf("store: read assigned packages: %w", err)
	}
	type assigned struct{ id, version string }
	var installs []assigned
	seen := map[string]bool{}
	for rows.Next() {
		var kind, id, spec string
		if err := rows.Scan(&kind, &id, &spec); err != nil {
			rows.Close()
			return "", fmt.Errorf("store: scan assigned packages: %w", err)
		}
		specKind, _, parseErr := model.ParseJobSpec([]byte(spec))
		if parseErr != nil || specKind == "" || specKind == "noop" {
			continue
		}
		key := kind + "\x00" + id
		if seen[key] {
			continue
		}
		seen[key] = true
		if specKind != model.PackageRemovalJobKind && id != packageID {
			installs = append(installs, assigned{id, specVersion(spec)})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", fmt.Errorf("store: read assigned packages: %w", err)
	}
	sort.Slice(installs, func(i, j int) bool { return installs[i].id < installs[j].id })
	for _, a := range installs {
		var raw string
		err := q.QueryRow(`SELECT manifest_json FROM catalog_manifests WHERE package_id=? AND package_version=?`,
			a.id, a.version).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("store: read assigned manifest: %w", err)
		}
		var manifest appcatalog.Manifest
		if json.Unmarshal([]byte(raw), &manifest) != nil {
			continue
		}
		for _, dependency := range manifest.Dependencies {
			if dependency.PackageID == packageID {
				return a.id, nil
			}
		}
	}
	return "", nil
}

func packageRemovalPreviewOf(contract agentadapter.Contract, scopeType, scopeID string,
	devices []PackageRemovalDevice, now time.Time,
) OperatorPackageRemovalPreview {
	p := OperatorPackageRemovalPreview{
		PackageID: contract.PackageID, PackageTitle: contract.Title, ScopeType: scopeType, ScopeID: scopeID,
		Devices: devices, PreviewedAt: now,
	}
	for _, d := range devices {
		switch d.Outcome {
		case PackageRemovalRemove:
			p.Removing++
		case PackageRemovalAlreadyAbsent:
			p.AlreadyAbsent++
		default:
			p.Refused++
		}
	}
	p.PreviewDigest = packageRemovalPreviewDigest(contract.PackageID, scopeType, scopeID, devices)
	return p
}

// packageRemovalPreviewDigest binds a confirmation to the decisions the
// operator saw, not to measurement times: a fresh observation that changes
// no decision does not make the preview stale.
func packageRemovalPreviewDigest(packageID, scopeType, scopeID string, devices []PackageRemovalDevice) string {
	type deviceDigest struct {
		MachineID   string                `json:"machine_id"`
		DisplayName string                `json:"display_name"`
		Outcome     PackageRemovalOutcome `json:"outcome"`
		Refusal     PackageRemovalRefusal `json:"refusal,omitempty"`
		NeededBy    string                `json:"needed_by,omitempty"`
		Path        string                `json:"path,omitempty"`
		Release     string                `json:"release,omitempty"`
	}
	body := struct {
		Version   string         `json:"version"`
		PackageID string         `json:"package_id"`
		ScopeType string         `json:"scope_type"`
		ScopeID   string         `json:"scope_id"`
		Devices   []deviceDigest `json:"devices"`
	}{Version: operatorPackageRemovalOperationVersion, PackageID: packageID, ScopeType: scopeType, ScopeID: scopeID,
		Devices: []deviceDigest{}}
	for _, d := range devices {
		body.Devices = append(body.Devices, deviceDigest{d.MachineID, d.DisplayName, d.Outcome, d.Refusal, d.NeededBy, d.Path, d.Release})
	}
	raw, _ := json.Marshal(body)
	return digestOf(string(raw))
}

// PreviewPackageRemoval reads what removing packageID from the target would
// change on each device.
func (s *Store) PreviewPackageRemoval(packageID, scopeType, scopeID string) (OperatorPackageRemovalPreview, error) {
	contract, devices, err := planPackageRemoval(s.rdb, packageID, scopeType, scopeID)
	if err != nil {
		return OperatorPackageRemovalPreview{}, err
	}
	return packageRemovalPreviewOf(contract, scopeType, scopeID, devices, s.now().UTC()), nil
}

func packageRemovalSubject(contract agentadapter.Contract, scopeType, scopeID, displayName string) string {
	if scopeType == "channel" {
		return contract.Title + " on the " + scopeID + " channel"
	}
	if displayName == "" {
		displayName = scopeID
	}
	return contract.Title + " on " + displayName
}

// ApplyPackageRemoval records the removal for every device the preview let
// through and opens a removal job for each device that has a copy.
func (s *Store) ApplyPackageRemoval(req OperatorPackageRemovalRequest) (OperatorPackageRemovalResult, error) {
	if strings.TrimSpace(req.Reason) != "" {
		var reasonErr error
		req.Reason, reasonErr = boundedtext.Reason(req.Reason)
		if reasonErr != nil {
			return OperatorPackageRemovalResult{}, operatorError(OperatorCodeReasonRequired, reasonErr.Error())
		}
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return OperatorPackageRemovalResult{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	if req.RequestDigest == "" {
		return OperatorPackageRemovalResult{}, operatorError(OperatorCodeRequestDigestRequired,
			"The request body digest is required.")
	}
	contract, known := agentadapter.ContractForPackage(req.PackageID)
	operation := operatorPackageRemovalOperationVersion + ":" + req.PackageID + ":" + req.ScopeType + ":" + req.ScopeID
	audit := req.Audit
	audit.Action, audit.Reason = AuditPackageRemoval, req.Reason
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, req.RequestDigest
	if req.ScopeType == "machine" {
		audit.MachineID = req.ScopeID
	}
	audit.Subject = req.PackageID + " on " + req.ScopeType + " " + req.ScopeID
	if known {
		audit.Subject = packageRemovalSubject(contract, req.ScopeType, req.ScopeID, "")
	}
	tx, err := s.beginWrite(context.Background(), "apply_package_removal")
	if err != nil {
		return OperatorPackageRemovalResult{}, fmt.Errorf("store: begin package removal: %w", err)
	}
	defer tx.Rollback()
	now := s.now().UTC().Truncate(time.Second)
	audit.At = now
	if req.ScopeType == "machine" {
		var name string
		if tx.QueryRow(`SELECT display_name FROM machine_registry WHERE machine_id=?`, req.ScopeID).Scan(&name) == nil && known {
			audit.Subject = packageRemovalSubject(contract, req.ScopeType, req.ScopeID, name)
		}
		var exists int
		if tx.QueryRow(`SELECT COUNT(*) FROM machine_registry WHERE machine_id=?`, req.ScopeID).Scan(&exists) == nil && exists == 0 {
			audit.MachineID = ""
		}
	}

	replayed, rejection, err := s.policyIdempotency(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit,
		func(raw string) (any, error) {
			var result OperatorPackageRemovalResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				return nil, err
			}
			if result.PackageID != req.PackageID || result.ScopeType != req.ScopeType || result.ScopeID != req.ScopeID ||
				result.AppliedAt.IsZero() || result.PreviewDigest != req.PreviewDigest || result.Replayed {
				return nil, errors.New("cached package removal receipt is invalid")
			}
			return result, nil
		}, "Returned the recorded package removal; nothing was changed again.")
	if err != nil {
		return OperatorPackageRemovalResult{}, err
	}
	if rejection != nil {
		return OperatorPackageRemovalResult{}, rejection
	}
	if replayed != nil {
		result := replayed.(OperatorPackageRemovalResult)
		result.Replayed, result.Audited = true, true
		return result, nil
	}
	reject := func(code, detail string) error {
		return s.policyReject(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, code, detail)
	}

	contract, devices, err := planPackageRemoval(tx, req.PackageID, req.ScopeType, req.ScopeID)
	if err != nil {
		var refusal *OperatorRequestError
		if errors.As(err, &refusal) {
			return OperatorPackageRemovalResult{}, reject(refusal.Code, refusal.Detail)
		}
		return OperatorPackageRemovalResult{}, err
	}
	if strings.TrimSpace(req.Reason) == "" {
		return OperatorPackageRemovalResult{}, reject(OperatorCodeReasonRequired, "A reason is required to remove an app.")
	}
	if req.PreviewDigest == "" {
		return OperatorPackageRemovalResult{}, reject(OperatorCodePreviewRequired,
			"Preview the removal first, then confirm with its preview digest.")
	}
	if req.PreviewDigest != packageRemovalPreviewDigest(req.PackageID, req.ScopeType, req.ScopeID, devices) {
		return OperatorPackageRemovalResult{}, reject(OperatorCodePreviewStale,
			"The devices changed after the preview. Preview the removal again.")
	}
	result := OperatorPackageRemovalResult{PackageID: contract.PackageID, PackageTitle: contract.Title,
		ScopeType: req.ScopeType, ScopeID: req.ScopeID, Devices: []PackageRemovalResultDevice{},
		AppliedAt: now, PreviewDigest: req.PreviewDigest}
	createdBy := "operator:" + firstNonEmptyPath(audit.AuthSubject, "unknown")
	var deviceAudits []AuditEntry
	for _, d := range devices {
		if d.Outcome == PackageRemovalRefused {
			result.Refused++
			continue
		}
		if !agentadapter.RemovalSupported(contract.PackageID, d.targetOS) {
			return OperatorPackageRemovalResult{}, fmt.Errorf("store: removal planned for %s on unsupported system %q", d.MachineID, d.targetOS)
		}
		spec, err := json.Marshal(model.PackageRemovalSpec{Kind: model.PackageRemovalJobKind,
			SchemaVersion: model.PackageRemovalSpecSchemaVersion, PackageID: contract.PackageID, TargetOS: d.targetOS})
		if err != nil {
			return OperatorPackageRemovalResult{}, fmt.Errorf("store: encode removal spec: %w", err)
		}
		desiredID, revision, err := createDesiredStateTx(tx, "machine", d.MachineID, contract.ExecutorKind,
			contract.PackageID, string(spec), createdBy, now)
		if err != nil {
			return OperatorPackageRemovalResult{}, err
		}
		row := PackageRemovalResultDevice{MachineID: d.MachineID, DisplayName: d.DisplayName, Outcome: d.Outcome,
			DesiredID: desiredID, Revision: int64(revision)}
		entry := audit
		entry.MachineID, entry.Subject = d.MachineID, packageRemovalSubject(contract, "machine", d.MachineID, d.DisplayName)
		if d.Outcome == PackageRemovalRemove {
			row.JobID, err = createManagedJobTx(tx, d.MachineID, desiredID, revision, NewJob{
				ArtifactDigest: model.SpecDigest(spec), Irreversible: true,
				ExecutionTimeout: model.PackageRemovalTimeoutSeconds,
			}, now)
			if err != nil {
				return OperatorPackageRemovalResult{}, fmt.Errorf("store: create removal job: %w", err)
			}
			entry.Detail = fmt.Sprintf("Asked the Agent to remove AI-Intune's copy of %s (job %s, revision %d).",
				contract.Title, row.JobID, revision)
		} else {
			entry.Detail = fmt.Sprintf("Recorded that %s should be absent (revision %d); AI-Intune's copy was already gone, so no job runs.",
				contract.Title, revision)
		}
		entry.OK = true
		deviceAudits = append(deviceAudits, entry)
		result.Devices = append(result.Devices, row)
	}
	if len(result.Devices) == 0 {
		return OperatorPackageRemovalResult{}, reject(OperatorCodePackageRemovalNoDevice,
			"No device in the target can take this removal. The preview says why for each device.")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return OperatorPackageRemovalResult{}, fmt.Errorf("store: encode package removal receipt: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO operator_idempotency
	 (idempotency_key,operation,request_digest,outcome,response_json,created_at)
	 VALUES (?,?,?,'ok',?,?)`, req.IdempotencyKey, operation, req.RequestDigest, string(raw), fmtTime(now)); err != nil {
		return OperatorPackageRemovalResult{}, fmt.Errorf("store: persist package removal receipt: %w", err)
	}
	for _, entry := range deviceAudits {
		if err := s.recordAuditTx(tx, entry); err != nil {
			return OperatorPackageRemovalResult{}, fmt.Errorf("store: record package removal audit: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return OperatorPackageRemovalResult{}, fmt.Errorf("store: commit package removal: %w", err)
	}
	result.Audited = true
	return result, nil
}

// packageRemovalEvidenceReady is the executor evidence a removal job needs
// to succeed: a passed check, by this machine's lease, that the managed root
// of the job's package no longer exists. It says nothing about the device
// being clean; the observation loop confirms that (FleetManagedPackages).
func (s *Store) packageRemovalEvidenceReady(jobID string) (wired, required, ready bool, err error) {
	var state deploy.JobState
	var resourceKind, resourceID, rawSpec string
	err = s.rdb.QueryRow(`
SELECT jobs.state,desired_state.resource_kind,desired_state.resource_id,desired_state.spec
  FROM jobs JOIN desired_state ON desired_state.desired_id=jobs.desired_id
 WHERE jobs.job_id=?`, jobID).Scan(&state, &resourceKind, &resourceID, &rawSpec)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, false, ErrJobNotFound
	}
	if err != nil {
		return false, false, false, fmt.Errorf("store: inspect package removal job: %w", err)
	}
	kind, _, parseErr := model.ParseJobSpec([]byte(rawSpec))
	if parseErr != nil || kind != model.PackageRemovalJobKind {
		return false, false, false, nil
	}
	if deploy.IsTerminal(state) {
		return true, false, false, nil
	}
	var spec model.PackageRemovalSpec
	contract, ok := agentadapter.ContractForPackage(resourceID)
	if json.Unmarshal([]byte(rawSpec), &spec) != nil || !ok || spec.PackageID != resourceID ||
		contract.ExecutorKind != resourceKind {
		return true, true, false, nil
	}
	rows, err := s.rdb.Query(`
SELECT verification_results.command, COALESCE(verification_results.stdout_excerpt,'')
  FROM verification_results JOIN jobs ON jobs.job_id=verification_results.job_id
 WHERE verification_results.job_id=?
   AND verification_results.rule_id=?
   AND verification_results.exit_code=0
   AND verification_results.passed=1
   AND verification_results.producer_kind=?
   AND verification_results.producer_id=jobs.machine_id
   AND verification_results.evidence_role=?
   AND verification_results.authority=?`, jobID, model.PackageRemovalVerificationRuleID,
		JobVerificationProducerExecutorAgent, JobVerificationRoleExecutor, JobVerificationAuthorityMachineLease)
	if err != nil {
		return true, true, false, fmt.Errorf("store: read package removal evidence: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var command, stdout string
		if err := rows.Scan(&command, &stdout); err != nil {
			return true, true, false, fmt.Errorf("store: scan package removal evidence: %w", err)
		}
		if packageRemovalEvidenceMatches(command, stdout, spec.PackageID) {
			return true, true, true, rows.Err()
		}
	}
	return true, true, false, rows.Err()
}

// packageRemovalEvidenceMatches says whether one passed check names the
// managed root of packageID and reports it absent.
func packageRemovalEvidenceMatches(command, stdout, packageID string) bool {
	root, found := strings.CutPrefix(command, "test ! -e ")
	return found && validManagedRoot(root, packageID) &&
		strings.TrimSpace(stdout) == model.PackageRemovalVerificationStdout
}

// managedRootSuffix is the tail every managed root has on a supported OS:
// ~/.local/share/clawctl/<id>, or for Hermes Agent, whose data stays, its
// settings file ~/.config/clawctl/hermes.env. The Agent derives the root
// itself; the Hub only checks its shape.
func managedRootSuffix(packageID string) string {
	return managedinstall.RootSuffix(packageID)
}

const (
	maxManagedRootBytes    = 1024
	maxManagedReleaseBytes = 128
	maxManagedErrorBytes   = 512
)

// managedPackageObservations keeps the rows of a batch that measure a package
// the Agent can remove, once each. A row whose root has the wrong shape is
// kept as a failed measurement rather than dropped, so the removal preview
// says the measurement could not be used instead of saying nothing was seen.
func managedPackageObservations(in []model.ManagedPackage) []model.ManagedPackage {
	removable := map[string]bool{}
	for _, id := range agentadapter.RemovablePackages() {
		removable[id] = true
	}
	seen := map[string]bool{}
	var out []model.ManagedPackage
	for _, m := range in {
		if !removable[m.PackageID] || seen[m.PackageID] {
			continue
		}
		seen[m.PackageID] = true
		m.Root, _, _ = boundedtext.Scrub(m.Root, maxManagedRootBytes)
		m.Current, _, _ = boundedtext.Scrub(m.Current, maxManagedReleaseBytes)
		if m.Error != "" {
			m.Error, _, _ = boundedtext.Scrub(m.Error, maxManagedErrorBytes)
		} else if !validManagedRoot(m.Root, m.PackageID) {
			m.Error = "the Agent reported a managed root with an unexpected path"
		}
		if m.Error != "" || !m.Present {
			m.Present, m.Current, m.Releases = false, "", 0
		}
		if m.Releases < 0 {
			m.Releases = 0
		}
		out = append(out, m)
	}
	return out
}

// validManagedRoot says whether root has the shape of packageID's managed
// root: an absolute path ending in its tail, with no step that walks out of
// it. A Windows Agent reports a drive path with backslashes
// (C:\Users\ana\.local\share\clawctl\grok); the Hub reads it as text, since
// the Hub itself runs on Linux.
func validManagedRoot(root, packageID string) bool {
	suffix := managedRootSuffix(packageID)
	if windowsPath(root) {
		// The home must be more than a bare drive, as on Linux it must be
		// more than /.
		suffix = strings.ReplaceAll(suffix, "/", `\`)
		return strings.HasSuffix(root, suffix) && len(root) > len(suffix)+len("C:")
	}
	return strings.HasPrefix(root, "/") && path.Clean(root) == root &&
		strings.HasSuffix(root, suffix) && len(root) > len(suffix)
}

// windowsPath says whether p is a clean absolute Windows path on a drive:
// a letter, a colon, then backslash-separated names, none empty, . or ..,
// and no forward slash.
func windowsPath(p string) bool {
	if len(p) < 4 || p[1] != ':' || p[2] != '\\' || strings.ContainsRune(p, '/') {
		return false
	}
	if c := p[0] | 0x20; c < 'a' || c > 'z' {
		return false
	}
	for _, name := range strings.Split(p[3:], `\`) {
		if name == "" || name == "." || name == ".." {
			return false
		}
	}
	return true
}

// FleetManagedPackage is the latest measurement of AI-Intune's own copy of
// one package on one device.
type FleetManagedPackage struct {
	MachineID string
	model.ManagedPackage
	MeasuredAt time.Time
	ReceivedAt time.Time
}

// FleetManagedPackages reads every device's latest managed-root measurement.
// It is what confirms a removal: the install report calls a removal done only
// when this measurement no longer finds the copy.
func (s *Store) FleetManagedPackages() ([]FleetManagedPackage, error) {
	return s.managedPackages("")
}

// MachineManagedPackages reads one device's latest managed-root measurement:
// the apps AI-Intune installed there and whether they are still present.
func (s *Store) MachineManagedPackages(machineID string) ([]FleetManagedPackage, error) {
	if machineID == "" {
		return nil, nil
	}
	return s.managedPackages(machineID)
}

// managedPackages reads every device's measurement, or one device's when
// machineID is set.
func (s *Store) managedPackages(machineID string) ([]FleetManagedPackage, error) {
	query := `
SELECT o.machine_id, o.subject, o.payload, o.measured_at, o.received_at
  FROM observed_latest o
 WHERE o.kind = ?`
	args := []any{KindManagedPackage}
	if machineID != "" {
		query += ` AND o.machine_id = ?`
		args = append(args, machineID)
	}
	rows, err := s.rdb.Query(query+`
 ORDER BY o.machine_id ASC, o.subject ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read managed packages: %w", err)
	}
	defer rows.Close()
	var out []FleetManagedPackage
	seen := map[string]bool{}
	for rows.Next() {
		var machineID, subject, payload, measured, received string
		if err := rows.Scan(&machineID, &subject, &payload, &measured, &received); err != nil {
			return nil, fmt.Errorf("store: scan managed packages: %w", err)
		}
		key := machineID + "\x00" + subject
		if seen[key] {
			continue
		}
		seen[key] = true
		m, ok := unmarshalInto[model.ManagedPackage](payload)
		if !ok || m.PackageID != subject {
			// A row the Hub cannot read is a failed measurement, not a missing one:
			// a removal must not read as confirmed because its evidence is garbled.
			m = model.ManagedPackage{PackageID: subject, Error: "the stored measurement could not be read"}
		}
		out = append(out, FleetManagedPackage{MachineID: machineID, ManagedPackage: m,
			MeasuredAt: parseTime(measured), ReceivedAt: parseTime(received)})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read managed packages: %w", err)
	}
	return out, nil
}
