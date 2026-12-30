package state

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
)

// The judge writes every reason and finding from the templates below. The
// API, the CLI and the daily report read the English sentence; the console
// reads it back with ParseSentence and shows catalog text keyed by the same
// codes, so a Traditional Chinese page still reads in Chinese.
//
// Give new wording a new code and catalog entry. Stored sentences still
// need their original templates to read back in both languages.
const (
	sayOpenClawUnobserved  phrase.Code = "openclaw_unobserved"
	sayOpenClawAbsent      phrase.Code = "openclaw_absent"
	sayOpenClawScanOff     phrase.Code = "openclaw_scan_off"
	sayOpenClawScanUnknown phrase.Code = "openclaw_scan_unknown"
	sayOpenClawStopped     phrase.Code = "openclaw_stopped"
	sayOpenClawDatabase    phrase.Code = "openclaw_database"
	sayOpenClawNoTasks     phrase.Code = "openclaw_no_tasks"
	sayOpenClawStalled     phrase.Code = "openclaw_stalled"
	sayTaskAhead           phrase.Code = "task_ahead"
	sayTaskAgo             phrase.Code = "task_ago"

	sayArtifactUnmeasured phrase.Code = "artifact_unmeasured"
	sayArtifactUnreadable phrase.Code = "artifact_unreadable"
	sayArtifactMissing    phrase.Code = "artifact_missing"
	sayArtifactNoTime     phrase.Code = "artifact_no_time"
	sayArtifactStale      phrase.Code = "artifact_stale"
	sayArtifactAhead      phrase.Code = "artifact_ahead"
	sayArtifactFresh      phrase.Code = "artifact_fresh"

	sayEventsUnreadable     phrase.Code = "events_unreadable"
	sayEventsReported       phrase.Code = "events_reported"
	sayEventsQuiet          phrase.Code = "events_quiet"
	sayEventsUndeclared     phrase.Code = "events_undeclared"
	sayEventsUndeclaredMore phrase.Code = "events_undeclared_more"
	sayEventsMalformed      phrase.Code = "events_malformed"
	sayEventsMalformedOne   phrase.Code = "events_malformed_one"

	sayIdentityShared    phrase.Code = "identity_shared"
	sayIdentityConflict  phrase.Code = "identity_conflict"
	sayNeverCheckedIn    phrase.Code = "never_checked_in"
	sayNeverReported     phrase.Code = "never_reported"
	sayUnreachable       phrase.Code = "unreachable"
	sayUnreachableAt     phrase.Code = "unreachable_at"
	sayUnreachableSince  phrase.Code = "unreachable_since"
	sayUnreachableLinger phrase.Code = "unreachable_linger"
	sayLingerOff         phrase.Code = "linger_off"

	sayAgentRestartsManual  phrase.Code = "agent_restarts_manual"
	sayAgentRestartsUnknown phrase.Code = "agent_restarts_unknown"
	sayAgentCrashLoop       phrase.Code = "agent_crash_loop"
	sayAgentSystemdOnce     phrase.Code = "agent_systemd_once"
	sayAgentSystemdRestart  phrase.Code = "agent_systemd_restarts"
	sayMachineReboots       phrase.Code = "machine_reboots"
	sayObservationStale     phrase.Code = "observation_stale"
	sayObservationMissing   phrase.Code = "observation_missing"
	sayDiskLow              phrase.Code = "disk_low"
	sayDiskCritical         phrase.Code = "disk_critical"
	sayDiskWarning          phrase.Code = "disk_warning"
	sayDiskFreeLow          phrase.Code = "disk_free_low"
	sayDiskFreeCritical     phrase.Code = "disk_free_critical"
	sayDiskFreeWarning      phrase.Code = "disk_free_warning"

	sayCredentialExpiryAhead         phrase.Code = "credential_expiry_ahead"
	sayCredentialGrace               phrase.Code = "credential_grace"
	sayCredentialGraceWatched        phrase.Code = "credential_grace_watched"
	sayCredentialGraceOnce           phrase.Code = "credential_grace_once"
	sayCredentialExpired             phrase.Code = "credential_expired"
	sayCredentialExpiredAgo          phrase.Code = "credential_expired_ago"
	sayCredentialStopped             phrase.Code = "credential_renewals_stopped"
	sayCredentialStoppedOnce         phrase.Code = "credential_stopped_once"
	sayCredentialNeverRenewed        phrase.Code = "credential_never_renewed"
	sayCredentialPeer                phrase.Code = "credential_peer"
	sayCredentialPeerOnce            phrase.Code = "credential_peer_once"
	sayCredentialPeerAhead           phrase.Code = "credential_peer_ahead"
	sayCredentialPeerRecent          phrase.Code = "credential_peer_recent"
	sayCredentialPeerOthers          phrase.Code = "credential_peer_others"
	sayCredentialPeerOther           phrase.Code = "credential_peer_other"
	sayCredentialPeerTail            phrase.Code = "credential_peer_tail"
	sayCredentialSignInAgain         phrase.Code = "credential_sign_in_again"
	sayCredentialExpiresSoon         phrase.Code = "credential_expires_soon"
	sayCredentialExpiresIn           phrase.Code = "credential_expires_in"
	sayCredentialFailed              phrase.Code = "credential_failed"
	sayCredentialInvalid             phrase.Code = "credential_invalid"
	sayCredentialSavedSigninInvalid  phrase.Code = "credential_saved_signin_invalid"
	sayCredentialUnparseable         phrase.Code = "credential_unparseable"
	sayCredentialUnparseableNoExpiry phrase.Code = "credential_unparseable_no_expiry"
	sayCredentialUnknown             phrase.Code = "credential_unknown"
	sayCredentialNoExpiry            phrase.Code = "credential_no_expiry"
	sayCredentialUnreported          phrase.Code = "credential_unreported"
	sayCredentialUnrecognized        phrase.Code = "credential_unrecognized"
	sayClockSkew                     phrase.Code = "clock_skew"
	sayOOMKills                      phrase.Code = "oom_kills"
	sayOnline                        phrase.Code = "online"
	sayOnlineTaskAhead               phrase.Code = "online_task_ahead"
	sayOnlineTaskAgo                 phrase.Code = "online_task_ago"

	sayAIFileSymlink                    phrase.Code = "ai_file_symlink"
	sayAIFileAlias                      phrase.Code = "ai_file_alias"
	sayAIFileNotRegular                 phrase.Code = "ai_file_not_regular"
	sayAIFileTooLarge                   phrase.Code = "ai_file_too_large"
	sayAIFileUnsafePermissions          phrase.Code = "ai_file_unsafe_permissions"
	sayAIFileUnreadable                 phrase.Code = "ai_file_unreadable"
	sayAIFileHelperUnreadable           phrase.Code = "ai_file_helper_unreadable"
	sayAIFileParseFailed                phrase.Code = "ai_file_parse_failed"
	sayAIFileWriteFailed                phrase.Code = "ai_file_write_failed"
	sayAIFileConcurrentChange           phrase.Code = "ai_file_concurrent_change"
	sayAIFileTakeover                   phrase.Code = "ai_file_takeover"
	sayAIFileDrifted                    phrase.Code = "ai_file_drifted"
	sayAIFileSecret                     phrase.Code = "ai_file_secret"
	sayAIAgentRejectedBundleInvalid     phrase.Code = "ai_agent_rejected_bundle_invalid"
	sayAIAgentRejectedSignatureInvalid  phrase.Code = "ai_agent_rejected_signature_invalid"
	sayAIAgentRejectedKeyMismatch       phrase.Code = "ai_agent_rejected_key_mismatch"
	sayAIAgentRejectedMachineMismatch   phrase.Code = "ai_agent_rejected_machine_mismatch"
	sayAIAgentRejectedRevisionRollback  phrase.Code = "ai_agent_rejected_revision_rollback"
	sayAIAgentRejectedNotYetValid       phrase.Code = "ai_agent_rejected_not_yet_valid"
	sayAIAgentRejectedExpired           phrase.Code = "ai_agent_rejected_expired"
	sayAIAgentRejectedRoleInvalid       phrase.Code = "ai_agent_rejected_role_invalid"
	sayAIHelperRejectedConfigInvalid    phrase.Code = "ai_helper_rejected_config_invalid"
	sayAIHelperRejectedInboxUnsafe      phrase.Code = "ai_helper_rejected_inbox_unsafe"
	sayAIHelperRejectedBundleInvalid    phrase.Code = "ai_helper_rejected_bundle_invalid"
	sayAIHelperRejectedSignatureInvalid phrase.Code = "ai_helper_rejected_signature_invalid"
	sayAIHelperRejectedKeyMismatch      phrase.Code = "ai_helper_rejected_key_mismatch"
	sayAIHelperRejectedMachineMismatch  phrase.Code = "ai_helper_rejected_machine_mismatch"
	sayAIHelperRejectedRevisionRollback phrase.Code = "ai_helper_rejected_revision_rollback"
	sayAIHelperRejectedNotYetValid      phrase.Code = "ai_helper_rejected_not_yet_valid"
	sayAIHelperRejectedExpired          phrase.Code = "ai_helper_rejected_expired"
	sayAIHelperRejectedRoleInvalid      phrase.Code = "ai_helper_rejected_role_invalid"

	historyIdentityShared         phrase.Code = "history_identity_shared"
	historyIdentityConflict       phrase.Code = "history_identity_conflict"
	historyOnline                 phrase.Code = "history_online"
	historyUnreachable            phrase.Code = "history_unreachable"
	historyObservationStale       phrase.Code = "history_observation_stale"
	historyOpenClawStalled        phrase.Code = "history_openclaw_stalled"
	historyTaskAgo                phrase.Code = "history_task_ago"
	historyArtifactFresh          phrase.Code = "history_artifact_fresh"
	historyArtifactStale          phrase.Code = "history_artifact_stale"
	historyCredentialGrace        phrase.Code = "history_credential_grace"
	historyCredentialGraceWatched phrase.Code = "history_credential_grace_watched"
	historyCredentialGraceOnce    phrase.Code = "history_credential_grace_once"
	historyCredentialStopped      phrase.Code = "history_credential_renewals_stopped"
	historyCredentialStoppedOnce  phrase.Code = "history_credential_stopped_once"
	historyCredentialNeverRenewed phrase.Code = "history_credential_never_renewed"
)

var sentenceTemplates = map[phrase.Code]string{
	sayOpenClawUnobserved:  "No OpenClaw observation from this device yet",
	sayOpenClawAbsent:      "OpenClaw is not installed on this device",
	sayOpenClawScanOff:     "OpenClaw process detection is off: %s",
	sayOpenClawScanUnknown: "OpenClaw process detection did not report this round: upgrade this device's agent to the Hub's version",
	sayOpenClawStopped:     "The node just checked in, but the OpenClaw process is not running",
	sayOpenClawDatabase:    "The OpenClaw state database cannot be read: %s",
	sayOpenClawNoTasks:     "OpenClaw is installed, but there is no record of any task run; it has never finished anything",
	sayOpenClawStalled:     "No task has finished for %v (the process is still running)",
	sayTaskAhead:           "The last finished task is dated %v ahead of now",
	sayTaskAgo:             "The last task finished %v ago",

	sayArtifactUnmeasured: "%s artifact %s has not been measured yet",
	sayArtifactUnreadable: "%s artifact %s cannot be seen: %s",
	sayArtifactMissing:    "%s should produce %s, but that file does not exist — %s",
	sayArtifactNoTime:     "%s artifact %s exists, but its time cannot be read",
	sayArtifactStale:      "%s artifact %s has not been updated for %v (expected within %v) — %s",
	sayArtifactAhead:      "%s artifact %s is dated %v ahead of now",
	sayArtifactFresh:      "%s artifact %s was updated %v ago",

	sayEventsUnreadable:     "%s event stream %s cannot be read: %s",
	sayEventsReported:       "%s, over the last %v, reported %s — %s",
	sayEventsQuiet:          "%s, over the last %v, did not report %s",
	sayEventsUndeclared:     "%s undeclared events: %s",
	sayEventsUndeclaredMore: ", plus %d more kinds not listed",
	sayEventsMalformed:      "%s event stream has %d lines that cannot be parsed",
	sayEventsMalformedOne:   "%s event stream has 1 line that cannot be parsed",

	sayIdentityShared:    "This device reports more than one machine identity",
	sayIdentityConflict:  "Identity conflict: this device reports more than one machine identity",
	sayNeverCheckedIn:    "On the roster but has never checked in",
	sayNeverReported:     "Never checked in; counted in the managed total",
	sayUnreachable:       "Unreachable for %v (last check-in %s)",
	sayUnreachableAt:     "No check-in since %s; marked unreachable at %s",
	sayUnreachableSince:  "No check-in since %s; unreachable since %s",
	sayUnreachableLinger: "; linger is off, so logging out stops the agent",
	sayLingerOff:         "linger is off: logging out stops the systemd --user unit",

	sayAgentRestartsManual:  "The agent restarted %d times in an hour; systemd restart count=0",
	sayAgentRestartsUnknown: "The agent restarted %d times in an hour; restart cause unknown",
	sayAgentCrashLoop:       "The agent restarted %d times in an hour; crash-loop",
	sayAgentSystemdOnce:     " (systemd restarted it once)",
	sayAgentSystemdRestart:  " (systemd restarted it %d times)",
	sayMachineReboots:       "This device rebooted %d times in an hour",
	sayObservationStale:     "The agent is online, but its state data has not been updated for %v",
	sayObservationMissing:   "Checked in, but has not sent a complete observation yet",
	sayDiskLow:              "Only %s of disk left (%d%% used) — writes can start failing at any time",
	sayDiskCritical:         "Disk %d%% used, only %s left",
	sayDiskWarning:          "Disk %d%% used",
	sayDiskFreeLow:          "Only %s of disk free — writes can start failing at any time",
	sayDiskFreeCritical:     "Only %d%% of disk free (%s)",
	sayDiskFreeWarning:      "Only %d%% of disk free",

	sayCredentialExpiryAhead:         "%s sign-in expiry is %v ahead of now",
	sayCredentialGrace:               "%s sign-in expired %v ago. This kind of ticket lives %v and renews on use; it counts as stuck only if it has not renewed in another %v",
	sayCredentialGraceWatched:        " (watched for %v, it renewed itself %d times)",
	sayCredentialGraceOnce:           " (watched for %v, it renewed itself once)",
	sayCredentialExpired:             "%s sign-in has expired",
	sayCredentialExpiredAgo:          "%s sign-in expired %v ago",
	sayCredentialStopped:             ", in the %v before it renewed itself %d times and has now stopped",
	sayCredentialStoppedOnce:         ", in the %v before it renewed itself once and has now stopped",
	sayCredentialNeverRenewed:        ", no renewal in %v of watching",
	sayCredentialPeer:                " — in that time the same provider's sign-in on %s renewed itself %d times",
	sayCredentialPeerOnce:            " — in that time the same provider's sign-in on %s renewed itself once",
	sayCredentialPeerAhead:           " (dated %v ahead of now)",
	sayCredentialPeerRecent:          " (latest %v ago)",
	sayCredentialPeerOthers:          ", and %d more devices are renewing too",
	sayCredentialPeerOther:           ", and 1 more device is renewing too",
	sayCredentialPeerTail:            "; the %s provider still renews, but this device's session stopped renewing",
	sayCredentialSignInAgain:         " — sign in again",
	sayCredentialExpiresSoon:         "%s sign-in expires soon",
	sayCredentialExpiresIn:           "%s sign-in expires in %v",
	sayCredentialFailed:              "%s's last real request failed",
	sayCredentialInvalid:             "%s credential invalid: %s",
	sayCredentialSavedSigninInvalid:  "%s saved sign-in invalid: %s",
	sayCredentialUnparseable:         "%s credential unparseable: %s",
	sayCredentialUnparseableNoExpiry: "%s credential unparseable: the expiry time cannot be read",
	sayCredentialUnknown:             "%s sign-in state is unknown: %s",
	sayCredentialNoExpiry:            "%s sign-in state is unknown: the expiry time cannot be read",
	sayCredentialUnreported:          "%s sign-in reported no state: upgrade this device's agent to the Hub's version",
	sayCredentialUnrecognized:        "%s sign-in reported an unrecognized state %q: upgrade this device's agent to the Hub's version",
	sayClockSkew:                     "This device's clock differs from the Hub by %v — the times it reports cannot be trusted (liveness is not affected)",
	sayOOMKills:                      "Recent OOM kills: review machine memory evidence",
	sayOnline:                        "Checked in %v ago",
	sayOnlineTaskAhead:               "; the last finished task is dated %v ahead of now",
	sayOnlineTaskAgo:                 "; the last task finished %v ago",

	sayAIFileSymlink:                    "%s or a folder above it is a symbolic link: replace the link with a regular file or folder",
	sayAIFileAlias:                      "%s has more than one hard link: replace it with a copy that has a single link",
	sayAIFileNotRegular:                 "%s is not a regular file: replace it with a regular file",
	sayAIFileTooLarge:                   "%s is larger than 64 KiB: reduce it to 64 KiB or less",
	sayAIFileUnsafePermissions:          "%s or a folder above it is owned or writable by a non-administrator: make administrators the owner and the only writers",
	sayAIFileUnreadable:                 "The agent cannot read %s: make it readable by every user on this device",
	sayAIFileHelperUnreadable:           "The policy helper cannot read %s: check the disk on this device",
	sayAIFileParseFailed:                "%s cannot be parsed: correct its syntax",
	sayAIFileWriteFailed:                "The policy helper could not write %s: check free disk space and folder permissions on this device",
	sayAIFileConcurrentChange:           "%s keeps changing while the policy helper writes it: stop the other program that writes it",
	sayAIFileTakeover:                   "%s was not written by the policy helper and differs from the role: review a takeover on the device page",
	sayAIFileDrifted:                    "%s no longer matches the role: review a restore on the device page",
	sayAIFileSecret:                     "%s contains a credential: remove it from the file and rotate that credential",
	sayAIAgentRejectedBundleInvalid:     "The agent could not read the AI policy: upgrade this device's agent to the Hub's version",
	sayAIAgentRejectedSignatureInvalid:  "The agent could not verify the AI policy signature: upgrade this device's agent to the Hub's version",
	sayAIAgentRejectedKeyMismatch:       "The agent trusts a different AI policy signing key: re-run the policy helper install on this device",
	sayAIAgentRejectedMachineMismatch:   "The AI policy names a different device than this agent: collect diagnostics from this device",
	sayAIAgentRejectedRevisionRollback:  "The agent holds a newer AI policy than the Hub issued: check the Hub's clock",
	sayAIAgentRejectedNotYetValid:       "The agent finds the AI policy not yet valid by this device's clock: correct this device's clock",
	sayAIAgentRejectedExpired:           "The agent finds the AI policy expired by this device's clock: correct this device's clock",
	sayAIAgentRejectedRoleInvalid:       "The agent refused the AI role document: upgrade this device's agent to the Hub's version",
	sayAIHelperRejectedConfigInvalid:    "The policy helper configuration cannot be used: re-run the policy helper install on this device",
	sayAIHelperRejectedInboxUnsafe:      "The policy helper cannot read the AI policy folder safely: make the agent account or administrators the only owners and writers of that folder and each folder above it, with no links",
	sayAIHelperRejectedBundleInvalid:    "The policy helper could not read the AI policy: re-install the policy helper at the Hub's version",
	sayAIHelperRejectedSignatureInvalid: "The policy helper could not verify the AI policy signature: re-install the policy helper at the Hub's version",
	sayAIHelperRejectedKeyMismatch:      "The policy helper trusts a different AI policy signing key: re-run the policy helper install on this device",
	sayAIHelperRejectedMachineMismatch:  "The policy helper is installed for a different device: re-run the policy helper install on this device",
	sayAIHelperRejectedRevisionRollback: "The policy helper holds a newer AI policy than the Hub issued: check the Hub's clock",
	sayAIHelperRejectedNotYetValid:      "The policy helper finds the AI policy not yet valid by this device's clock: correct this device's clock",
	sayAIHelperRejectedExpired:          "The policy helper finds the AI policy expired by this device's clock: correct this device's clock",
	sayAIHelperRejectedRoleInvalid:      "The policy helper refused the AI role document: re-install the policy helper at the Hub's version",

	historyIdentityShared:         "More than one device uses the same identity",
	historyIdentityConflict:       "Identity conflict: more than one device uses the same device ID; both rows are kept",
	historyOnline:                 "Checking in on schedule",
	historyUnreachable:            "Check-ins stopped",
	historyObservationStale:       "The agent stayed online, but its state data stopped updating",
	historyOpenClawStalled:        "Tasks stopped finishing while the process kept running",
	historyTaskAgo:                "A task finished",
	historyArtifactFresh:          "%s artifact %s was updated",
	historyArtifactStale:          "%s artifact %s stopped being updated (expected within %v) — %s",
	historyCredentialGrace:        "%s sign-in expired; this kind of ticket lives %v and renews on use",
	historyCredentialGraceWatched: " (it had renewed itself %d times)",
	historyCredentialGraceOnce:    " (it had renewed itself once)",
	historyCredentialStopped:      ". It renewed itself %d times before stopping",
	historyCredentialStoppedOnce:  ". It renewed itself once before stopping",
	historyCredentialNeverRenewed: ", no renewal while watched",
}

var sentenceShapes = judgeShapes(true)

func judgeShapes(current bool) []phrase.Shape {
	unreachable := []phrase.Code{sayUnreachable}
	restarts := []phrase.Code{sayAgentSystemdRestart}
	watched := []phrase.Code{sayCredentialGraceWatched}
	peers := []phrase.Code{sayCredentialPeer}
	others := []phrase.Code{sayCredentialPeerOthers}
	renewals := []phrase.Code{sayCredentialStopped, sayCredentialNeverRenewed}
	if current {
		unreachable = append(unreachable, sayUnreachableAt, sayUnreachableSince, historyUnreachable)
		restarts = append(restarts, sayAgentSystemdOnce)
		watched = append(watched, sayCredentialGraceOnce)
		peers = append(peers, sayCredentialPeerOnce)
		others = append(others, sayCredentialPeerOther)
		renewals = append(renewals, sayCredentialStoppedOnce, historyCredentialStopped, historyCredentialStoppedOnce, historyCredentialNeverRenewed)
	}
	shapes := []phrase.Shape{
		{{Codes: []phrase.Code{sayEventsUndeclared}}, {Optional: true, Codes: []phrase.Code{sayEventsUndeclaredMore}}},
		{{Codes: unreachable}, {Optional: true, Codes: []phrase.Code{sayUnreachableLinger}}},
		{{Codes: []phrase.Code{sayAgentCrashLoop}}, {Optional: true, Codes: restarts}},
		{{Codes: []phrase.Code{sayCredentialGrace}}, {Optional: true, Codes: watched}},
		{
			{Codes: []phrase.Code{sayCredentialExpired, sayCredentialExpiredAgo}},
			{Optional: true, Codes: renewals},
			{Optional: true, Codes: peers},
			{Optional: true, Codes: []phrase.Code{sayCredentialPeerAhead, sayCredentialPeerRecent}},
			{Optional: true, Codes: others},
			{Optional: true, Codes: []phrase.Code{sayCredentialPeerTail, sayCredentialSignInAgain}},
		},
		{{Codes: []phrase.Code{sayOnline}}, {Optional: true, Codes: []phrase.Code{sayOnlineTaskAhead, sayOnlineTaskAgo}}},
	}
	if current {
		shapes = append(shapes,
			phrase.Shape{{Codes: []phrase.Code{historyCredentialGrace}}, {Optional: true, Codes: []phrase.Code{historyCredentialGraceWatched, historyCredentialGraceOnce}}},
			phrase.Shape{{Codes: []phrase.Code{historyOnline}}, {Optional: true, Codes: []phrase.Code{sayOnlineTaskAhead}}},
		)
	}
	return shapes
}

var sentences = phrase.NewBook(sentenceTemplates, sentenceShapes, phrase.Durations{
	Format:  HumanDur,
	Pattern: `[0-9]+s|[0-9]+m|[0-9]+\.[0-9]h|[0-9]+d`,
	Parse:   parseHumanDur,
})

// Sentences is the judge's template book: its codes and English wording.
func Sentences() *phrase.Book { return sentences }

// ParseSentence reads a stored judge reason or finding. A legacy match
// must reproduce the original bytes, including numbers and quoted text.
func ParseSentence(text string) ([]phrase.Part, bool) {
	if parts, ok := sentences.Parse(text); ok {
		return parts, true
	}
	parts, ok := legacySentences.Parse(text)
	if !ok || legacySentences.Format(parts...) != text {
		return nil, false
	}
	return parts, true
}

func say(parts ...phrase.Part) string { return sentences.Format(parts...) }

// HumanDur writes a length of time briefly: "45s", "12m", "3.5h", "4d". The
// judge, the daily report and the Hub journal use it; the console shows the
// same lengths in the operator's language.
//
// ⚠ The judge and the pages must agree on one rounding. When two places round
// separately, the report says 21.1h and the page says 21h, and people read
// that as two different events.
func HumanDur(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1fh", d.Hours())
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// parseHumanDur reads what HumanDur wrote, to the precision it was written.
func parseHumanDur(text string) (time.Duration, bool) {
	if len(text) < 2 {
		return 0, false
	}
	number, unit := text[:len(text)-1], text[len(text)-1]
	value, err := strconv.ParseFloat(number, 64)
	if err != nil || value < 0 {
		return 0, false
	}
	var scale time.Duration
	switch unit {
	case 's':
		scale = time.Second
	case 'm':
		scale = time.Minute
	case 'h':
		// Only a value just below the two-day cutoff prints as 48.0h.
		if text == "48.0h" {
			return 48*time.Hour - time.Nanosecond, true
		}
		scale = time.Hour
	case 'd':
		scale = 24 * time.Hour
	default:
		return 0, false
	}
	return time.Duration(math.Round(value*float64(scale/time.Second))) * time.Second, true
}
