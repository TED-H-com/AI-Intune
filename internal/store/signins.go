package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/signin"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/google/uuid"
)

type signinMemory struct {
	sync.Mutex
	updates map[string]model.SigninUpdate
	codes   map[string]string
	send    func(string, model.SigninCommand) error
}

type SigninSession struct {
	ID        string    `json:"id"`
	MachineID string    `json:"machine_id"`
	CLI       string    `json:"cli"`
	Slot      int       `json:"slot"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Reason    string    `json:"reason"`
	// ExitStatus is the status the CLI exited with when that exit failed
	// the sign-in; nil when the agent reported none.
	ExitStatus *int `json:"exit_status,omitempty"`
}

// SigninExitFailedReason is the reason a session records when the CLI's exit
// failed the sign-in.
const SigninExitFailedReason = "The CLI could not complete sign-in"

// ErrSigninVersionUnread refuses a Hub-started sign-in for a CLI whose
// version the probe could not read on that machine (SPEC 6.2: an unknown
// version keeps reads and turns writes off). A sign-in writes the CLI's own
// credential files, so it waits until the probe reads the version again.
var ErrSigninVersionUnread = errors.New("the probe could not read this CLI's version on this machine, so the Hub does not start a sign-in for it")

// signinProbeTool names the command the probe reports for a sign-in CLI, or
// "" when the probe does not watch it (gh).
func signinProbeTool(cli string) string {
	switch cli {
	case "claude", "codex", "grok", "agy":
		return cli
	}
	return ""
}

// signinVersionUnread reports whether the latest probe of cli on machine found
// the command but could not read its version.
func signinVersionUnread(q interface{ QueryRow(string, ...any) *sql.Row }, machine, cli string) (bool, error) {
	tool := signinProbeTool(cli)
	if tool == "" {
		return false, nil
	}
	var payload string
	err := q.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind=? AND subject=?`, machine, KindCLITool, tool).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var observed model.CLITool
	if json.Unmarshal([]byte(payload), &observed) != nil {
		return false, nil
	}
	return observed.Support == model.SupportUnsupported, nil
}

func SigninSupported(cli string, slot int) bool {
	return slot >= 1 && slot <= 8 && (cli == "agy" || slot == 1 && (cli == "codex" || cli == "claude" || cli == "grok" || cli == "gh"))
}
func activeSignin(state string) bool {
	return state == "pending" || state == "started" || state == "waiting_for_code" || state == "submitted"
}
func (s *Store) SetSigninTransport(send func(string, model.SigninCommand) error) {
	s.signins.Lock()
	defer s.signins.Unlock()
	s.signins.send = send
}
func (s *Store) SigninSessions() ([]SigninSession, error) {
	rows, e := s.rdb.Query(`SELECT id,machine_id,cli,slot,state,created_at,expires_at,reason,exit_status FROM signin_sessions WHERE state IN ('pending','started','waiting_for_code','submitted') OR created_at>=? ORDER BY created_at DESC`, fmtTime(s.now().Add(-15*time.Minute)))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []SigninSession{}
	for rows.Next() {
		var v SigninSession
		var created, expiry string
		var exit sql.NullInt64
		if e = rows.Scan(&v.ID, &v.MachineID, &v.CLI, &v.Slot, &v.State, &created, &expiry, &v.Reason, &exit); e != nil {
			return nil, e
		}
		v.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		v.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiry)
		if exit.Valid {
			status := int(exit.Int64)
			v.ExitStatus = &status
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CheckinSchedule is when a machine last checked in and when it checks in
// next, by the intervals and Hub stops its verdict uses.
type CheckinSchedule struct {
	Last time.Time
	// DueBy is the latest moment the machine checks in again if it keeps its
	// interval (state.CheckinDueBy).
	DueBy time.Time
	// Deadline is the moment after which it is unreachable
	// (state.CheckinDeadline).
	Deadline time.Time
}

// NextCheckin reads machine's check-in schedule at now. ok is false when it
// never checked in.
func (s *Store) NextCheckin(machine string, now time.Time) (CheckinSchedule, bool, error) {
	now = now.UTC()
	tx, err := s.rdb.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CheckinSchedule{}, false, err
	}
	defer tx.Rollback()
	last, reported, answered, ok, err := latestCheckinSettings(tx, machine, now)
	if err != nil || !ok {
		return CheckinSchedule{}, false, err
	}
	intervals, err := effectiveMachineIntervals(tx, machine, reported, answered)
	if err != nil {
		return CheckinSchedule{}, false, err
	}
	stops, err := hubStops(tx, now)
	if err != nil {
		return CheckinSchedule{}, false, err
	}
	f := state.Facts{EverCheckedIn: true, LastCheckinReceived: last,
		CheckinInterval: intervals.checkin, HubStops: stops}
	return CheckinSchedule{Last: last, DueBy: state.CheckinDueBy(f), Deadline: state.CheckinDeadline(f)}, true, nil
}

func (s *Store) StartSignin(ctx context.Context, machine, cli string, slot int, a AuditEntry) (SigninSession, error) {
	v := SigninSession{ID: uuid.NewString(), MachineID: machine, CLI: cli, Slot: slot, State: "pending", CreatedAt: s.now()}
	v.ExpiresAt = v.CreatedAt.Add(15 * time.Minute)
	if !SigninSupported(cli, slot) {
		return v, errors.New("sign-in is not supported")
	}
	tx, e := s.beginWrite(ctx, "signin_start")
	if e != nil {
		return v, e
	}
	defer tx.Rollback()
	if e := executionAllowedTx(tx, machine); e != nil {
		return v, e
	}
	var osname string
	if e = tx.QueryRow(`SELECT os FROM machine_registry WHERE machine_id=? AND retired_at IS NULL`, machine).Scan(&osname); e != nil {
		return v, e
	}
	if !linuxOS(osname) {
		return v, errors.New("Hub sign-in requires a Linux agent")
	}
	if unread, e := signinVersionUnread(tx, machine, cli); e != nil {
		return v, e
	} else if unread {
		return v, ErrSigninVersionUnread
	}
	// Expiry is audited in the same transaction, including when a new session replaces it.
	if e = s.expireSigninsTx(tx, v.CreatedAt); e != nil {
		return v, e
	}
	_, e = tx.Exec(`INSERT INTO signin_sessions(id,machine_id,cli,slot,state,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`, v.ID, machine, cli, slot, v.State, fmtTime(v.CreatedAt), fmtTime(v.ExpiresAt))
	if e != nil {
		return v, errors.New("a sign-in is already active for this account")
	}
	a.At = v.CreatedAt
	a.Action = AuditSigninStart
	a.MachineID = machine
	a.Subject = v.ID
	a.Detail = cli + " slot " + strconv.Itoa(slot)
	a.OK = true
	if e = s.recordAuditTx(tx, a); e != nil {
		return v, e
	}
	return v, tx.Commit()
}
func (s *Store) expireSigninsTx(tx dbTx, now time.Time) error {
	rows, e := tx.Query(`SELECT id,machine_id FROM signin_sessions WHERE state IN ('pending','started','waiting_for_code','submitted') AND expires_at<=?`, fmtTime(now))
	if e != nil {
		return e
	}
	var ids [][2]string
	for rows.Next() {
		var id, m string
		if e = rows.Scan(&id, &m); e != nil {
			rows.Close()
			return e
		}
		ids = append(ids, [2]string{id, m})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, v := range ids {
		if _, e = tx.Exec(`UPDATE signin_sessions SET state='expired',reason='Sign-in timed out' WHERE id=?`, v[0]); e != nil {
			return e
		}
		if e = s.recordAuditTx(tx, AuditEntry{At: now, Action: AuditSigninResult, MachineID: v[1], Subject: v[0], Detail: "expired", OK: false}); e != nil {
			return e
		}
	}
	return nil
}
func (s *Store) ExpireSignins() error {
	tx, e := s.beginWrite(context.Background(), "signin_expiry")
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = s.expireSigninsTx(tx, s.now()); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	s.signins.Lock()
	defer s.signins.Unlock()
	list, _ := s.SigninSessions()
	active := map[string]bool{}
	for _, v := range list {
		if activeSignin(v.State) {
			active[v.ID] = true
		}
	}
	for id := range s.signins.codes {
		if !active[id] {
			delete(s.signins.codes, id)
		}
	}
	for id := range s.signins.updates {
		if !active[id] {
			delete(s.signins.updates, id)
		}
	}
	return nil
}
func (s *Store) SigninAction(ctx context.Context, id, op, code string, a AuditEntry) error {
	s.signins.Lock()
	defer s.signins.Unlock()
	tx, e := s.beginWrite(ctx, "signin_action")
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var state, machine string
	var expiry string
	if e = tx.QueryRow(`SELECT state,machine_id,expires_at FROM signin_sessions WHERE id=?`, id).Scan(&state, &machine, &expiry); e != nil {
		return e
	}
	if e = executionAllowedTx(tx, machine); e != nil {
		return e
	}
	until, _ := time.Parse(time.RFC3339Nano, expiry)
	if !activeSignin(state) || !until.After(s.now()) {
		return errors.New("sign-in has ended")
	}
	next := "cancelled"
	action := AuditSigninCancel
	if op == "code" {
		if state != "waiting_for_code" || !signin.ValidPastedCode(code) {
			return errors.New("invalid sign-in code")
		}
		next = "submitted"
		action = AuditSigninCodeSubmitted
	} else if op != "cancel" {
		return errors.New("invalid sign-in action")
	}
	if _, e = tx.Exec(`UPDATE signin_sessions SET state=? WHERE id=?`, next, id); e != nil {
		return e
	}
	a.At = s.now()
	a.Action = action
	a.MachineID = machine
	a.Subject = id
	a.Detail = next
	a.Reason = ""
	a.OK = true
	if e = s.recordAuditTx(tx, a); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	if op == "code" {
		if s.signins.codes == nil {
			s.signins.codes = map[string]string{}
		}
		s.signins.codes[id] = code
	} else {
		delete(s.signins.codes, id)
		delete(s.signins.updates, id)
	}
	return nil
}

// SigninCommands claims pending work and consumes pasted codes exactly once.
// No code appears in SQL, audit, disk queues, or retry payloads.
func (s *Store) SigninCommands(machine string) []model.SigninCommand {
	if s.MachineExecutionAllowed(machine) != nil {
		return nil
	}
	_ = s.ExpireSignins()
	s.signins.Lock()
	defer s.signins.Unlock()
	list, e := s.SigninSessions()
	if e != nil {
		return nil
	}
	out := []model.SigninCommand{}
	for _, v := range list {
		if v.MachineID != machine {
			continue
		}
		op := ""
		code := ""
		switch v.State {
		case "pending":
			op = "start"
		case "submitted":
			code = s.signins.codes[v.ID]
			if code != "" {
				op = "code"
				delete(s.signins.codes, v.ID)
			}
		case "cancelled", "expired":
			op = "cancel"
		}
		if op == "" {
			continue
		}
		if op == "start" {
			res, e := s.execWrite(context.Background(), "signin_claim", `UPDATE signin_sessions SET state='started' WHERE id=? AND state='pending'`, v.ID)
			if e != nil {
				continue
			}
			n, _ := res.RowsAffected()
			if n != 1 {
				continue
			}
		}
		out = append(out, model.SigninCommand{ID: v.ID, CLI: v.CLI, Slot: v.Slot, Operation: op, ExpiresAt: v.ExpiresAt, Code: code})
	}
	return out
}
func (s *Store) DispatchSignins(machine string) {
	if s.MachineExecutionAllowed(machine) != nil {
		return
	}
	s.signins.Lock()
	send := s.signins.send
	s.signins.Unlock()
	if send == nil {
		return
	}
	// Check link availability before claiming any work; probe command has no side effects.
	if send(machine, model.SigninCommand{Operation: "probe"}) != nil {
		return
	}
	for _, c := range s.SigninCommands(machine) {
		if send(machine, c) != nil {
			_ = s.UpdateSignin(machine, model.SigninUpdate{ID: c.ID, State: "failed", Reason: "delivery_failed"})
		}
	}
}
func (s *Store) SigninDisplay(id string) model.SigninUpdate {
	s.signins.Lock()
	defer s.signins.Unlock()
	return s.signins.updates[id]
}
func (s *Store) UpdateSignin(machine string, u model.SigninUpdate) error {
	s.signins.Lock()
	defer s.signins.Unlock()
	tx, e := s.beginWrite(context.Background(), "signin_update")
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var state, cli, expiry string
	if e = tx.QueryRow(`SELECT state,cli,expires_at FROM signin_sessions WHERE id=? AND machine_id=?`, u.ID, machine).Scan(&state, &cli, &expiry); e != nil {
		return e
	}
	if e = executionAllowedTx(tx, machine); e != nil {
		return e
	}
	until, _ := time.Parse(time.RFC3339Nano, expiry)
	if !activeSignin(state) || !until.After(s.now()) {
		return errors.New("sign-in has ended")
	}
	// Ignore arbitrary agent reasons. Closed vocabulary prevents secret-bearing diagnostics.
	reasons := map[string]string{"success": "Sign-in completed", "exit_failed": SigninExitFailedReason, "timeout": "Sign-in timed out", "cancelled": "Sign-in cancelled", "delivery_failed": "Agent connection interrupted", "limit": "Four sign-ins are already running", "start_failed": "The CLI could not be started", "browser_required": "Finish in a browser on that machine is required", "logged_out": "You are not logged into Antigravity", "not_configured": "The CLI exited but no saved sign-in was found"}
	reason := reasons[u.Reason]
	if u.State != "waiting_for_code" && u.State != "started" && u.State != "done" && u.State != "failed" {
		return errors.New("invalid sign-in result")
	}
	if state == "pending" {
		return errors.New("sign-in has not started")
	}
	if (state == "waiting_for_code" && u.State == "started") || (state == "submitted" && (u.State == "waiting_for_code" || u.State == "started")) {
		return nil
	}
	// Only a CLI exit that failed the sign-in carries a status, 1 to 255.
	var exit sql.NullInt64
	if u.State == "failed" && u.Reason == "exit_failed" && u.ExitStatus != nil && *u.ExitStatus >= 1 && *u.ExitStatus <= 255 {
		exit = sql.NullInt64{Int64: int64(*u.ExitStatus), Valid: true}
	} else {
		u.ExitStatus = nil
	}
	if _, e = tx.Exec(`UPDATE signin_sessions SET state=?,reason=?,exit_status=? WHERE id=?`, u.State, reason, exit, u.ID); e != nil {
		return e
	}
	if u.State == "done" || u.State == "failed" {
		if e = s.recordAuditTx(tx, AuditEntry{At: s.now(), Action: AuditSigninResult, MachineID: machine, Subject: u.ID, Detail: u.State, OK: u.State == "done"}); e != nil {
			return e
		}
		delete(s.signins.codes, u.ID)
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	if s.signins.updates == nil {
		s.signins.updates = map[string]model.SigninUpdate{}
	}
	// URL/code validation is shared with the agent, repeated at this trust boundary.
	u.Reason = reason
	u.Health = nil
	if !ValidSigninURL(cli, u.URL) {
		u.URL = ""
	}
	if !ValidDeviceCode(cli, u.DeviceCode) {
		u.DeviceCode = ""
	}
	if u.State == "done" || u.State == "failed" {
		u.URL = ""
		u.DeviceCode = ""
	}
	s.signins.updates[u.ID] = u
	return nil
}

type SigninHost struct {
	MachineID   string `json:"machine_id"`
	DisplayName string `json:"display_name"`
	MonitorOnly bool   `json:"monitor_only,omitempty"`
	// VersionUnread is true when the latest probe found this CLI on the
	// machine but could not read its version; the Hub then starts no sign-in.
	VersionUnread bool `json:"version_unread,omitempty"`
	// NeedsSignin is true when someone needs to sign in to this account on
	// this machine (see signinNeeded).
	NeedsSignin bool `json:"needs_signin,omitempty"`
	// AuthHealth.NotInstalled is also set when the latest probe did not find
	// this CLI on the machine and its account is not signed in.
	model.AuthHealth
}
type SigninGroup struct {
	CLI     string       `json:"cli"`
	Account string       `json:"account,omitempty"`
	Slot    int          `json:"slot,omitempty"`
	Hosts   []SigninHost `json:"hosts"`
	// Needs counts the machines in Hosts that need a sign-in.
	Needs int `json:"needs"`

	// SavedSigninIssue groups absent CLIs whose saved sign-in needs attention on the device.
	SavedSigninIssue model.CredStatus `json:"saved_signin_issue,omitempty"`
}

// signinTextMaxBytes bounds the sign-in text a device reported for display.
const signinTextMaxBytes = 256

func (s *Store) Signins() ([]SigninGroup, error) {
	now := s.Now()
	// The agy executable and its primary credential have different subjects.
	rows, e := s.rdb.Query(`
SELECT o.machine_id, m.display_name, m.execution_policy<>'managed', o.payload,
       COALESCE(json_extract(t.payload,'$.support'),''), COALESCE(json_extract(t.payload,'$.present'),0),
       t.subject IS NOT NULL, COALESCE(c.payload,'')
  FROM observed_latest o JOIN machine_registry m ON m.machine_id=o.machine_id
  LEFT JOIN observed_latest t ON t.machine_id=o.machine_id AND t.kind=?
       AND t.subject=json_extract(o.payload,'$.cli') AND json_valid(t.payload)
  LEFT JOIN observed_latest c ON c.machine_id=o.machine_id AND c.kind=?
       AND c.subject=CASE json_extract(o.payload,'$.cli') WHEN 'agy' THEN 'gemini' ELSE json_extract(o.payload,'$.cli') END
       AND json_extract(o.payload,'$.slot')=1
 WHERE o.kind='auth_health' AND m.retired_at IS NULL AND json_valid(o.payload)
 ORDER BY m.display_name`, KindCLITool, KindCredential)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	type groupKey struct {
		cli, account string
		slot         int
		issue        model.CredStatus
	}
	groups := map[groupKey]*SigninGroup{}
	for rows.Next() {
		var h SigninHost
		var payload, support, credential string
		var present, observed bool
		if e = rows.Scan(&h.MachineID, &h.DisplayName, &h.MonitorOnly, &payload, &support, &present, &observed, &credential); e != nil {
			return nil, e
		}
		if json.Unmarshal([]byte(payload), &h.AuthHealth) != nil {
			continue
		}
		// The device wrote these; pages and the daily report show them as text.
		h.CLI, _, _ = boundedtext.Scrub(h.CLI, signinTextMaxBytes)
		h.Account, _, _ = boundedtext.Scrub(h.Account, signinTextMaxBytes)
		h.Reason, _, _ = boundedtext.Scrub(h.Reason, signinTextMaxBytes)
		key := groupKey{cli: h.CLI, account: strings.ToLower(h.Account)}
		if h.Account == "" {
			key.slot = h.Slot
		}
		issue, renews := signinCredential(credential, now, present)
		if signinProbeTool(h.CLI) != "" && observed {
			h.VersionUnread = support == string(model.SupportUnsupported)
			if !present {
				h.NotInstalled = true
				key.issue = issue
			}
		}
		h.NotInstalled = h.NotInstalled && (h.Status != "ok" || key.issue != "")
		h.NeedsSignin = signinNeeded(h.AuthHealth, issue, renews)
		g := groups[key]
		if g == nil {
			g = &SigninGroup{CLI: h.CLI, Account: h.Account, Slot: h.Slot, SavedSigninIssue: key.issue}
			groups[key] = g
		}
		g.Hosts = append(g.Hosts, h)
	}
	out := []SigninGroup{}
	for _, g := range groups {
		g.Needs = len(NeedingSignin(*g))
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CLI != out[j].CLI {
			return out[i].CLI < out[j].CLI
		}
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		if out[i].Slot != out[j].Slot {
			return out[i].Slot < out[j].Slot
		}
		return out[i].SavedSigninIssue < out[j].SavedSigninIssue
	})
	return out, rows.Err()
}

// RecordSigninHealth records the same metadata-only facts as an observation.
func (s *Store) RecordSigninHealth(machine string, health []model.AuthHealth, now time.Time) error {
	tx, e := s.beginWrite(context.Background(), "signin_health")
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = s.signinNotificationFacts(tx, machine, health, now); e != nil {
		return e
	}
	for _, h := range health {
		if !SigninSupported(h.CLI, h.Slot) && h.CLI != "hermes-openai-codex" {
			continue
		}
		if len(h.Account) > 254 || len(h.Reason) > 256 {
			continue
		}
		switch h.Status {
		case "ok", "expiring", "logged_out", "failing", "unknown":
		default:
			continue
		}
		b, e := json.Marshal(h)
		if e != nil {
			return e
		}
		_, e = tx.Exec(`INSERT INTO observed_state(observation_id,machine_id,measured_at,received_at,kind,subject,payload,source) VALUES(?,?,?,?,?,?,?,?)`, uuid.NewString(), machine, fmtTime(now), fmtTime(now), "auth_health", h.CLI+"/"+strconv.Itoa(h.Slot), string(b), SourceAgentMeasurement)
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}
