package operator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

func joinFixture(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st), st
}
func startFixture(t *testing.T, s *Service, ip string) JoinStarted {
	t.Helper()
	v, err := s.StartJoin(JoinStart{"host-b", "linux", "amd64", "operator"}, ip)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func approveFixture(t *testing.T, s *Service, code string) {
	t.Helper()
	if _, err := decideJoinFixture(t, s, JoinDecisionRequest{Code: code, DisplayName: "Host-B", Approve: true, Hub: "https://hub.example.com", Bundle: JoinBundle{"https://hub.example.com/v1/join/bundle/amd64", strings.Repeat("a", 64)}, Actor: Actor{SourceKind: SourceKindWeb}}); err != nil {
		t.Fatal(err)
	}
}

// decideJoinFixture decides with the digest the request has now and a fresh
// key, the way a console form drawn just before would.
func decideJoinFixture(t *testing.T, s *Service, req JoinDecisionRequest) (store.JoinDecisionResult, error) {
	t.Helper()
	rows, err := s.ListJoins()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Code == req.Code {
			req.PreviewDigest = row.Digest
		}
	}
	if req.IdempotencyKey, err = NewIdempotencyKey("test-join"); err != nil {
		t.Fatal(err)
	}
	return s.DecideJoin(context.Background(), req)
}
func TestJoinSingleUseConcurrentAndSecretFreeReads(t *testing.T) {
	s, st := joinFixture(t)
	v := startFixture(t, s, "192.0.2.1")
	if len(v.Secret) != 43 || len(v.Code) != 9 || v.PollSeconds != 5 || time.Until(v.ExpiresAt) > 15*time.Minute {
		t.Fatal("invalid join response")
	}
	if _, status, err := s.PollJoin(v.Secret); err != nil || status != 202 {
		t.Fatalf("pending: %d %v", status, err)
	}
	if !s.JoinBundleAuthorized(v.Secret, "linux", "amd64") || s.JoinBundleAuthorized(v.Secret, "linux", "arm64") {
		t.Fatal("bundle not bound to architecture")
	}
	approveFixture(t, s, v.Code)
	rows, err := s.ListJoins()
	if err != nil || len(rows) != 1 {
		t.Fatal("list", err)
	}
	encoded, _ := json.Marshal(rows)
	if strings.Contains(string(encoded), v.Secret) || strings.Contains(string(encoded), "enroll_token") {
		t.Fatal("read leaked secret")
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	success := 0
	var token string
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			payload, status, err := s.PollJoin(v.Secret)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			switch status {
			case 200:
				success++
				token = payload.EnrollToken
				if payload.Tailscale != nil || payload.DisplayName != "Host-B" || payload.HubURL != "https://hub.example.com" {
					t.Error("invalid approval")
				}
			case 410:
			default:
				t.Errorf("unexpected status %d", status)
			}
		}()
	}
	wg.Wait()
	if success != 1 || token == "" || s.JoinBundleAuthorized(v.Secret, "linux", "amd64") {
		t.Fatal("redemption was not single-use")
	}
	audit, err := st.Audit("", 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range audit {
		if a.Action == store.AuditJoinApprove {
			found = true
		}
		b, _ := json.Marshal(a)
		if strings.Contains(string(b), token) || strings.Contains(string(b), v.Secret) {
			t.Fatal("audit leaked secret")
		}
	}
	if !found {
		t.Fatal("missing join decision audit")
	}
	hash := sha256.Sum256([]byte(v.Secret))
	j, err := st.LookupJoin(hash[:], time.Now())
	if err != nil || j.State != "redeemed" {
		t.Fatal("missing durable redemption", err)
	}
}
func TestJoinRestartRecoveryRejectionAndBounds(t *testing.T) {
	s, st := joinFixture(t)
	v := startFixture(t, s, "192.0.2.1")
	approveFixture(t, s, v.Code)
	restarted := New(st)
	if p, status, err := restarted.PollJoin(v.Secret); err != nil || status != 410 || p.State != "approval_expired" {
		t.Fatalf("restart: %d %s %v", status, p.State, err)
	}
	approveFixture(t, restarted, v.Code)
	if _, err := decideJoinFixture(t, restarted, JoinDecisionRequest{Code: v.Code}); err != nil {
		t.Fatal(err)
	}
	if p, status, err := restarted.PollJoin(v.Secret); err != nil || status != 410 || p.State != "rejected" {
		t.Fatal("rejection", status, err)
	}
	for i := 0; i < 5; i++ {
		startFixture(t, s, "192.0.2.2")
	}
	if _, err := s.StartJoin(JoinStart{"host-b", "linux", "amd64", "operator"}, "192.0.2.2"); !errors.Is(err, ErrJoinRate) {
		t.Fatal("missing IP limit", err)
	}
	for i := 5; i < 20; i++ {
		startFixture(t, s, fmt.Sprintf("192.0.2.%d", i+10))
	}
	if _, err := s.StartJoin(JoinStart{"host-b", "linux", "amd64", "operator"}, "192.0.2.99"); !errors.Is(err, store.ErrJoinFull) {
		t.Fatal("missing global limit", err)
	}
	if _, status, err := s.PollJoin(strings.Repeat("b", 43)); err != nil || status != 404 {
		t.Fatal("unknown secret", status, err)
	}
}
func TestJoinInputAndName(t *testing.T) {
	s, _ := joinFixture(t)
	for i, req := range []JoinStart{{"host", "linux", "amd64", "root"}, {"host", "darwin", "amd64", "operator"}, {"host", "linux", "mips", "operator"}, {strings.Repeat("a", 254), "linux", "amd64", "operator"}, {"host\nname", "linux", "arm64", "operator"}} {
		if _, err := s.StartJoin(req, fmt.Sprint(i)); !errors.Is(err, ErrJoinInput) {
			t.Fatal("invalid input accepted", err)
		}
	}
	if JoinDisplayName("host-b") != "Host-B" || JoinDisplayName("host-ABC") != "Host-ABC" {
		t.Fatal("name rule")
	}
}

func TestJoinExpiredPollAndNoPlaintextPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(st)
	secret := strings.Repeat("a", 43)
	hash := sha256.Sum256([]byte(secret))
	now := time.Now().UTC()
	if err := st.StartJoin(store.JoinRequest{Code: "ABCD-2345", Hostname: "host-b", OS: "linux", Arch: "amd64", User: "operator", CreatedAt: now.Add(-16 * time.Minute), ExpiresAt: now.Add(-time.Minute)}, hash[:]); err != nil {
		t.Fatal(err)
	}
	if p, status, err := s.PollJoin(secret); err != nil || status != 410 || p.State != "expired" {
		t.Fatalf("expired poll: %d %s %v", status, p.State, err)
	}
	started := startFixture(t, s, "192.0.2.1")
	approveFixture(t, s, started.Code)
	payload, status, err := s.PollJoin(started.Secret)
	if err != nil || status != 200 {
		t.Fatalf("approved poll: %d %v", status, err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "hub.db*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{secret, started.Secret, payload.EnrollToken} {
			if strings.Contains(string(data), value) {
				t.Fatalf("plaintext credential persisted in %s", filepath.Base(file))
			}
		}
	}
}

func TestJoinWindowsPlatformsAndValidation(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			s, _ := joinFixture(t)
			v, err := s.StartJoin(JoinStart{"WIN-PC", "windows", arch, "Jane Doe"}, "192.0.2.1")
			if err != nil {
				t.Fatal(err)
			}
			rows, err := s.ListJoins()
			if err != nil || len(rows) != 1 || rows[0].OS != "windows" || rows[0].Arch != arch {
				t.Fatal("Windows identity was not persisted")
			}
			if !s.JoinBundleAuthorized(v.Secret, "windows", arch) || s.JoinBundleAuthorized(v.Secret, "linux", arch) || s.JoinBundleAuthorized(v.Secret, "windows", "386") {
				t.Fatal("bundle authority must bind OS and arch")
			}
			wrong := JoinBundle{"https://hub.example.com/v1/join/bundle/linux-" + arch, strings.Repeat("a", 64)}
			if _, err := decideJoinFixture(t, s, JoinDecisionRequest{Code: v.Code, DisplayName: "Host", Approve: true, Hub: "https://hub.example.com", Bundle: wrong}); err == nil {
				t.Fatal("cross-OS approval accepted")
			}
			correct := JoinBundle{"https://hub.example.com/v1/join/bundle/windows-" + arch, strings.Repeat("b", 64)}
			if _, err := decideJoinFixture(t, s, JoinDecisionRequest{Code: v.Code, DisplayName: "Host", Approve: true, Hub: "https://hub.example.com", Bundle: correct}); err != nil {
				t.Fatal(err)
			}
			if !s.JoinBundleAuthorized(v.Secret, "windows", arch) {
				t.Fatal("approved download unavailable")
			}
			if _, status, err := s.PollJoin(v.Secret); err != nil || status != 200 {
				t.Fatalf("poll: %d %v", status, err)
			}
			if s.JoinBundleAuthorized(v.Secret, "windows", arch) {
				t.Fatal("redeemed authority remains")
			}
		})
	}
	for i, req := range []JoinStart{
		{"host", "freebsd", "amd64", "user"}, {"host", "", "amd64", "user"},
		{"host", "windows", "386", "user"}, {"", "windows", "amd64", "user"},
		{"bad/host", "windows", "amd64", "user"}, {"host", "windows", "amd64", ""},
		{"host", "windows", "amd64", " Jane"}, {"host", "windows", "amd64", "Jane "},
		{"host", "windows", "amd64", `DOMAIN\Jane`}, {"host", "windows", "amd64", "Jane;whoami"},
		{"host", "windows", "amd64", ".."}, {"host", "linux", "amd64", "Jane Doe"},
	} {
		s, _ := joinFixture(t)
		if _, err := s.StartJoin(req, fmt.Sprint(i)); !errors.Is(err, ErrJoinInput) {
			t.Errorf("invalid details accepted: %+v %v", req, err)
		}
	}
}

func TestJoinDecisionsTakeTheSafeWritePattern(t *testing.T) {
	s, st := joinFixture(t)
	ctx := context.Background()
	hub := "https://hub.example.com"
	bundle := JoinBundle{hub + "/v1/join/bundle/linux-amd64", strings.Repeat("a", 64)}
	digest := func(code string) string {
		t.Helper()
		rows, err := s.ListJoins()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Code == code {
				if row.Digest == "" || row.Digest != store.JoinDigest(row) {
					t.Fatalf("list digest %q does not match the row", row.Digest)
				}
				return row.Digest
			}
		}
		return ""
	}
	code := func(err error) string {
		var rejection *store.OperatorRequestError
		if errors.As(err, &rejection) {
			return rejection.Code
		}
		return fmt.Sprint(err)
	}
	countTickets := func() int {
		entries, err := st.Audit("", 200)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range entries {
			if e.Action == store.AuditEnrollToken && e.OK && !e.IsOperatorReplay() {
				n++
			}
		}
		return n
	}

	first := startFixture(t, s, "192.0.2.1")
	approve := JoinDecisionRequest{Code: first.Code, DisplayName: "Host-B", Approve: true, PreviewDigest: digest(first.Code), IdempotencyKey: "join-test-approve", Hub: hub, Bundle: bundle}
	result, err := s.DecideJoin(ctx, approve)
	if err != nil || result.State != "approved" || result.MachineID == "" || result.Replayed {
		t.Fatalf("approve: %+v %v", result, err)
	}
	again, err := s.DecideJoin(ctx, approve)
	if err != nil || !again.Replayed || again.MachineID != result.MachineID {
		t.Fatalf("repeated approve did not replay: %+v %v", again, err)
	}
	if n := countTickets(); n != 1 {
		t.Fatalf("a repeated approve made %d tickets, want 1", n)
	}
	renamed := approve
	renamed.DisplayName = "Other"
	if _, err := s.DecideJoin(ctx, renamed); code(err) != store.OperatorCodeIdempotencyConflict {
		t.Fatalf("reused key with another name: %v", err)
	}
	approvedDigest := digest(first.Code)
	if approvedDigest == approve.PreviewDigest {
		t.Fatal("digest did not move with the state")
	}
	twice := JoinDecisionRequest{Code: first.Code, DisplayName: "Host-B", Approve: true, PreviewDigest: approvedDigest, IdempotencyKey: "join-test-approve-twice", Hub: hub, Bundle: bundle}
	if _, err := s.DecideJoin(ctx, twice); code(err) != store.OperatorCodeJoinNotWaiting {
		t.Fatalf("approve of an approved machine: %v", err)
	}
	if p, status, err := s.PollJoin(first.Secret); err != nil || status != 200 || p.EnrollToken == "" {
		t.Fatalf("approved machine did not collect its ticket: %d %v", status, err)
	}

	// Another administrator rejects the second machine after this one read it.
	second := startFixture(t, s, "192.0.2.2")
	seen := digest(second.Code)
	if _, err := s.DecideJoin(ctx, JoinDecisionRequest{Code: second.Code, PreviewDigest: seen, IdempotencyKey: "join-test-reject"}); err != nil {
		t.Fatal(err)
	}
	stale := JoinDecisionRequest{Code: second.Code, DisplayName: "Host-C", Approve: true, PreviewDigest: seen, IdempotencyKey: "join-test-stale", Hub: hub, Bundle: bundle}
	if _, err := s.DecideJoin(ctx, stale); code(err) != store.OperatorCodeJoinNotWaiting {
		t.Fatalf("approve after reject: %v", err)
	}
	if _, err := s.DecideJoin(ctx, stale); code(err) != store.OperatorCodeJoinNotWaiting {
		t.Fatalf("a refused key must replay its refusal: %v", err)
	}

	third := startFixture(t, s, "192.0.2.3")
	seen = digest(third.Code)
	if _, err := s.DecideJoin(ctx, JoinDecisionRequest{Code: third.Code, DisplayName: "Host-D", Approve: true, PreviewDigest: seen, IdempotencyKey: "join-test-third", Hub: hub, Bundle: bundle}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DecideJoin(ctx, JoinDecisionRequest{Code: third.Code, PreviewDigest: seen, IdempotencyKey: "join-test-stale-reject"}); code(err) != store.OperatorCodeRevisionConflict {
		t.Fatalf("reject drawn before the approval: %v", err)
	}
	if _, status, _ := s.PollJoin(third.Secret); status != 200 {
		t.Fatalf("a stale reject undid the approval: %d", status)
	}

	fourth := startFixture(t, s, "192.0.2.4")
	seen = digest(fourth.Code)
	for _, c := range []struct {
		name string
		req  JoinDecisionRequest
		want string
	}{
		{"no key", JoinDecisionRequest{Code: fourth.Code, DisplayName: "Host-E", Approve: true, PreviewDigest: seen, Hub: hub, Bundle: bundle}, store.OperatorCodeIdempotencyKeyRequired},
		{"no digest", JoinDecisionRequest{Code: fourth.Code, DisplayName: "Host-E", Approve: true, IdempotencyKey: "join-test-nodigest", Hub: hub, Bundle: bundle}, store.OperatorCodePreconditionRequired},
		{"bad name", JoinDecisionRequest{Code: fourth.Code, DisplayName: " Host-E", Approve: true, PreviewDigest: seen, IdempotencyKey: "join-test-badname", Hub: hub, Bundle: bundle}, store.OperatorCodeBadDisplayName},
		{"unknown code", JoinDecisionRequest{Code: "ZZZZ-ZZZZ", PreviewDigest: seen, IdempotencyKey: "join-test-unknown"}, store.OperatorCodeJoinNotWaiting},
	} {
		if _, err := s.DecideJoin(ctx, c.req); code(err) != c.want {
			t.Errorf("%s: got %v, want %s", c.name, err, c.want)
		}
	}
	if digest(fourth.Code) != seen {
		t.Fatal("a refused decision changed the waiting machine")
	}
	if n := countTickets(); n != 2 {
		t.Fatalf("refusals made tickets: %d, want 2", n)
	}

	entries, err := st.Audit("", 200)
	if err != nil {
		t.Fatal(err)
	}
	tally := map[string]int{}
	for _, e := range entries {
		if e.Action == store.AuditJoinApprove || e.Action == store.AuditJoinReject {
			tally[fmt.Sprintf("%s %v", e.Action, e.OK)]++
		}
	}
	// approve ok: first, its replay, third; failed: key conflict, approve of
	// approved, stale approve and its replay, no digest, bad name. reject ok:
	// second; failed: stale reject, unknown code. The request without a key
	// writes no row.
	want := map[string]int{"join_approve true": 3, "join_approve false": 6, "join_reject true": 1, "join_reject false": 2}
	for k, v := range want {
		if tally[k] != v {
			t.Errorf("audit %s = %d, want %d (all %v)", k, tally[k], v, tally)
		}
	}
}

func TestJoinNotWaitingSaysWhereTheRequestStands(t *testing.T) {
	s, st := joinFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	s.joins().now = func() time.Time { return now }
	hub := "https://hub.example.com"
	bundle := JoinBundle{hub + "/v1/join/bundle/linux-amd64", strings.Repeat("a", 64)}
	// A request no longer listed keeps the digest it was last read with.
	digests := map[string]string{"ZZZZ-ZZZZ": "sha256:0"}
	read := func(code string) {
		t.Helper()
		rows, err := s.ListJoins()
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Code == code {
				digests[code] = row.Digest
			}
		}
	}
	name := "Host-B"
	decide := func(code string, approve bool, key string) error {
		t.Helper()
		read(code)
		_, err := s.DecideJoin(context.Background(), JoinDecisionRequest{Code: code, DisplayName: name, Approve: approve,
			PreviewDigest: digests[code], IdempotencyKey: key, Hub: hub, Bundle: bundle})
		return err
	}
	decidedAt := func(action store.AuditAction, code string) time.Time {
		t.Helper()
		var at string
		if err := st.DB().QueryRow(`SELECT at FROM audit_log WHERE action=? AND subject=? AND outcome='ok' ORDER BY audit_id LIMIT 1`, string(action), code).Scan(&at); err != nil {
			t.Fatal(err)
		}
		parsed, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	minute := func(at time.Time) string { return at.UTC().Format("2006-01-02 15:04 UTC") }
	refused := func(err error, want store.JoinStanding, detail string) {
		t.Helper()
		var notWaiting *store.JoinNotWaitingError
		var rejection *store.OperatorRequestError
		if !errors.As(err, &notWaiting) || !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeJoinNotWaiting || rejection.Replayed {
			t.Fatalf("got %T %v, want a first JOIN_NOT_WAITING refusal", err, err)
		}
		if got := notWaiting.Standing; got.State != want.State || got.Name != want.Name || !got.At.Equal(want.At) || got.InstallerWaiting != want.InstallerWaiting {
			t.Errorf("standing %+v, want %+v", got, want)
		}
		if rejection.Detail != detail {
			t.Errorf("detail %q\nwant   %q", rejection.Detail, detail)
		}
	}

	a := startFixture(t, s, "192.0.2.1")
	if err := decide(a.Code, true, "stand-a"); err != nil {
		t.Fatal(err)
	}
	// A replayed approval is audited without a machine.
	if result, err := s.DecideJoin(context.Background(), JoinDecisionRequest{Code: a.Code, DisplayName: name, Approve: true,
		PreviewDigest: digests[a.Code], IdempotencyKey: "stand-a", Hub: hub, Bundle: bundle}); err != nil || !result.Replayed {
		t.Fatalf("approval replay: %+v %v", result, err)
	}
	approvedAt := decidedAt(store.AuditJoinApprove, a.Code)
	waiting := minute(approvedAt)
	err := decide(a.Code, true, "stand-a-again")
	refused(err, store.JoinStanding{State: store.JoinStandingApproved, Name: "Host-B", At: approvedAt, InstallerWaiting: true},
		"Already approved as Host-B at "+waiting+". The installer collects the approval the next time it asks the Hub.")
	replay := decide(a.Code, true, "stand-a-again")
	var notWaiting *store.JoinNotWaitingError
	var rejection *store.OperatorRequestError
	if errors.As(replay, &notWaiting) || !errors.As(replay, &rejection) || !rejection.Replayed || rejection.Detail != err.Error() {
		t.Fatalf("replay %T %v, want the stored refusal %q", replay, replay, err.Error())
	}

	now = now.Add(45 * time.Second)
	refused(decide(a.Code, true, "stand-a-stopped"), store.JoinStanding{State: store.JoinStandingApproved, Name: "Host-B", At: approvedAt},
		"Already approved as Host-B at "+waiting+". The installer stopped asking: run the join command on the device again and approve the new code.")
	if _, status, err := s.PollJoin(a.Secret); err != nil || status != 200 {
		t.Fatalf("collect: %d %v", status, err)
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET display_name=? WHERE display_name='Host-B'`, "Host-B\x1b[2J‮"); err != nil {
		t.Fatal(err)
	}
	refused(decide(a.Code, true, "stand-a-collected"), store.JoinStanding{State: store.JoinStandingCollected, Name: "Host-B�[2J�", At: approvedAt},
		"Approved as Host-B�[2J� at "+waiting+". The device collected the approval.")

	b := startFixture(t, s, "192.0.2.2")
	if err := decide(b.Code, false, "stand-b"); err != nil {
		t.Fatal(err)
	}
	rejectedAt := decidedAt(store.AuditJoinReject, b.Code)
	refused(decide(b.Code, true, "stand-b-approve"), store.JoinStanding{State: store.JoinStandingRejected, At: rejectedAt},
		"Rejected at "+minute(rejectedAt)+". Run the join command on the device again to ask for a new code.")

	refused(decide("ZZZZ-ZZZZ", true, "stand-unknown"), store.JoinStanding{State: store.JoinStandingMissing},
		"The Hub has no join request with this code. Run the join command on the device again and approve the new code.")

	if _, err := st.DB().Exec(`DELETE FROM audit_log WHERE action=? AND subject=?`, string(store.AuditJoinReject), b.Code); err != nil {
		t.Fatal(err)
	}
	refused(decide(b.Code, true, "stand-b-unrecorded"), store.JoinStanding{},
		"This device is no longer waiting for a decision. Reload the page to see where it stands.")

	// An approval that expired before collection and was approved again
	// names the second registration.
	d := startFixture(t, s, "192.0.2.4")
	name = "Host-D1"
	if err := decide(d.Code, true, "stand-d1"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	if _, status, err := s.PollJoin(d.Secret); err != nil || status != 410 {
		t.Fatalf("poll after the approval expired: %d %v", status, err)
	}
	name = "Host-D2"
	if err := decide(d.Code, true, "stand-d2"); err != nil {
		t.Fatal(err)
	}
	var again string
	if err := st.DB().QueryRow(`SELECT at FROM audit_log WHERE action=? AND subject=? AND outcome='ok' ORDER BY audit_id DESC LIMIT 1`, string(store.AuditJoinApprove), d.Code).Scan(&again); err != nil {
		t.Fatal(err)
	}
	reapprovedAt, _ := time.Parse(time.RFC3339, again)
	refused(decide(d.Code, true, "stand-d-again"), store.JoinStanding{State: store.JoinStandingApproved, Name: "Host-D2", At: reapprovedAt, InstallerWaiting: true},
		"Already approved as Host-D2 at "+minute(reapprovedAt)+". The installer collects the approval the next time it asks the Hub.")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET display_name='' WHERE display_name='Host-D2'`); err != nil {
		t.Fatal(err)
	}
	refused(decide(d.Code, true, "stand-d-unnamed"), store.JoinStanding{},
		"This device is no longer waiting for a decision. Reload the page to see where it stands.")

	c := startFixture(t, s, "192.0.2.3")
	read(c.Code)
	now = c.ExpiresAt.Add(time.Minute)
	refused(decide(c.Code, true, "stand-c"), store.JoinStanding{State: store.JoinStandingExpired, At: c.ExpiresAt},
		"This request expired at "+minute(c.ExpiresAt)+". Run the join command on the device again and approve the new code.")
}

func joinOnlyRow(t *testing.T, s *Service) store.JoinRequest {
	t.Helper()
	rows, err := s.ListJoins()
	if err != nil || len(rows) != 1 {
		t.Fatalf("want one join, got %d: %v", len(rows), err)
	}
	return rows[0]
}

func TestJoinContactAndExpiry(t *testing.T) {
	s, _ := joinFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	j := s.joins()
	j.now = func() time.Time { return now }
	v := startFixture(t, s, "192.0.2.1")
	if v.ExpiresIn != 900 || v.ExpiresAt.Sub(now) != 15*time.Minute {
		t.Errorf("new request expires_in=%d", v.ExpiresIn)
	}
	first := joinOnlyRow(t, s)
	check := func(at time.Time, waiting bool) {
		t.Helper()
		row := joinOnlyRow(t, s)
		if row.LastContactAt == nil || !row.LastContactAt.Equal(at) || row.InstallerWaiting != waiting || row.Digest != first.Digest || row.Digest != store.JoinDigest(row) {
			t.Errorf("last contact %v, waiting %v, want %v, %v with unchanged digest", row.LastContactAt, row.InstallerWaiting, at, waiting)
		}
	}
	check(now, true)
	now = now.Add(31 * time.Second)
	check(first.CreatedAt, false)
	if !s.JoinBundleAuthorized(v.Secret, "linux", "amd64") {
		t.Fatal("bundle refused")
	}
	check(now, true)
	now = now.Add(time.Minute)
	if _, status, err := s.PollJoin(v.Secret); status != 202 || err != nil {
		t.Fatal(status, err)
	}
	polled := now
	now = now.Add(5 * time.Second)
	check(polled, true)
	approveFixture(t, s, v.Code)
	now = v.ExpiresAt
	if _, status, err := s.PollJoin(v.Secret); status != 410 || err != nil {
		t.Fatal(status, err)
	}
	if !j.contact(v.Code).at.IsZero() {
		t.Fatal("expired contact retained")
	}
}

func TestJoinLifetimeAtResponse(t *testing.T) {
	s, _ := joinFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	s.joins().now = func() time.Time {
		at := now
		now = now.Add(2 * time.Second)
		return at
	}
	if got := startFixture(t, s, "192.0.2.1").ExpiresIn; got != 898 {
		t.Fatalf("expires_in=%d, want 898 after two seconds", got)
	}
}

func TestJoinStaleInstallerRefusal(t *testing.T) {
	s, st := joinFixture(t)
	now := time.Now().UTC()
	s.joins().now = func() time.Time { return now }
	v := startFixture(t, s, "192.0.2.1")
	now = now.Add(time.Minute)
	if _, status, err := s.PollJoin(v.Secret); status != 202 || err != nil {
		t.Fatal(status, err)
	}
	now = now.Add(31 * time.Second)
	row := joinOnlyRow(t, s)
	if row.InstallerWaiting {
		t.Fatal("installer still waiting after 31 seconds")
	}
	const hub = "https://hub.example.com"
	req := JoinDecisionRequest{Code: v.Code, DisplayName: "Sample", Approve: true, PreviewDigest: row.Digest, IdempotencyKey: "join-stale", Hub: hub, Bundle: JoinBundle{hub + "/v1/join/bundle/linux-amd64", strings.Repeat("a", 64)}}
	const detail = "The installer on this device has not asked the Hub in the last 30 seconds. The list shows whether it is asking again; if it is not, run the join command on the device again and approve the new code."
	refused := func() {
		t.Helper()
		_, err := s.DecideJoin(t.Context(), req)
		if err == nil {
			t.Error("approved a stale installer")
			return
		}
		status, code, got := HTTPError(err)
		if status != 409 || code != "JOIN_INSTALLER_NOT_WAITING" || got != detail {
			t.Errorf("stale approval: HTTP %d %s, want HTTP 409 JOIN_INSTALLER_NOT_WAITING", status, code)
		}
	}
	refused()
	var machines, tickets int
	if err := st.DB().QueryRow("SELECT (SELECT COUNT(*) FROM machine_registry), (SELECT COUNT(*) FROM enrollment_tokens)").Scan(&machines, &tickets); err != nil || machines != 0 || tickets != 0 {
		t.Errorf("refusal created %d machines and %d tickets: %v", machines, tickets, err)
	}
	audit, err := st.Audit("", 10)
	if err != nil || len(audit) != 1 || audit[0].Action != store.AuditJoinApprove || audit[0].OK || audit[0].Subject != v.Code || audit[0].Detail != detail || audit[0].IdempotencyKey != req.IdempotencyKey {
		t.Fatalf("missing refusal audit: %v", err)
	}
	if _, status, err := s.PollJoin(v.Secret); status != 202 || err != nil {
		t.Fatal(status, err)
	}
	refused() // Same key replays the refusal even after contact resumes.
	now = now.Add(31 * time.Second)
	result, err := decideJoinFixture(t, s, JoinDecisionRequest{Code: v.Code})
	if err != nil || result.State != "rejected" {
		t.Fatalf("reject stale request: %s %v", result.State, err)
	}
}

func TestJoinContactAfterRestart(t *testing.T) {
	s, st := joinFixture(t)
	v := startFixture(t, s, "192.0.2.1")
	s = New(st)
	row := joinOnlyRow(t, s)
	if row.LastContactAt != nil || row.InstallerWaiting {
		t.Fatal("unexpected contact after restart")
	}
	if _, status, err := s.PollJoin(v.Secret); status != 202 || err != nil {
		t.Fatal(status, err)
	}
	if row = joinOnlyRow(t, s); !row.InstallerWaiting || row.LastContactAt == nil {
		t.Error("pending poll did not restore contact")
	}
	approveFixture(t, s, v.Code)
	s = New(st)
	if p, status, err := s.PollJoin(v.Secret); status != 410 || p.State != "approval_expired" || err != nil {
		t.Fatal(status, err)
	}
	if row = joinOnlyRow(t, s); !row.InstallerWaiting || row.LastContactAt == nil {
		t.Error("410 poll did not restore contact")
	}
}

// The list names an approval its installer has not collected yet. The name
// stays out of the operator document, and an approval the Hub no longer
// holds reads as expired without one.
func TestJoinListNamesTheApproval(t *testing.T) {
	s, st := joinFixture(t)
	v := startFixture(t, s, "192.0.2.1")
	if row := joinOnlyRow(t, s); row.ApprovedName != "" {
		t.Fatalf("pending row named %q", row.ApprovedName)
	}
	const hub = "https://hub.example.com"
	if _, err := decideJoinFixture(t, s, JoinDecisionRequest{Code: v.Code, DisplayName: "Lab Printer", Approve: true, Hub: hub, Bundle: JoinBundle{hub + "/v1/join/bundle/linux-amd64", strings.Repeat("a", 64)}, Actor: Actor{SourceKind: SourceKindWeb}}); err != nil {
		t.Fatal(err)
	}
	row := joinOnlyRow(t, s)
	if row.State != "approved" || row.ApprovedName != "Lab Printer" {
		t.Fatalf("approved row: state %s, name %q", row.State, row.ApprovedName)
	}
	raw, err := json.Marshal(JoinRequestsResult{Requests: []store.JoinRequest{row}})
	if err != nil || !strings.Contains(string(raw), `"approved_name":"Lab Printer"`) {
		t.Fatalf("operator document lacks the approved name: %s %v", raw, err)
	}
	if row := joinOnlyRow(t, New(st)); row.State != "approval_expired" || row.ApprovedName != "" {
		t.Fatalf("after restart: state %s, name %q", row.State, row.ApprovedName)
	}
}

type joinRoundTrip func(*http.Request) (*http.Response, error)

func (f joinRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A browser that submits twice abandons its first request. The approval it
// carried is completed anyway, and the second submit replays it.
func TestJoinApprovalOutlivesItsRequest(t *testing.T) {
	s, st := joinFixture(t)
	started := startFixture(t, s, "192.0.2.1")
	ctx, gone := context.WithCancel(t.Context())
	defer gone()
	answer := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	s.ConfigureJoinKeys(&tailnet.JoinKeys{ClientID: "sample", ClientSecret: "fixture", HTTP: &http.Client{Transport: joinRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v2/oauth/token" {
			return answer(`{"access_token":"fixture"}`)
		}
		gone()
		return answer(`{"key":"fixture"}`)
	})}})
	rows, err := s.ListJoins()
	if err != nil || len(rows) != 1 {
		t.Fatal("missing request", err)
	}
	const hub = "https://hub.example.com"
	req := JoinDecisionRequest{Code: started.Code, DisplayName: "Sample", Approve: true, PreviewDigest: rows[0].Digest, IdempotencyKey: "join-twice", Hub: hub, Bundle: JoinBundle{hub + "/v1/join/bundle/linux-amd64", strings.Repeat("a", 64)}}
	first, err := s.DecideJoin(ctx, req)
	if err != nil || first.State != "approved" || first.MachineID == "" || ctx.Err() == nil {
		t.Fatalf("abandoned approval = %+v, %v (request gone: %v)", first, err, ctx.Err())
	}
	second, err := s.DecideJoin(t.Context(), req)
	if err != nil || !second.Replayed || second.MachineID != first.MachineID {
		t.Fatalf("second submit = %+v, %v", second, err)
	}
	fleet, err := st.Overview(time.Now().UTC())
	if err != nil || len(fleet.Machines) != 1 || fleet.Machines[0].MachineID != first.MachineID {
		t.Fatalf("registrations after two submits = %+v, %v", fleet.Machines, err)
	}
}

func TestJoinPollDuringApproval(t *testing.T) {
	s, _ := joinFixture(t)
	j := s.joins()
	start := time.Now().UTC()
	now := start
	j.now = func() time.Time { return now }
	b := startFixture(t, s, "192.0.2.1")
	now = start.Add(time.Minute)
	a := startFixture(t, s, "192.0.2.2")
	entered, release := make(chan struct{}), make(chan struct{})
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/oauth/token" {
			close(entered)
			<-release
			fmt.Fprint(w, `{"access_token":"fixture"}`)
			return
		}
		fmt.Fprint(w, `{"key":"fixture"}`)
	}))
	defer keys.Close()
	s.ConfigureJoinKeys(&tailnet.JoinKeys{ClientID: "sample", ClientSecret: "fixture", BaseURL: keys.URL})
	rows, err := s.ListJoins()
	if err != nil || len(rows) != 2 || rows[1].Code != a.Code {
		t.Fatal("missing second request", err)
	}
	const hub = "https://hub.example.com"
	approved := make(chan error, 1)
	go func() {
		_, err := s.DecideJoin(t.Context(), JoinDecisionRequest{Code: a.Code, DisplayName: "Sample", Approve: true, PreviewDigest: rows[1].Digest, IdempotencyKey: "join-busy", Hub: hub, Bundle: JoinBundle{hub + "/v1/join/bundle/linux-amd64", strings.Repeat("a", 64)}})
		approved <- err
	}()
	select {
	case <-entered:
	case err := <-approved:
		t.Fatal("approval did not mint a key", err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("approval did not start")
	}
	polled := make(chan int, 1)
	go func() { _, status, _ := s.PollJoin(b.Secret); polled <- status }()
	deadline := time.Now().Add(2 * time.Second)
	for !j.contact(b.Code).at.Equal(now) && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if !j.contact(b.Code).at.Equal(now) {
		t.Error("poll contact blocked behind another approval")
	}
	close(release)
	if err := <-approved; err != nil {
		t.Fatal(err)
	}
	if status := <-polled; status != 202 {
		t.Fatal(status)
	}
	s.ConfigureJoinKeys(nil)
	approveFixture(t, s, b.Code)
}

// Attention counts join requests the way the join page and the CLI do: an
// installer asking now counts and one that stopped asking does not. After a
// Hub restart, every pending request counts until its installer asks again.
func TestWaitingForApprovalCountMatchesTheJoinList(t *testing.T) {
	s, st := joinFixture(t)
	now := time.Now().UTC()
	s.joins().now = func() time.Time { return now }
	asking := startFixture(t, s, "192.0.2.1")
	startFixture(t, s, "192.0.2.2")
	now = now.Add(31 * time.Second)
	if _, status, err := s.PollJoin(asking.Secret); status != 202 || err != nil {
		t.Fatal(status, err)
	}
	check := func(s *Service, want int) {
		t.Helper()
		got, err := s.WaitingForApprovalCount()
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.ListJoins()
		if err != nil {
			t.Fatal(err)
		}
		listed := 0
		for _, row := range rows {
			if row.WaitingForApproval() {
				listed++
			}
		}
		if len(rows) != 2 || got != want || listed != want {
			t.Fatalf("rows %d, count %d, list counts %d; want 2 rows and %d waiting", len(rows), got, listed, want)
		}
	}
	check(s, 1)
	check(New(st), 2)
}
