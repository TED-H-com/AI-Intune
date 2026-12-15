package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// credentialFixture enrolls one machine and returns its id and credential.
// Tests never print a credential: failures name the step, not the value.
func credentialFixture(t *testing.T, name string) (*Store, string, string, *time.Time) {
	t.Helper()
	st := newTestStore(t)
	clock := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return clock }
	tok, err := st.CreateEnrollToken(name, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	machineID, agentTok, err := st.RedeemEnrollToken(tok, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: tok,
		Hostname: name, OS: "linux", Arch: "amd64", UnixUser: "example-user",
	}, clock)
	if err != nil {
		t.Fatal(err)
	}
	return st, machineID, agentTok, &clock
}

func credentialRequest(machineID string, preview OperatorAgentCredentialPreview, key string) OperatorAgentCredentialRequest {
	return OperatorAgentCredentialRequest{
		MachineID: machineID, ConfirmDisplayName: preview.Credential.DisplayName,
		PreviewDigest: preview.PreviewDigest, Reason: "routine credential hygiene",
		IdempotencyKey: key, RequestDigest: "sha256:" + sha256Hex(key),
		Audit: AuditEntry{SourceAddr: "100.64.0.20", AuthSubject: "tailscale-user:20", SourceKind: "operator-api"},
	}
}

func recordCredentialCheckin(t *testing.T, st *Store, machineID string, at time.Time, supports bool) {
	t.Helper()
	uptime := int64(60)
	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: at, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, CredentialRotationV1: supports,
	}, at); err != nil {
		t.Fatal(err)
	}
}

func requestRotation(t *testing.T, st *Store, machineID, key string) OperatorAgentCredentialResult {
	t.Helper()
	preview, err := st.PreviewAgentCredentialRotation(machineID)
	if err != nil {
		t.Fatalf("rotation preview: %v", err)
	}
	result, err := st.ApplyAgentCredentialRotation(credentialRequest(machineID, preview, key))
	if err != nil {
		t.Fatalf("rotation apply: %v", err)
	}
	return result
}

func authenticatesAs(t *testing.T, st *Store, bearer, machineID string) bool {
	t.Helper()
	got, err := st.AuthenticateAgent(bearer)
	if errors.Is(err, ErrUnauthorized) {
		return false
	}
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if got != machineID {
		t.Fatalf("authenticated as another machine")
	}
	return true
}

func credentialState(t *testing.T, st *Store, machineID string) AgentCredentialStatus {
	t.Helper()
	status, err := st.AgentCredentialStatus(machineID)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func assertNoPlaintextStored(t *testing.T, st *Store, credentials ...string) {
	t.Helper()
	rows, err := st.db.Query(`SELECT COALESCE(m.agent_token_hash,''), COALESCE(c.pending_hash,''),
	 COALESCE(c.previous_hash,'') FROM machine_registry m LEFT JOIN machine_credentials c USING (machine_id)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var cur, pending, prev string
		if err := rows.Scan(&cur, &pending, &prev); err != nil {
			t.Fatal(err)
		}
		for _, stored := range []string{cur, pending, prev} {
			for _, credential := range credentials {
				if stored != "" && strings.Contains(stored, credential) {
					t.Fatal("a plaintext credential was stored")
				}
			}
		}
	}
	var audits int
	for _, credential := range credentials {
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE instr(COALESCE(detail,''),?)>0
		 OR instr(COALESCE(reason,''),?)>0`, credential, credential).Scan(&audits); err != nil {
			t.Fatal(err)
		}
		if audits != 0 {
			t.Fatal("a plaintext credential reached the audit log")
		}
	}
}

func TestAgentCredentialRotationHandsOverThenRetiresTheOldCredential(t *testing.T) {
	st, machineID, oldTok, clock := credentialFixture(t, "rotate-a")
	enrolledAt := *clock
	status := credentialState(t, st, machineID)
	if status.State != AgentCredentialActive || status.IssuedAt == nil || !status.IssuedAt.Equal(enrolledAt) ||
		status.RotatedAt != nil {
		t.Fatalf("fresh status=%+v", status)
	}

	// An Agent that has not said it can rotate: the request waits.
	*clock = clock.Add(time.Minute)
	recordCredentialCheckin(t, st, machineID, *clock, false)
	result := requestRotation(t, st, machineID, "rotate-a-1")
	if result.State != AgentCredentialRotationWaitingAgent || result.Replayed || !result.Audited {
		t.Fatalf("rotation result=%+v", result)
	}
	if got := credentialState(t, st, machineID).State; got != AgentCredentialRotationWaitingAgent {
		t.Fatalf("state=%s", got)
	}
	if requested, err := st.AgentCredentialRotationRequested(machineID); err != nil || !requested {
		t.Fatalf("rotation flag=%v err=%v", requested, err)
	}
	if !authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("an old Agent stopped working while the rotation waits")
	}

	// The Agent upgrades and advertises the capability.
	*clock = clock.Add(time.Minute)
	recordCredentialCheckin(t, st, machineID, *clock, true)
	if got := credentialState(t, st, machineID).State; got != AgentCredentialRotationRequested {
		t.Fatalf("state=%s", got)
	}

	*clock = clock.Add(time.Second)
	issuedAt := *clock
	newTok, err := st.IssueAgentCredential(machineID, oldTok, "100.64.0.30")
	if err != nil || newTok == "" || newTok == oldTok {
		t.Fatalf("issue err=%v empty=%v same=%v", err, newTok == "", newTok == oldTok)
	}
	status = credentialState(t, st, machineID)
	if status.State != AgentCredentialRotationIssued || status.RotationIssuedAt == nil {
		t.Fatalf("issued status=%+v", status)
	}
	if !authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("the current credential stopped working before the Agent used the new one")
	}

	// First use of the new credential makes it current.
	*clock = clock.Add(5 * time.Second)
	switchedAt := *clock
	if !authenticatesAs(t, st, newTok, machineID) {
		t.Fatal("the new credential was refused")
	}
	status = credentialState(t, st, machineID)
	if status.State != AgentCredentialActive || status.RotatedAt == nil || !status.RotatedAt.Equal(switchedAt) ||
		status.IssuedAt == nil || !status.IssuedAt.Equal(issuedAt) || status.RotationRequestedAt != nil ||
		status.PreviousValidUntil == nil || !status.PreviousValidUntil.Equal(switchedAt.Add(AgentCredentialOverlap)) {
		t.Fatalf("rotated status=%+v", status)
	}
	if requested, _ := st.AgentCredentialRotationRequested(machineID); requested {
		t.Fatal("the rotation flag is still set after the switch")
	}

	// The old credential covers requests already in flight, then stops.
	if !authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("the previous credential stopped before the overlap ended")
	}
	if ok, err := st.AgentTokenCurrent(machineID, oldTok); err != nil || !ok {
		t.Fatalf("terminal link closed early ok=%v err=%v", ok, err)
	}
	*clock = switchedAt.Add(AgentCredentialOverlap)
	if authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("the previous credential still works after the overlap")
	}
	if ok, _ := st.AgentTokenCurrent(machineID, oldTok); ok {
		t.Fatal("a terminal link on the previous credential stays open after the overlap")
	}
	if !authenticatesAs(t, st, newTok, machineID) {
		t.Fatal("the new credential stopped working")
	}
	if credentialState(t, st, machineID).PreviousValidUntil != nil {
		t.Fatal("status still shows the previous credential after the overlap")
	}
	// The previous credential cannot mint another one.
	if _, err := st.IssueAgentCredential(machineID, oldTok, ""); !errors.Is(err, ErrCredentialRotationNotRequested) {
		t.Fatalf("issue with previous credential err=%v", err)
	}

	entries, err := st.Audit(machineID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, entry := range entries {
		actions = append(actions, string(entry.Action))
	}
	got := strings.Join(actions, ",")
	if got != "agent-credential-switch,agent-credential-issue,agent-credential-rotate" {
		t.Fatalf("audit actions=%s", got)
	}
	assertNoPlaintextStored(t, st, oldTok, newTok)
}

// A crash between the exchange and the write, or a lost response, leaves the
// Agent on its old credential. It asks again; the Hub replaces the unused
// credential and the first one never works.
func TestAgentCredentialCrashBetweenExchangeAndWriteDoesNotStrandTheAgent(t *testing.T) {
	st, machineID, oldTok, clock := credentialFixture(t, "rotate-crash")
	recordCredentialCheckin(t, st, machineID, *clock, true)
	requestRotation(t, st, machineID, "rotate-crash-1")

	*clock = clock.Add(time.Second)
	lost, err := st.IssueAgentCredential(machineID, oldTok, "")
	if err != nil {
		t.Fatal(err)
	}
	// The Agent restarts with the credential still on disk.
	*clock = clock.Add(time.Minute)
	if !authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("the Agent is stranded after losing the new credential")
	}
	if requested, _ := st.AgentCredentialRotationRequested(machineID); !requested {
		t.Fatal("the next check-in would not ask again")
	}
	saved, err := st.IssueAgentCredential(machineID, oldTok, "")
	if err != nil || saved == lost {
		t.Fatalf("reissue err=%v same=%v", err, saved == lost)
	}
	if authenticatesAs(t, st, lost, machineID) {
		t.Fatal("the replaced, never-used credential still works")
	}
	// Crash after the write: the restarted Agent uses the saved credential.
	*clock = clock.Add(time.Minute)
	if !authenticatesAs(t, st, saved, machineID) {
		t.Fatal("the saved credential was refused after a restart")
	}
	if st := credentialState(t, st, machineID); st.State != AgentCredentialActive {
		t.Fatalf("state=%s", st.State)
	}
	assertNoPlaintextStored(t, st, oldTok, lost, saved)
}

// Two requests on the new credential at once: one switches, the other finds
// it already current. Neither is refused.
func TestAgentCredentialSwitchIsIdempotent(t *testing.T) {
	st, machineID, oldTok, clock := credentialFixture(t, "rotate-race")
	requestRotation(t, st, machineID, "rotate-race-1")
	newTok, err := st.IssueAgentCredential(machineID, oldTok, "")
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	if err := st.promoteAgentCredential(machineID, hashToken(newTok), ""); err != nil {
		t.Fatal(err)
	}
	if err := st.promoteAgentCredential(machineID, hashToken(newTok), ""); err != nil {
		t.Fatalf("second switch err=%v", err)
	}
	var switches int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=?`,
		string(AuditAgentCredentialSwitch)).Scan(&switches); err != nil || switches != 1 {
		t.Fatalf("switch audits=%d err=%v", switches, err)
	}
}

func TestAgentCredentialExchangeRefusals(t *testing.T) {
	st, machineID, oldTok, _ := credentialFixture(t, "exchange-refusals")
	if _, err := st.IssueAgentCredential(machineID, oldTok, ""); !errors.Is(err, ErrCredentialRotationNotRequested) {
		t.Fatalf("no request err=%v", err)
	}
	if _, err := st.IssueAgentCredential("missing", oldTok, ""); !errors.Is(err, ErrCredentialRotationNotRequested) {
		t.Fatalf("unknown machine err=%v", err)
	}
	requestRotation(t, st, machineID, "exchange-refusals-1")
	if _, err := st.IssueAgentCredential(machineID, "not-the-credential", ""); !errors.Is(err, ErrCredentialRotationNotRequested) {
		t.Fatalf("wrong bearer err=%v", err)
	}
	pending, err := st.IssueAgentCredential(machineID, oldTok, "")
	if err != nil {
		t.Fatal(err)
	}
	// A pending credential cannot mint another before it is used.
	if _, err := st.IssueAgentCredential(machineID, pending, ""); !errors.Is(err, ErrCredentialRotationNotRequested) {
		t.Fatalf("pending bearer err=%v", err)
	}
	if err := st.RetireMachine(machineID, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IssueAgentCredential(machineID, oldTok, ""); !errors.Is(err, ErrCredentialRotationNotRequested) {
		t.Fatalf("retired err=%v", err)
	}
	if authenticatesAs(t, st, pending, machineID) || authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("a retired machine authenticated")
	}
}

func TestAgentCredentialRevocationStopsEveryCredentialAndKeepsTheRow(t *testing.T) {
	st, machineID, firstTok, clock := credentialFixture(t, "revoke-a")
	// One completed rotation leaves a previous credential inside the overlap,
	// then a second rotation leaves a pending one.
	requestRotation(t, st, machineID, "revoke-a-1")
	secondTok, err := st.IssueAgentCredential(machineID, firstTok, "")
	if err != nil {
		t.Fatal(err)
	}
	if !authenticatesAs(t, st, secondTok, machineID) {
		t.Fatal("switch failed")
	}
	*clock = clock.Add(time.Minute)
	requestRotation(t, st, machineID, "revoke-a-2")
	thirdTok, err := st.IssueAgentCredential(machineID, secondTok, "")
	if err != nil {
		t.Fatal(err)
	}

	preview, err := st.PreviewAgentCredentialRevocation(machineID)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Second)
	result, err := st.ApplyAgentCredentialRevocation(credentialRequest(machineID, preview, "revoke-a-3"))
	if err != nil || result.State != AgentCredentialRevoked || !result.AppliedAt.Equal(*clock) {
		t.Fatalf("revoke result=%+v err=%v", result, err)
	}
	for name, tok := range map[string]string{"previous": firstTok, "current": secondTok, "pending": thirdTok} {
		if authenticatesAs(t, st, tok, machineID) {
			t.Fatalf("the %s credential works after revocation", name)
		}
		if ok, _ := st.AgentTokenCurrent(machineID, tok); ok {
			t.Fatalf("a terminal link on the %s credential stays open", name)
		}
	}
	status := credentialState(t, st, machineID)
	if status.State != AgentCredentialRevoked || status.RevokedAt == nil || !status.RevokedAt.Equal(*clock) ||
		status.IssuedAt == nil || status.Retired {
		t.Fatalf("revoked status=%+v", status)
	}
	machine, err := st.GetMachine(machineID)
	if err != nil || machine.RetiredAt != nil {
		t.Fatalf("revoke changed the registry row: %+v err=%v", machine, err)
	}
	if requested, _ := st.AgentCredentialRotationRequested(machineID); requested {
		t.Fatal("a revoked machine is still asked to rotate")
	}
	// Revocation has nothing more to stop, and rotation has nothing to rotate.
	if _, err := st.PreviewAgentCredentialRevocation(machineID); operatorCode(err) != OperatorCodeAgentCredentialUnavailable {
		t.Fatalf("second revoke preview err=%v", err)
	}
	if _, err := st.PreviewAgentCredentialRotation(machineID); operatorCode(err) != OperatorCodeAgentCredentialUnavailable {
		t.Fatalf("rotate after revoke err=%v", err)
	}
	assertNoPlaintextStored(t, st, firstTok, secondTok, thirdTok)
}

func TestAgentCredentialRevocationOfARetiredMachine(t *testing.T) {
	st, machineID, tok, clock := credentialFixture(t, "revoke-retired")
	if err := st.RetireMachine(machineID, clock.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PreviewAgentCredentialRotation(machineID); operatorCode(err) != OperatorCodeMachineRetired {
		t.Fatalf("rotate retired err=%v", err)
	}
	preview, err := st.PreviewAgentCredentialRevocation(machineID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyAgentCredentialRevocation(credentialRequest(machineID, preview, "revoke-retired-1")); err != nil {
		t.Fatal(err)
	}
	if err := st.UnretireMachine(machineID, clock.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if authenticatesAs(t, st, tok, machineID) {
		t.Fatal("unretiring brought a revoked credential back")
	}
}

func TestEnrollmentClearsCredentialState(t *testing.T) {
	st := newTestStore(t)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }
	machineID, ticket, err := st.CreateEnrollTokenFor("bound-row", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got := credentialState(t, st, machineID).State; got != AgentCredentialNone {
		t.Fatalf("pending row state=%s", got)
	}
	if _, err := st.db.Exec(`INSERT INTO machine_credentials (machine_id, updated_at, revoked_at) VALUES (?,?,?)`,
		machineID, fmtTime(now), fmtTime(now)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RedeemEnrollToken(ticket, model.EnrollRequest{SchemaVersion: model.SchemaVersion,
		EnrollToken: ticket, Hostname: "bound-row", OS: "linux", Arch: "amd64"}, now); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM machine_credentials WHERE machine_id=?`, machineID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("credential rows=%d err=%v", rows, err)
	}
	if got := credentialState(t, st, machineID).State; got != AgentCredentialActive {
		t.Fatalf("enrolled state=%s", got)
	}
}

func TestAgentCredentialOperatorRefusals(t *testing.T) {
	st, machineID, tok, clock := credentialFixture(t, "refusals")
	preview, err := st.PreviewAgentCredentialRotation(machineID)
	if err != nil {
		t.Fatal(err)
	}
	base := credentialRequest(machineID, preview, "")
	cases := []struct {
		name   string
		edit   func(*OperatorAgentCredentialRequest)
		revoke bool
		code   string
	}{
		{"missing key", func(r *OperatorAgentCredentialRequest) { r.IdempotencyKey = "" }, false, OperatorCodeIdempotencyKeyRequired},
		{"missing digest", func(r *OperatorAgentCredentialRequest) { r.IdempotencyKey, r.RequestDigest = "k-digest", "" }, false, OperatorCodeRequestDigestRequired},
		{"unknown machine", func(r *OperatorAgentCredentialRequest) { r.MachineID, r.IdempotencyKey = "missing", "k-missing" }, false, OperatorCodeMachineNotFound},
		{"no reason", func(r *OperatorAgentCredentialRequest) { r.Reason, r.IdempotencyKey = "", "k-reason" }, false, OperatorCodeReasonRequired},
		{"no preview", func(r *OperatorAgentCredentialRequest) { r.PreviewDigest, r.IdempotencyKey = "", "k-nopreview" }, false, OperatorCodePreviewRequired},
		{"stale preview", func(r *OperatorAgentCredentialRequest) { r.PreviewDigest, r.IdempotencyKey = "sha256:00", "k-stale" }, false, OperatorCodePreviewStale},
		{"revoke wrong name", func(r *OperatorAgentCredentialRequest) { r.ConfirmDisplayName, r.IdempotencyKey = "other", "k-name" }, true, OperatorCodeAgentCredentialConfirmationMismatch},
	}
	for _, tc := range cases {
		req := base
		req.RequestDigest = "sha256:" + sha256Hex(tc.name)
		tc.edit(&req)
		apply := st.ApplyAgentCredentialRotation
		if tc.revoke {
			apply = st.ApplyAgentCredentialRevocation
		}
		if _, err := apply(req); operatorCode(err) != tc.code {
			t.Fatalf("%s: err=%v want %s", tc.name, err, tc.code)
		}
	}
	// A rejection is persisted: the same key and body replays it.
	stale := base
	stale.PreviewDigest, stale.IdempotencyKey, stale.RequestDigest = "sha256:00", "k-stale", "sha256:"+sha256Hex("stale preview")
	_, err = st.ApplyAgentCredentialRotation(stale)
	var rejection *OperatorRequestError
	if !errors.As(err, &rejection) || !rejection.Replayed || rejection.Code != OperatorCodePreviewStale {
		t.Fatalf("replayed rejection=%+v", err)
	}

	// Success, then the same key replays without requesting again.
	ok := base
	ok.IdempotencyKey, ok.RequestDigest = "k-ok", "sha256:"+sha256Hex("ok")
	first, err := st.ApplyAgentCredentialRotation(ok)
	if err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Minute)
	again, err := st.ApplyAgentCredentialRotation(ok)
	if err != nil || !again.Replayed || again.AppliedAt != first.AppliedAt {
		t.Fatalf("replay=%+v err=%v", again, err)
	}
	// The same key with another body is a conflict.
	conflict := ok
	conflict.RequestDigest = "sha256:" + sha256Hex("other body")
	if _, err := st.ApplyAgentCredentialRotation(conflict); operatorCode(err) != OperatorCodeIdempotencyConflict {
		t.Fatalf("conflict err=%v", err)
	}
	// A second rotation while one waits is refused, at preview and at apply.
	if _, err := st.PreviewAgentCredentialRotation(machineID); operatorCode(err) != OperatorCodeAgentCredentialRotationPending {
		t.Fatalf("pending preview err=%v", err)
	}
	pending := base
	pending.IdempotencyKey, pending.RequestDigest = "k-pending", "sha256:"+sha256Hex("pending")
	if _, err := st.ApplyAgentCredentialRotation(pending); operatorCode(err) != OperatorCodeAgentCredentialRotationPending {
		t.Fatalf("pending apply err=%v", err)
	}
	// A machine that never enrolled has no credential to rotate or revoke.
	unenrolled, _, err := st.CreateEnrollTokenFor("never-enrolled", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PreviewAgentCredentialRotation(unenrolled); operatorCode(err) != OperatorCodeAgentCredentialUnavailable {
		t.Fatalf("unenrolled rotate err=%v", err)
	}
	if _, err := st.PreviewAgentCredentialRevocation(unenrolled); operatorCode(err) != OperatorCodeAgentCredentialUnavailable {
		t.Fatalf("unenrolled revoke err=%v", err)
	}
	if _, err := st.PreviewAgentCredentialRotation("missing"); operatorCode(err) != OperatorCodeMachineNotFound {
		t.Fatalf("missing preview err=%v", err)
	}
	if !authenticatesAs(t, st, tok, machineID) {
		t.Fatal("refusals changed the credential")
	}
	var audits int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND outcome='failed'`,
		string(AuditAgentCredentialRotate)).Scan(&audits); err != nil || audits == 0 {
		t.Fatalf("refusals were not audited: %d err=%v", audits, err)
	}
}

// Lists show the revoked state from one read. It must agree with the state
// each machine's page shows: revoked until a new enrollment, never for a
// machine whose credential works.
func TestRevokedAgentCredentialsAgreesWithEachMachinesState(t *testing.T) {
	st, revokedID, _, clock := credentialFixture(t, "listed-revoked")
	ticket, err := st.CreateEnrollToken("listed-active", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	activeID, _, err := st.RedeemEnrollToken(ticket, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: ticket,
		Hostname: "listed-active", OS: "linux", Arch: "amd64", UnixUser: "example-user",
	}, *clock)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := st.PreviewAgentCredentialRevocation(revokedID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyAgentCredentialRevocation(credentialRequest(revokedID, preview, "listed-revoked-1")); err != nil {
		t.Fatal(err)
	}
	revoked, err := st.RevokedAgentCredentials()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{revokedID, activeID} {
		if want := credentialState(t, st, id).State == AgentCredentialRevoked; revoked[id] != want {
			t.Fatalf("machine %s listed revoked=%v, its state says %v", id, revoked[id], want)
		}
	}
	if !revoked[revokedID] || len(revoked) != 1 {
		t.Fatalf("revoked set=%v", revoked)
	}
	// A credential row that still says revoked while a credential works (a
	// new ticket bound to the row before the row is cleared) is not revoked.
	if _, err := st.db.Exec(`INSERT INTO machine_credentials (machine_id, updated_at, revoked_at) VALUES (?,?,?)`,
		activeID, fmtTime(*clock), fmtTime(*clock)); err != nil {
		t.Fatal(err)
	}
	if revoked, err = st.RevokedAgentCredentials(); err != nil || revoked[activeID] {
		t.Fatalf("a working credential is listed as revoked: %v err=%v", revoked, err)
	}
	if got := credentialState(t, st, activeID).State; got != AgentCredentialActive {
		t.Fatalf("state=%s", got)
	}
}

// An Agent that cannot save its new credential asks again, and each answer
// replaces the unused one. The first issue is audited, and so is a request
// from another address, but the same Agent asking again from the same
// address is the same event and writes no new row.
func TestRepeatedReplacementFromTheSameAddressIsAuditedOnce(t *testing.T) {
	st, machineID, oldTok, clock := credentialFixture(t, "rotate-reissue")
	recordCredentialCheckin(t, st, machineID, *clock, true)
	requestRotation(t, st, machineID, "rotate-reissue-1")
	issueRows := func() int {
		t.Helper()
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE machine_id=? AND action=?`,
			machineID, string(AuditAgentCredentialIssue)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	issue := func(addr string) string {
		t.Helper()
		*clock = clock.Add(2 * time.Minute)
		tok, err := st.IssueAgentCredential(machineID, oldTok, addr)
		if err != nil {
			t.Fatalf("issue from %s: %v", addr, err)
		}
		return tok
	}

	var last string
	for range 6 {
		last = issue("100.64.0.30")
	}
	if n := issueRows(); n != 1 {
		t.Fatalf("six issues from one address wrote %d audit rows, want 1", n)
	}
	issue("100.64.0.99")
	issue("100.64.0.99")
	if n := issueRows(); n != 2 {
		t.Fatalf("a request from a second address: %d rows, want 2", n)
	}
	last = issue("100.64.0.30")
	if n := issueRows(); n != 3 {
		t.Fatalf("back to the first address: %d rows, want 3", n)
	}
	// Every replacement still ended the credential before it.
	if !authenticatesAs(t, st, last, machineID) || !authenticatesAs(t, st, oldTok, machineID) {
		t.Fatal("the newest credential and the current one must both work")
	}

	// A new rotation starts a new record, even from the same address.
	*clock = clock.Add(20 * time.Minute)
	requestRotation(t, st, machineID, "rotate-reissue-2")
	newTok, err := st.IssueAgentCredential(machineID, last, "100.64.0.30")
	if err != nil {
		t.Fatal(err)
	}
	if n := issueRows(); n != 4 {
		t.Fatalf("the first issue of a new rotation: %d rows, want 4", n)
	}
	assertNoPlaintextStored(t, st, oldTok, last, newTok)
}

// A monitor-only device keeps reporting with its credential. Revoking it is
// a Hub-side write, so it stays available. Rotation needs the Agent to take a
// new credential, so preview and apply both refuse it, with one sentence.
func TestMonitorOnlyDeviceCanRevokeButNotRotateItsCredential(t *testing.T) {
	st, machineID, tok, _ := credentialFixture(t, "monitor-only")
	managedPreview, err := st.PreviewAgentCredentialRotation(machineID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`,
		machineID); err != nil {
		t.Fatal(err)
	}

	_, previewErr := st.PreviewAgentCredentialRotation(machineID)
	_, applyErr := st.ApplyAgentCredentialRotation(credentialRequest(machineID, managedPreview, "k-monitor-rotate"))
	var preview, apply *OperatorRequestError
	if !errors.As(previewErr, &preview) || !errors.As(applyErr, &apply) {
		t.Fatalf("rotation on a monitor-only device: preview err=%v apply err=%v", previewErr, applyErr)
	}
	if preview.Code != "MACHINE_MONITOR_ONLY" || apply.Code != preview.Code ||
		preview.Detail == preview.Code || apply.Detail != preview.Detail {
		t.Fatalf("preview=%+v apply=%+v", preview, apply)
	}
	if got := credentialState(t, st, machineID); got.State != AgentCredentialActive || !authenticatesAs(t, st, tok, machineID) {
		t.Fatalf("a refused rotation changed the credential: %+v", got)
	}

	revoke, err := st.PreviewAgentCredentialRevocation(machineID)
	if err != nil {
		t.Fatalf("revocation preview on a monitor-only device: %v", err)
	}
	if _, err := st.ApplyAgentCredentialRevocation(credentialRequest(machineID, revoke, "k-monitor-revoke")); err != nil {
		t.Fatalf("revocation on a monitor-only device: %v", err)
	}
	if got := credentialState(t, st, machineID); got.State != AgentCredentialRevoked || authenticatesAs(t, st, tok, machineID) {
		t.Fatalf("revocation did not stop the credential: %+v", got)
	}
}
