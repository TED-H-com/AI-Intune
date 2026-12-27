package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestJoinExpiryPruningAndAtomicAudit(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Second)
	expired := JoinRequest{Code: "ABCD-2345", Hostname: "host-b", OS: "linux", Arch: "amd64", User: "operator", CreatedAt: now.Add(-16 * time.Minute), ExpiresAt: now.Add(-time.Minute)}
	hash := sha256.Sum256([]byte("fixture-secret"))
	if err := st.StartJoin(expired, hash[:]); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.ListJoins(now); err != nil || len(rows) != 0 {
		t.Fatal("expired listed", err)
	}
	j, err := st.LookupJoin(hash[:], now)
	if err != nil || !j.ExpiresAt.Before(now) {
		t.Fatal("expiry metadata lost", err)
	}
	if err := st.TransitionJoin(expired.Code, "pending", "approved", nil); err != ErrJoinState {
		t.Fatal("expired approved", err)
	}
	old := expired
	old.Code = "EFGH-2345"
	old.ExpiresAt = now.Add(-8 * 24 * time.Hour)
	oldHash := sha256.Sum256([]byte("old-secret"))
	if err := st.StartJoin(old, oldHash[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListJoins(now); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.rdb.QueryRow(`SELECT count(*) FROM join_requests WHERE code=?`, old.Code).Scan(&n); err != nil || n != 0 {
		t.Fatal("old row not pruned", err)
	}
	active := expired
	active.Code = "JKLM-2345"
	active.ExpiresAt = now.Add(15 * time.Minute)
	activeHash := sha256.Sum256([]byte("active-secret"))
	if err := st.StartJoin(active, activeHash[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`CREATE TRIGGER fail_join_audit BEFORE INSERT ON audit_log WHEN NEW.action='join_approve' BEGIN SELECT RAISE(ABORT,'fixture audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	audit := AuditEntry{Action: AuditJoinApprove, Subject: active.Code, OK: true}
	if err := st.TransitionJoin(active.Code, "pending", "approved", &audit); err == nil {
		t.Fatal("missing audit accepted")
	}
	j, err = st.LookupJoin(activeHash[:], now)
	if err != nil || j.State != "pending" {
		t.Fatal("authority changed without audit", err)
	}
}

func TestJoinQueueRetryAfter(t *testing.T) {
	for _, tc := range []struct{ lifetime, want int }{{1, 1}, {691, 691}, {901, 900}} {
		t.Run(strconv.Itoa(tc.lifetime), func(t *testing.T) {
			now := time.Date(2026, 1, 1, 0, 0, 0, 900000000, time.UTC)
			st, err := OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			start := func(i, seconds int) error {
				code := fmt.Sprintf("ABCD-%04d", i)
				hash := sha256.Sum256([]byte(code))
				return st.StartJoin(JoinRequest{Code: code, Hostname: "sample-host-1", OS: "linux", Arch: "amd64", User: "sample-agent", CreatedAt: now, ExpiresAt: now.Add(time.Duration(seconds) * time.Second)}, hash[:])
			}
			if err := start(0, 0); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= JoinQueueCapacity; i++ {
				if err := start(i, tc.lifetime+i-1); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.TransitionJoin("ABCD-0001", "pending", "approved", nil); err != nil {
				t.Fatal(err)
			}
			rows, err := st.ListJoins(now)
			if err != nil || len(rows) != JoinQueueCapacity {
				t.Fatalf("listed %d active requests: %v", len(rows), err)
			}
			err = start(JoinQueueCapacity+1, 900)
			var full *JoinQueueFullError
			if !errors.Is(err, ErrJoinFull) || !errors.As(err, &full) || full.RetryAfter != tc.want {
				t.Fatalf("expected full queue with %d second retry, got %v", tc.want, err)
			}
			now = now.Add(time.Duration(tc.lifetime) * time.Second)
			if err := start(JoinQueueCapacity+2, 900); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A request waits for approval while it is pending and its installer is
// asking, or has not asked since the Hub started.
func TestJoinWaitingForApproval(t *testing.T) {
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		state, contact string
		want           bool
	}{
		{"pending", "waiting", true},
		{"pending", "unseen", true},
		{"pending", "stopped", false},
		{"approved", "waiting", false},
		{"approved", "unseen", false},
		{"approval_expired", "waiting", false},
		{"approval_expired", "unseen", false},
		{"approval_expired", "stopped", false},
	} {
		j := JoinRequest{State: tc.state, InstallerWaiting: tc.contact == "waiting"}
		if tc.contact != "unseen" {
			j.LastContactAt = &at
		}
		if got := j.WaitingForApproval(); got != tc.want {
			t.Errorf("%s/%s waiting for approval = %v, want %v", tc.state, tc.contact, got, tc.want)
		}
	}
}

// RejectedJoin reads only a rejected request, with the host it came from.
func TestRejectedJoin(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Second)
	for i, code := range []string{"ABCD-2345", "EFGH-2345", "JKLM-2345"} {
		hash := sha256.Sum256([]byte(code))
		if err := st.StartJoin(JoinRequest{Code: code, Hostname: fmt.Sprintf("sample-host-%d", i+1), OS: "linux", Arch: "amd64", User: "operator", CreatedAt: now, ExpiresAt: now.Add(15 * time.Minute)}, hash[:]); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.TransitionJoin("ABCD-2345", "pending", "rejected", nil); err != nil {
		t.Fatal(err)
	}
	if err := st.TransitionJoin("JKLM-2345", "pending", "approved", nil); err != nil {
		t.Fatal(err)
	}
	if j, err := st.RejectedJoin("ABCD-2345"); err != nil || j.Code != "ABCD-2345" || j.Hostname != "sample-host-1" || j.State != "rejected" {
		t.Fatalf("rejected request: %+v %v", j, err)
	}
	for _, code := range []string{"EFGH-2345", "JKLM-2345", "ZZZZ-9999"} {
		if _, err := st.RejectedJoin(code); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", code, err)
		}
	}
}
