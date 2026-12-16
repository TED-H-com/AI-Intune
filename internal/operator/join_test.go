package operator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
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
