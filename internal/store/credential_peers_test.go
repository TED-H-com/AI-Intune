package store

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"modernc.org/sqlite"
)

func TestCredentialPeersAsOf(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	hoursAgo := func(h time.Duration) time.Time { return now.Add(-h * time.Hour) }
	record := func(id string, at, mt, expiry time.Time, status model.CredStatus) {
		t.Helper()
		b := healthyBatch(at)
		b.Credentials = []model.Credential{{Provider: "claude", Status: status, FileMTime: &mt, ExpiresAt: &expiry}}
		if err := s.RecordObservation(id, b, at); err != nil {
			t.Fatal(err)
		}
	}

	ids := map[string]string{}
	for _, name := range []string{"Birch", "Fir", "Watch"} {
		id := mustEnroll(t, s, name, hoursAgo(10))
		ids[name] = id
		record(id, hoursAgo(6), hoursAgo(8), hoursAgo(7), model.CredExpired)
		if name != "Birch" {
			record(id, hoursAgo(5), hoursAgo(5), now.Add(3*time.Hour), model.CredConfigured)
			record(id, hoursAgo(2), hoursAgo(4), hoursAgo(3), model.CredExpired)
		}
		if err := s.RecordCheckin(id, healthyCheckin(now), now); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("between reports", func(t *testing.T) {
		for name, other := range map[string]string{"Fir": "Watch", "Watch": "Fir"} {
			f, err := s.Facts(ids[name], hoursAgo(4))
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Credentials) != 1 || len(f.Credentials[0].Peers) != 1 {
				t.Fatalf("%s: want only %s as peer, got %+v", name, other, f.Credentials)
			}
			p := f.Credentials[0].Peers[0]
			if p.DisplayName != other || p.RefreshesSeen != 1 || p.FileMTime == nil || !p.FileMTime.Equal(hoursAgo(5)) {
				t.Errorf("%s: unexpected renewal evidence %+v", name, p)
			}
		}
	})
	t.Run("after expiry", func(t *testing.T) {
		for name, id := range ids {
			d, err := s.Detail(id, now)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if name == "Birch" {
				want = 0
			}
			if cs := d.Facts.Credentials; len(cs) != 1 || cs[0].Status != "expired" || cs[0].RefreshesSeen != want || len(cs[0].Peers) != 0 {
				t.Errorf("%s: want expired with %d renewals and no peers, got %+v", name, want, cs)
			}
			var message string
			for _, finding := range d.Findings {
				if finding.Kind == "credential" && finding.Subject == "claude" {
					message = finding.Message
				}
			}
			if !strings.Contains(message, "expired") || !strings.HasSuffix(message, "sign in again") || strings.Contains(message, "provider") {
				t.Errorf("%s: unexpected finding %q", name, message)
			}
			e, err := s.MachineReadEvidence(id, now, MaxMachineEvidencePageSize)
			if err != nil {
				t.Fatal(err)
			}
			if cs := e.Credentials; len(cs) != 1 || cs[0].PeersTotal != 0 || len(cs[0].Peers) != 0 {
				t.Errorf("%s: expected no peers in evidence, got %+v", name, cs)
			}
		}
	})
}

func TestCredentialPeersLatestReport(t *testing.T) {
	s := newTestStore(t)
	now := parseTime("2026-11-10T12:00:00Z")
	for _, tc := range []struct {
		name, report string
		cited        bool
	}{
		{"past", `"status":"configured","expires_at":"2026-11-10T11:59:59Z"`, false},
		{"equal", `"status":"configured","expires_at":"2026-11-10T12:00:00Z"`, false},
		{"future", `"status":"configured","expires_at":"2026-11-10T12:00:01Z"`, true},
		{"soon", `"status":"expires_soon","expires_at":"2026-11-10T12:00:01Z"`, true},
		{"no expiry", `"status":"configured"`, true},
		{"expired", `"status":"expired"`, false},
		{"failed", `"status":"failed"`, false},
		{"unreadable", `"status":"configured","account_count":"bad"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			insertCredHistoryMachine(t, s, tc.name, tc.name, nil)
			// Reuse the renewed file time so the history walk keeps the first
			// receipt while the peer decision must use the last one.
			for i, payload := range []string{
				`{"provider":"claude","file_mtime":"2026-11-10T09:00:00Z","status":"expired"}`,
				`{"provider":"claude","file_mtime":"2026-11-10T10:00:00Z","status":"configured","expires_at":"2026-11-11T00:00:00Z"}`,
				`{"provider":"claude","file_mtime":"2026-11-10T10:00:00Z",` + tc.report + `}`,
			} {
				at := fmtTime(now.Add(time.Duration(i-2) * time.Hour))
				insertCredHistoryObservation(t, s, fmt.Sprint(tc.name, i), tc.name, "claude", KindCredential, at, at, payload)
			}
			history, err := s.credRefreshHistory(now)
			if err != nil {
				t.Fatal(err)
			}
			if h := history[tc.name]["claude"]; h.Refreshes != 1 {
				t.Fatalf("expected one prior renewal, got %+v", h)
			}
			cited := false
			for _, p := range credPeers(history, "viewer", "claude") {
				if p.DisplayName == tc.name {
					cited = true
				}
			}
			if cited != tc.cited {
				t.Errorf("peer cited = %t, want %t", cited, tc.cited)
			}
		})
	}
}

func TestCredentialPeersTiedReceipts(t *testing.T) {
	s := newTestStore(t)
	insertCredHistoryMachine(t, s, "m", "one", nil)
	const at = "2026-11-10T12:00:00Z"
	const earlier = "2026-11-10T11:00:00Z"
	const configured = `{"provider":"claude","status":"configured"}`
	const expired = `{"provider":"claude","status":"expired"}`
	check := func(id, measured, payload string, usable bool) {
		t.Helper()
		insertCredHistoryObservation(t, s, id, "m", "claude", KindCredential, measured, at, payload)
		history, err := s.credRefreshHistory(parseTime(at))
		if err != nil {
			t.Fatal(err)
		}
		if h := history["m"]["claude"]; h.Usable != usable || h.Refreshes != 0 {
			t.Fatalf("%s: expected usable=%t and no renewals, got %+v", id, usable, h)
		}
		if peers := credPeers(history, "viewer", "claude"); len(peers) != 0 {
			t.Fatalf("%s: cited a peer without a renewal: %+v", id, peers)
		}
	}
	check("first", at, configured, true)
	check("older measurement", earlier, expired, true)
	check("later row", at, expired, false)
}

func TestCredLatestReportPlan(t *testing.T) {
	s := newTestStore(t)
	plan := explainChangeReadPlan(t, s, credLatestReportSQL, "2026-11-14T00:00:00Z")
	var got []string
	for _, entry := range strings.Split(plan, "; ") {
		if strings.HasPrefix(entry, "SEARCH o ") || strings.HasPrefix(entry, "SCAN o ") || strings.HasPrefix(entry, "SCAN observed_state") {
			got = append(got, entry)
		}
	}
	want := []string{
		"SEARCH o USING COVERING INDEX ix_observed_credential_mtime (machine_id=?)",
		"SEARCH o USING COVERING INDEX ix_observed_credential_mtime (machine_id=? AND subject>?)",
		"SEARCH o USING INDEX ix_observed_prune (machine_id=? AND kind=? AND subject=? AND received_at<?)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected plan: %s", plan)
	}
}

var credReportVisits atomic.Int64

func init() {
	sqlite.MustRegisterScalarFunction("test_cred_report_visit", 1, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
		credReportVisits.Add(1)
		return int64(1), nil
	})
}

func TestCredLatestReportCostFollowsPairs(t *testing.T) {
	s := newTestStore(t)
	insertCredHistoryMachine(t, s, "m", "one", nil)
	const at = "2026-11-14T00:00:00Z"
	for _, stamp := range []string{"2026-11-13T00:00:00Z", at} {
		insertCredHistoryObservation(t, s, stamp, "m", "claude", KindCredential, stamp, stamp, `{"status":"configured"}`)
	}
	// Count candidates in each indexed seek, including the lookahead SQLite
	// uses to break ties at the latest receipt time.
	query := strings.ReplaceAll(credLatestReportSQL, "WHERE o.kind", "WHERE test_cred_report_visit(o.rowid) AND o.kind")
	measure := func() int64 {
		t.Helper()
		credReportVisits.Store(0)
		rows, err := credHistoryRows(t, s, query, at)
		if err != nil || len(rows) != 1 {
			t.Fatalf("latest reports: %v, %v", rows, err)
		}
		return credReportVisits.Load()
	}
	before := measure()
	if _, err := s.DB().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000)
INSERT INTO observed_state(observation_id,machine_id,measured_at,received_at,kind,subject,payload,source)
SELECT 'old-' || i, 'm', '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z', 'credential', 'claude',
       json_object('file_mtime', i), 'agent_measurement' FROM n`); err != nil {
		t.Fatal(err)
	}
	after := measure()
	t.Logf("row visits before and after adding 5000 older reports: %d, %d", before, after)
	if before < 2 || after != before {
		t.Fatalf("visited %d rows before adding older reports, %d after", before, after)
	}
}
