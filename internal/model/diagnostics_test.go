package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validDiagnosticsBundle() DiagnosticsBundle {
	uptime, age := int64(3600), int64(12)
	at := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	return DiagnosticsBundle{
		SchemaVersion: DiagnosticsBundleSchemaVersion,
		CollectedAt:   at,
		Agent: DiagnosticsAgent{Version: "v0.1.0", OS: "linux", Arch: "amd64", GoVersion: "go1.27.5",
			StartedAt: at.Add(-time.Hour)},
		Host: DiagnosticsHost{UptimeSeconds: &uptime, RootDiskFreeBytes: 10, RootDiskTotalBytes: 20,
			LastObservationAgeSeconds: &age},
		Journal: []DiagnosticsJournalEntry{{ResourceKind: "device", ResourceID: "sync", MaxSeen: 2, MaxApplied: 2}},
		RecentLog: DiagnosticsRecentLog{Lines: []string{"agent started", "job finished [REDACTED]"},
			OmittedLines: 3, RedactedLines: 1},
	}
}

func encodeDiagnosticsBundle(t *testing.T, bundle DiagnosticsBundle) []byte {
	t.Helper()
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDiagnosticsBundleRoundTripsThroughTheClosedShape(t *testing.T) {
	want := validDiagnosticsBundle()
	got, err := DecodeDiagnosticsBundle(encodeDiagnosticsBundle(t, want))
	if err != nil {
		t.Fatal(err)
	}
	if !got.CollectedAt.Equal(want.CollectedAt) || got.Agent.Version != "v0.1.0" || *got.Host.UptimeSeconds != 3600 ||
		len(got.Journal) != 1 || got.RecentLog.RedactedLines != 1 || len(got.RecentLog.Lines) != 2 {
		t.Fatalf("bundle=%+v", got)
	}
}

func TestDiagnosticsBundleDecodeGivesEmptyListsForNull(t *testing.T) {
	bundle := validDiagnosticsBundle()
	bundle.Journal, bundle.RecentLog = nil, DiagnosticsRecentLog{}
	got, err := DecodeDiagnosticsBundle(encodeDiagnosticsBundle(t, bundle))
	if err != nil {
		t.Fatal(err)
	}
	if got.Journal == nil || got.RecentLog.Lines == nil {
		t.Fatalf("null lists were not made empty: %+v", got)
	}
}

func TestDiagnosticsBundleRefusesEveryShapeTheAgentCouldNotBuild(t *testing.T) {
	long := strings.Repeat("a", DiagnosticsMaxLogLineBytes+1)
	tooManyLines := make([]string, DiagnosticsMaxLogLines+1)
	for i := range tooManyLines {
		tooManyLines[i] = "line"
	}
	tooManyEntries := make([]DiagnosticsJournalEntry, DiagnosticsMaxJournalEntries+1)
	for i := range tooManyEntries {
		tooManyEntries[i] = DiagnosticsJournalEntry{ResourceKind: "device", ResourceID: "r"}
	}
	negative := int64(-1)
	for name, mutate := range map[string]func(*DiagnosticsBundle){
		"schema version":        func(b *DiagnosticsBundle) { b.SchemaVersion = 2 },
		"zero collected time":   func(b *DiagnosticsBundle) { b.CollectedAt = time.Time{} },
		"empty agent version":   func(b *DiagnosticsBundle) { b.Agent.Version = "" },
		"long agent os":         func(b *DiagnosticsBundle) { b.Agent.OS = strings.Repeat("x", 33) },
		"zero started time":     func(b *DiagnosticsBundle) { b.Agent.StartedAt = time.Time{} },
		"negative uptime":       func(b *DiagnosticsBundle) { b.Host.UptimeSeconds = &negative },
		"negative age":          func(b *DiagnosticsBundle) { b.Host.LastObservationAgeSeconds = &negative },
		"free above total":      func(b *DiagnosticsBundle) { b.Host.RootDiskFreeBytes = 30 },
		"too many entries":      func(b *DiagnosticsBundle) { b.Journal = tooManyEntries },
		"unnamed resource":      func(b *DiagnosticsBundle) { b.Journal[0].ResourceID = "" },
		"negative revision":     func(b *DiagnosticsBundle) { b.Journal[0].MaxSeen = -1 },
		"negative omitted":      func(b *DiagnosticsBundle) { b.JournalOmitted = -1 },
		"too many lines":        func(b *DiagnosticsBundle) { b.RecentLog.Lines = tooManyLines },
		"long line":             func(b *DiagnosticsBundle) { b.RecentLog.Lines[0] = long },
		"control character":     func(b *DiagnosticsBundle) { b.RecentLog.Lines[0] = "bell\a" },
		"invalid utf8":          func(b *DiagnosticsBundle) { b.RecentLog.Lines[0] = "bad \xff" },
		"credential":            func(b *DiagnosticsBundle) { b.RecentLog.Lines[0] = "token=abcdef0123456789" },
		"email address":         func(b *DiagnosticsBundle) { b.RecentLog.Lines[0] = "mail ops@example.com" },
		"redacted beyond lines": func(b *DiagnosticsBundle) { b.RecentLog.RedactedLines = 3 },
		"negative omitted log":  func(b *DiagnosticsBundle) { b.RecentLog.OmittedLines = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			bundle := validDiagnosticsBundle()
			bundle.Journal = append([]DiagnosticsJournalEntry(nil), bundle.Journal...)
			bundle.RecentLog.Lines = append([]string(nil), bundle.RecentLog.Lines...)
			mutate(&bundle)
			if err := bundle.Validate(); err == nil {
				t.Fatal("Validate accepted the bundle")
			}
			// JSON turns invalid UTF-8 into U+FFFD, so that case only reaches Validate.
			if _, err := DecodeDiagnosticsBundle(encodeDiagnosticsBundle(t, bundle)); err == nil && name != "invalid utf8" {
				t.Fatal("DecodeDiagnosticsBundle accepted the bundle")
			}
		})
	}
}

func TestDiagnosticsBundleRefusesUnknownFieldsTrailingDataAndOversize(t *testing.T) {
	raw := string(encodeDiagnosticsBundle(t, validDiagnosticsBundle()))
	for name, payload := range map[string]string{
		"unknown field":  strings.Replace(raw, `"schema_version":1`, `"schema_version":1,"command":"id"`, 1),
		"trailing data":  raw + `{}`,
		"not an object":  `[]`,
		"offset time":    strings.Replace(raw, `"2026-12-16T08:00:00Z"`, `"2026-12-16T08:00:00+00:00"`, 1),
		"oversize":       raw[:len(raw)-1] + `,"x":"` + strings.Repeat("a", DiagnosticsBundleMaxBytes) + `"}`,
		"string version": strings.Replace(raw, `"schema_version":1`, `"schema_version":"1"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeDiagnosticsBundle([]byte(payload)); err == nil {
				t.Fatalf("accepted %s", name)
			}
		})
	}
}
