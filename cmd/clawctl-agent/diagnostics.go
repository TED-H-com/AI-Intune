package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

// recentLogPartialMax bounds a line that never ends, so a runaway write cannot
// grow the buffer.
const recentLogPartialMax = 4 << 10

// agentRecentLog keeps this process's newest log lines for a diagnostics
// bundle. runAgent adds it to the log output; nothing is written to disk.
var agentRecentLog = newRecentLog(model.DiagnosticsMaxLogLines)

type recentLogLine struct {
	text     string
	redacted bool
}

// recentLog is a fixed ring of the newest log lines. Each line is redacted and
// trimmed as it arrives, so the ring never holds a credential the redactor
// recognizes.
type recentLog struct {
	mu      sync.Mutex
	lines   []recentLogLine
	next    int
	full    bool
	dropped int
	partial []byte
}

func newRecentLog(max int) *recentLog {
	return &recentLog{lines: make([]recentLogLine, max)}
}

func (r *recentLog) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rest := p
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			r.partial = append(r.partial, rest...)
			if len(r.partial) > recentLogPartialMax {
				r.addLocked(string(r.partial))
				r.partial = r.partial[:0]
			}
			break
		}
		r.partial = append(r.partial, rest[:i]...)
		r.addLocked(string(r.partial))
		r.partial = r.partial[:0]
		rest = rest[i+1:]
	}
	return len(p), nil
}

func (r *recentLog) addLocked(raw string) {
	line := cleanRecentLogLine(raw)
	if line.text == "" {
		return
	}
	if len(r.lines) == 0 {
		r.dropped++
		return
	}
	if r.full {
		r.dropped++
	}
	r.lines[r.next] = line
	r.next++
	if r.next == len(r.lines) {
		r.next, r.full = 0, true
	}
}

// snapshot returns the kept lines, oldest first, with how many older lines
// were dropped.
func (r *recentLog) snapshot() ([]recentLogLine, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recentLogLine
	if r.full {
		out = append(out, r.lines[r.next:]...)
	}
	out = append(out, r.lines[:r.next]...)
	return out, r.dropped
}

// cleanRecentLogLine makes one log line safe to send: valid UTF-8, no control
// characters, recognizable credentials and email addresses removed, and at
// most DiagnosticsMaxLogLineBytes long. Redaction runs before trimming so a
// trim cannot cut a credential into a shape the redactor no longer knows.
func cleanRecentLogLine(raw string) recentLogLine {
	text := strings.ToValidUTF8(strings.TrimRight(raw, "\r"), "�")
	text = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, text)
	text = strings.TrimSpace(text)
	redacted := errlog.Redact(text)
	line := recentLogLine{text: redacted, redacted: redacted != text}
	if len(line.text) > model.DiagnosticsMaxLogLineBytes {
		cut := model.DiagnosticsMaxLogLineBytes
		for cut > 0 && !utf8.RuneStart(line.text[cut]) {
			cut--
		}
		line.text = line.text[:cut]
	}
	if errlog.ContainsSecret(line.text) {
		line = recentLogLine{text: "[line withheld: it still looked like a credential]", redacted: true}
	}
	return line
}

// jobReport carries the one extra event an executor wants sent with its job.
// jobsRunner puts it in the executor's context and sends it after a
// successful run, before the verifications.
type jobReport struct {
	mu      sync.Mutex
	phase   string
	payload json.RawMessage
}

type jobReportKey struct{}

func withJobReport(ctx context.Context, report *jobReport) context.Context {
	return context.WithValue(ctx, jobReportKey{}, report)
}

func jobReportFrom(ctx context.Context) *jobReport {
	report, _ := ctx.Value(jobReportKey{}).(*jobReport)
	return report
}

func (r *jobReport) set(phase string, payload json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.phase, r.payload = phase, payload
}

func (r *jobReport) event() (string, json.RawMessage, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.phase, r.payload, r.phase != ""
}

// diagnosticsExecutor runs the fixed collect-diagnostics v1 job. It reads
// facts this process already keeps (the heartbeat probe, the job journal and
// its own recent log lines). It runs no command and changes nothing.
type diagnosticsExecutor struct {
	now         func() time.Time
	journalPath string
	recent      *recentLog
	heartbeat   func(context.Context) (model.Checkin, error)
	euid        func() int
}

func (e diagnosticsExecutor) Run(ctx context.Context, job model.JobResponse) ([]model.JobVerificationRequest, error) {
	if job.ResourceKind != model.CollectDiagnosticsResourceKind || job.ResourceID != model.CollectDiagnosticsResourceID ||
		job.Irreversible || job.ExecutionTimeout < model.CollectDiagnosticsMinTimeoutSeconds ||
		job.ExecutionTimeout > model.CollectDiagnosticsMaxTimeoutSeconds {
		return nil, fmt.Errorf("%w: collect-diagnostics accepts only fixed resource, reversible marker, and timeout", errUnsupported)
	}
	var spec model.CollectDiagnosticsSpec
	decoder := json.NewDecoder(bytes.NewReader(job.Spec))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return nil, fmt.Errorf("%w: collect-diagnostics spec is not a valid v1 document: %v", errUnsupported, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: collect-diagnostics spec contains trailing JSON", errUnsupported)
	}
	if spec.Kind != model.CollectDiagnosticsJobKind || spec.SchemaVersion != model.CollectDiagnosticsSpecSchemaVersion {
		return nil, fmt.Errorf("%w: collect-diagnostics accepts only fixed v1 spec", errUnsupported)
	}
	report := jobReportFrom(ctx)
	if report == nil {
		return nil, errors.New("collect-diagnostics has no way to send its bundle")
	}
	raw, err := e.bundle(ctx)
	if err != nil {
		return nil, err
	}
	report.set(model.CollectDiagnosticsEventPhase, raw)
	return []model.JobVerificationRequest{{
		RuleID:        model.CollectDiagnosticsVerificationRuleID,
		Command:       model.CollectDiagnosticsVerificationCommand,
		ExitCode:      0,
		StdoutExcerpt: model.CollectDiagnosticsVerificationStdout,
		Passed:        true,
		VerifiedAt:    e.clock().UTC(),
	}}, nil
}

func (e diagnosticsExecutor) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// bundle builds, trims and checks the bundle. It drops the oldest log lines
// until the bundle fits, and it sends nothing the Hub would refuse.
func (e diagnosticsExecutor) bundle(ctx context.Context) (json.RawMessage, error) {
	heartbeat := e.heartbeat
	if heartbeat == nil {
		heartbeat = func(ctx context.Context) (model.Checkin, error) { return probe.Heartbeat(ctx, 0) }
	}
	facts, err := heartbeat(ctx)
	if err != nil {
		return nil, fmt.Errorf("collect-diagnostics could not read this device's facts: %w", err)
	}
	euid := e.euid
	if euid == nil {
		euid = os.Geteuid
	}
	bundle := model.DiagnosticsBundle{
		SchemaVersion: model.DiagnosticsBundleSchemaVersion,
		CollectedAt:   e.clock().UTC().Truncate(time.Second),
		Agent: model.DiagnosticsAgent{
			Version: diagnosticsField(facts.AgentVersion, "unknown", 128), OS: runtime.GOOS, Arch: runtime.GOARCH,
			GoVersion: diagnosticsField(runtime.Version(), "unknown", 64),
			StartedAt: facts.AgentStartedAt.UTC().Truncate(time.Second), RunsAsRoot: euid() == 0,
		},
		Host: model.DiagnosticsHost{
			UptimeSeconds:     facts.UptimeSeconds,
			RootDiskFreeBytes: facts.DiskFreeBytes, RootDiskTotalBytes: facts.DiskTotalBytes,
			LastObservationAgeSeconds: facts.ObservationAgeSeconds,
		},
		Journal: []model.DiagnosticsJournalEntry{},
	}
	if bundle.Agent.StartedAt.IsZero() {
		bundle.Agent.StartedAt = bundle.CollectedAt
	}
	if bundle.Host.RootDiskFreeBytes < 0 || bundle.Host.RootDiskTotalBytes < 0 ||
		bundle.Host.RootDiskFreeBytes > bundle.Host.RootDiskTotalBytes {
		bundle.Host.RootDiskFreeBytes, bundle.Host.RootDiskTotalBytes = 0, 0
	}
	journalPath := e.journalPath
	if journalPath == "" {
		journalPath = defaultJournalPathForDiagnostics()
	}
	if journal, err := loadWatermarkJournal(journalPath); err == nil {
		bundle.Journal, bundle.JournalOmitted = diagnosticsJournal(journal)
	}
	recent := e.recent
	if recent == nil {
		recent = agentRecentLog
	}
	lines, dropped := recent.snapshot()
	for {
		bundle.RecentLog = model.DiagnosticsRecentLog{Lines: make([]string, 0, len(lines)), OmittedLines: dropped}
		for _, line := range lines {
			bundle.RecentLog.Lines = append(bundle.RecentLog.Lines, line.text)
			if line.redacted {
				bundle.RecentLog.RedactedLines++
			}
		}
		raw, err := json.Marshal(bundle)
		if err != nil {
			return nil, fmt.Errorf("collect-diagnostics could not encode its bundle: %w", err)
		}
		if len(raw) <= model.DiagnosticsBundleMaxBytes || len(lines) == 0 {
			if _, err := model.DecodeDiagnosticsBundle(raw); err != nil {
				return nil, fmt.Errorf("collect-diagnostics built a bundle the Hub would refuse: %w", err)
			}
			return raw, nil
		}
		drop := max(1, len(lines)/8)
		lines, dropped = lines[drop:], dropped+drop
	}
}

// defaultJournalPathForDiagnostics is a seam for tests; it is the same
// journal the job runner writes.
var defaultJournalPathForDiagnostics = journalPath

func diagnosticsJournal(journal watermarkJournal) ([]model.DiagnosticsJournalEntry, int) {
	entries := make([]model.DiagnosticsJournalEntry, 0, len(journal.resources))
	for scope, marks := range journal.resources {
		if !validResourceScope(scope) || errlog.ContainsSecret(scope.Kind) || errlog.ContainsSecret(scope.ID) {
			continue
		}
		entries = append(entries, model.DiagnosticsJournalEntry{
			ResourceKind: scope.Kind, ResourceID: scope.ID,
			MaxSeen: max(int64(marks.MaxSeen), 0), MaxApplied: max(int64(marks.MaxApplied), 0),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ResourceKind != entries[j].ResourceKind {
			return entries[i].ResourceKind < entries[j].ResourceKind
		}
		return entries[i].ResourceID < entries[j].ResourceID
	})
	omitted := 0
	if len(entries) > model.DiagnosticsMaxJournalEntries {
		omitted = len(entries) - model.DiagnosticsMaxJournalEntries
		entries = entries[:model.DiagnosticsMaxJournalEntries]
	}
	return entries, omitted
}

// diagnosticsField keeps a fact that fits the bundle's rules, or says it is
// unknown, so one odd value cannot stop the whole bundle.
func diagnosticsField(value, unknown string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) || errlog.ContainsSecret(value) {
		return unknown
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return unknown
		}
	}
	return value
}
