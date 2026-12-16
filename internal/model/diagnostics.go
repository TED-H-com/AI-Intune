package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

// Collect diagnostics is a fixed, read-only job: the Agent gathers a small
// bundle of facts about itself and its host, redacts it, and sends it back as
// one job event. It changes no setting and runs no command. The bundle shape
// is closed, so the Hub refuses a bundle with any field it does not name
// (docs/DIAGNOSTICS-BUNDLE.md).
const (
	CollectDiagnosticsJobKind               = "collect-diagnostics"
	CollectDiagnosticsCapability            = "collect_diagnostics_v1"
	CollectDiagnosticsSpecSchemaVersion     = 1
	CollectDiagnosticsSpecJSON              = `{"kind":"collect-diagnostics","schema_version":1}`
	CollectDiagnosticsMinTimeoutSeconds     = 1
	CollectDiagnosticsMaxTimeoutSeconds     = 300
	CollectDiagnosticsDefaultTimeoutSeconds = 60
	CollectDiagnosticsResourceKind          = "device"
	CollectDiagnosticsResourceID            = "diagnostics"
	// CollectDiagnosticsEventPhase names the job event that carries the bundle.
	CollectDiagnosticsEventPhase          = "diagnostics"
	CollectDiagnosticsVerificationRuleID  = "diagnostics_bundle_sent"
	CollectDiagnosticsVerificationCommand = "agent diagnostics bundle"
	CollectDiagnosticsVerificationStdout  = "Diagnostics bundle collected and sent with this job."

	DiagnosticsBundleSchemaVersion = 1
	// DiagnosticsBundleMaxBytes keeps the bundle well inside the 64 KiB job
	// event payload limit.
	DiagnosticsBundleMaxBytes      = 48 << 10
	DiagnosticsMaxJournalEntries   = 64
	DiagnosticsMaxLogLines         = 200
	DiagnosticsMaxLogLineBytes     = 512
	diagnosticsMaxIdentifierBytes  = 256
	diagnosticsMaxVersionBytes     = 128
	diagnosticsMaxPlatformBytes    = 32
	diagnosticsMaxGoVersionBytes   = 64
	diagnosticsMaxCountedLogLines  = 1 << 30
	diagnosticsMaxReasonableUptime = 100 * 365 * 24 * 60 * 60
)

// CollectDiagnosticsVerificationStdouts lists the stdout excerpts the Store
// accepts as the executor's fixed evidence. Both slots hold the one sentence
// because this action has no older wording.
var CollectDiagnosticsVerificationStdouts = [2]string{
	CollectDiagnosticsVerificationStdout, CollectDiagnosticsVerificationStdout,
}

type CollectDiagnosticsSpec struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
}

// DiagnosticsBundle is everything one collect-diagnostics job sends back.
type DiagnosticsBundle struct {
	SchemaVersion int                       `json:"schema_version"`
	CollectedAt   time.Time                 `json:"collected_at"`
	Agent         DiagnosticsAgent          `json:"agent"`
	Host          DiagnosticsHost           `json:"host"`
	Journal       []DiagnosticsJournalEntry `json:"journal"`
	// JournalOmitted counts journal resources left out past the entry limit.
	JournalOmitted int                  `json:"journal_omitted"`
	RecentLog      DiagnosticsRecentLog `json:"recent_log"`
}

type DiagnosticsAgent struct {
	Version    string    `json:"version"`
	OS         string    `json:"os"`
	Arch       string    `json:"arch"`
	GoVersion  string    `json:"go_version"`
	StartedAt  time.Time `json:"started_at"`
	RunsAsRoot bool      `json:"runs_as_root"`
}

type DiagnosticsHost struct {
	// UptimeSeconds and LastObservationAgeSeconds are null when the Agent
	// could not read them; zero is a real reading.
	UptimeSeconds             *int64 `json:"uptime_seconds"`
	RootDiskFreeBytes         int64  `json:"root_disk_free_bytes"`
	RootDiskTotalBytes        int64  `json:"root_disk_total_bytes"`
	LastObservationAgeSeconds *int64 `json:"last_observation_age_seconds"`
}

// DiagnosticsJournalEntry is one resource's watermarks from the Agent's job
// journal: the newest revision it has seen and the newest it has applied.
type DiagnosticsJournalEntry struct {
	ResourceKind string `json:"resource_kind"`
	ResourceID   string `json:"resource_id"`
	MaxSeen      int64  `json:"max_seen"`
	MaxApplied   int64  `json:"max_applied"`
}

// DiagnosticsRecentLog holds the Agent's newest log lines, oldest first, each
// already redacted. OmittedLines counts older lines that did not fit;
// RedactedLines counts the lines in Lines that had text removed.
type DiagnosticsRecentLog struct {
	Lines         []string `json:"lines"`
	OmittedLines  int      `json:"omitted_lines"`
	RedactedLines int      `json:"redacted_lines"`
}

// DecodeDiagnosticsBundle accepts only a bundle the Agent could have built: a
// single JSON object with no unknown field, every count inside its bound, and
// no text that still looks like a credential or an email address.
func DecodeDiagnosticsBundle(raw []byte) (DiagnosticsBundle, error) {
	var bundle DiagnosticsBundle
	if len(raw) > DiagnosticsBundleMaxBytes {
		return bundle, fmt.Errorf("diagnostics bundle is %d bytes; at most %d are allowed",
			len(raw), DiagnosticsBundleMaxBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		return DiagnosticsBundle{}, fmt.Errorf("diagnostics bundle is not valid: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return DiagnosticsBundle{}, errors.New("diagnostics bundle has data after its JSON object")
	}
	if err := bundle.Validate(); err != nil {
		return DiagnosticsBundle{}, err
	}
	if bundle.Journal == nil {
		bundle.Journal = []DiagnosticsJournalEntry{}
	}
	if bundle.RecentLog.Lines == nil {
		bundle.RecentLog.Lines = []string{}
	}
	return bundle, nil
}

// Validate checks the bounds DecodeDiagnosticsBundle enforces. The Agent calls
// it on the bundle it built before it sends anything.
func (bundle DiagnosticsBundle) Validate() error {
	if bundle.SchemaVersion != DiagnosticsBundleSchemaVersion {
		return fmt.Errorf("diagnostics bundle schema_version must be %d", DiagnosticsBundleSchemaVersion)
	}
	if !diagnosticsTime(bundle.CollectedAt) {
		return errors.New("diagnostics bundle collected_at must be a UTC time")
	}
	agent := bundle.Agent
	for _, field := range []struct {
		name, value string
		max         int
	}{
		{"agent.version", agent.Version, diagnosticsMaxVersionBytes},
		{"agent.os", agent.OS, diagnosticsMaxPlatformBytes},
		{"agent.arch", agent.Arch, diagnosticsMaxPlatformBytes},
		{"agent.go_version", agent.GoVersion, diagnosticsMaxGoVersionBytes},
	} {
		if field.value == "" {
			return fmt.Errorf("diagnostics bundle %s is empty", field.name)
		}
		if err := diagnosticsText(field.name, field.value, field.max); err != nil {
			return err
		}
	}
	if !diagnosticsTime(agent.StartedAt) {
		return errors.New("diagnostics bundle agent.started_at must be a UTC time")
	}
	host := bundle.Host
	if host.UptimeSeconds != nil && (*host.UptimeSeconds < 0 || *host.UptimeSeconds > diagnosticsMaxReasonableUptime) {
		return errors.New("diagnostics bundle host.uptime_seconds is out of range")
	}
	if host.LastObservationAgeSeconds != nil && *host.LastObservationAgeSeconds < 0 {
		return errors.New("diagnostics bundle host.last_observation_age_seconds is negative")
	}
	if host.RootDiskFreeBytes < 0 || host.RootDiskTotalBytes < 0 || host.RootDiskFreeBytes > host.RootDiskTotalBytes {
		return errors.New("diagnostics bundle root disk sizes are out of range")
	}
	if len(bundle.Journal) > DiagnosticsMaxJournalEntries {
		return fmt.Errorf("diagnostics bundle journal has %d entries; at most %d are allowed",
			len(bundle.Journal), DiagnosticsMaxJournalEntries)
	}
	for i, entry := range bundle.Journal {
		name := fmt.Sprintf("journal[%d]", i)
		if entry.ResourceKind == "" || entry.ResourceID == "" {
			return fmt.Errorf("diagnostics bundle %s names no resource", name)
		}
		if err := diagnosticsText(name+".resource_kind", entry.ResourceKind, diagnosticsMaxIdentifierBytes); err != nil {
			return err
		}
		if err := diagnosticsText(name+".resource_id", entry.ResourceID, diagnosticsMaxIdentifierBytes); err != nil {
			return err
		}
		if entry.MaxSeen < 0 || entry.MaxApplied < 0 {
			return fmt.Errorf("diagnostics bundle %s has a negative revision", name)
		}
	}
	if bundle.JournalOmitted < 0 || bundle.JournalOmitted > diagnosticsMaxCountedLogLines {
		return errors.New("diagnostics bundle journal_omitted is out of range")
	}
	log := bundle.RecentLog
	if len(log.Lines) > DiagnosticsMaxLogLines {
		return fmt.Errorf("diagnostics bundle recent_log has %d lines; at most %d are allowed",
			len(log.Lines), DiagnosticsMaxLogLines)
	}
	for i, line := range log.Lines {
		if err := diagnosticsText(fmt.Sprintf("recent_log.lines[%d]", i), line, DiagnosticsMaxLogLineBytes); err != nil {
			return err
		}
	}
	if log.OmittedLines < 0 || log.OmittedLines > diagnosticsMaxCountedLogLines ||
		log.RedactedLines < 0 || log.RedactedLines > len(log.Lines) {
		return errors.New("diagnostics bundle recent_log counts are out of range")
	}
	return nil
}

func diagnosticsTime(value time.Time) bool {
	return !value.IsZero() && value.Location() == time.UTC
}

func diagnosticsText(name, value string, max int) error {
	if len(value) > max {
		return fmt.Errorf("diagnostics bundle %s is %d bytes; at most %d are allowed", name, len(value), max)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("diagnostics bundle %s is not valid UTF-8", name)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("diagnostics bundle %s has a control character", name)
		}
	}
	if errlog.ContainsSecret(value) {
		return fmt.Errorf("diagnostics bundle %s still holds text that looks like a credential or an email address", name)
	}
	return nil
}
