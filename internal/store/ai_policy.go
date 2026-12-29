package store

import (
	"crypto/ed25519"
	"database/sql"
	"errors"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

type AISigningState struct {
	State     string `json:"state"`
	KeyID     string `json:"key_id,omitempty"`
	PublicKey string `json:"public_key,omitempty"`
}

type aiPolicySigner struct {
	key     ed25519.PrivateKey
	signing AISigningState
}

// ConfigureAIPolicySigner runs once before serving. A nil key disables issuance.
func (s *Store) ConfigureAIPolicySigner(key ed25519.PrivateKey) {
	if key == nil {
		s.aiSigner = nil
		return
	}
	pub := key.Public().(ed25519.PublicKey)
	s.aiSigner = &aiPolicySigner{key: append(ed25519.PrivateKey(nil), key...), signing: AISigningState{
		State: "configured", KeyID: aipolicy.KeyID(pub), PublicKey: aipolicy.FormatPublicKey(pub),
	}}
}

type EffectiveAIRole struct {
	Role               string `json:"role"`
	Revision           int64  `json:"revision"`
	Digest             string `json:"digest"`
	Source             string `json:"source"`
	ScopeID            string `json:"scope_id"`
	AssignmentRevision int64  `json:"assignment_revision"`
}

type AIPolicyIssue struct {
	Revision   int64  `json:"issue_revision"`
	IssuedAt   string `json:"issued_at"`
	ExpiresAt  string `json:"expires_at"`
	Execution  string `json:"execution"`
	Digest     string `json:"envelope_digest"`
	RoleDigest string `json:"-"`
}

type AIReceipt struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type AIHelperReport struct {
	State      string `json:"state"`
	Version    string `json:"version,omitempty"`
	Error      string `json:"error,omitempty"`
	ObservedAt string `json:"observed_at,omitempty"`
}

type AIFileReport struct {
	FileID           string   `json:"file_id"`
	Result           string   `json:"result,omitempty"`
	Authority        string   `json:"authority,omitempty"`
	PathState        string   `json:"path_state,omitempty"`
	Content          string   `json:"content,omitempty"`
	Drift            []string `json:"drift,omitempty"`
	Secret           string   `json:"secret,omitempty"`
	SecretCategories []string `json:"secret_categories,omitempty"`
}

type AIMachineReport struct {
	MachineID   string          `json:"machine_id"`
	DisplayName string          `json:"display_name"`
	Effective   EffectiveAIRole `json:"effective"`
	Delivered   AIReceipt       `json:"delivered"`
	Applied     AIReceipt       `json:"applied"`
	Checked     AIReceipt       `json:"checked"`
	InEffect    bool            `json:"in_effect"`
	Helper      AIHelperReport  `json:"helper"`
	Files       []AIFileReport  `json:"files,omitempty"`
	Latest      *AIPolicyIssue  `json:"latest_issue,omitempty"`
}

type AIPolicyReport struct {
	Machines []AIMachineReport `json:"machines"`
}

type aiMachine struct {
	id, name, channel, execution string
	retired, capable             bool
	machineRule, channelRule     AIRoleAssignment
	report                       model.AIPolicyReport
	latest                       AIPolicyIssue

	apply                                    *model.AIPolicyApply
	check                                    *model.AIFileCheck
	applyAt, applySince, checkAt, checkSince string
}

// Load both scopes in the same snapshot as the last receipt and issue.
// Bulk previews and reports use the same query as a single check-in.
const aiMachineQuery = `SELECT m.machine_id,m.display_name,ifnull(m.channel,''),m.execution_policy,
 m.retired_at IS NOT NULL,ifnull(s.capability,0),
 ifnull(a.mode,''),ifnull(a.role,''),ifnull(a.role_revision,0),ifnull(ar.digest,''),ifnull(a.assignment_revision,0),
 ifnull(c.mode,''),ifnull(c.role,''),ifnull(c.role_revision,0),ifnull(cr.digest,''),ifnull(c.assignment_revision,0),
 ifnull(s.reported_digest,''),ifnull(s.reported_state,''),ifnull(s.reported_error,''),ifnull(s.reported_rejected_digest,''),
 ifnull(s.apply_json,''),ifnull(s.apply_received_at,''),ifnull(s.apply_since,''),
 ifnull(s.check_json,''),ifnull(s.check_received_at,''),ifnull(s.check_since,''),
 ifnull(i.issue_revision,0),ifnull(i.issued_at,''),ifnull(i.expires_at,''),ifnull(i.execution,''),ifnull(i.envelope_digest,''),ifnull(i.role_digest,'')
 FROM machine_registry m
 LEFT JOIN ai_policy_machine_state s ON s.machine_id=m.machine_id
 LEFT JOIN ai_role_assignments a ON a.scope_type='machine' AND a.scope_id=m.machine_id AND a.superseded_at IS NULL
 LEFT JOIN ai_roles ar ON ar.role=a.role AND ar.revision=a.role_revision
 LEFT JOIN ai_role_assignments c ON c.scope_type='channel' AND c.scope_id=m.channel AND c.superseded_at IS NULL
 LEFT JOIN ai_roles cr ON cr.role=c.role AND cr.revision=c.role_revision
 LEFT JOIN ai_policy_issues i ON i.machine_id=m.machine_id AND i.issue_revision=(
  SELECT max(issue_revision) FROM ai_policy_issues WHERE machine_id=m.machine_id)
 WHERE `

func (m *aiMachine) scan(row interface{ Scan(...any) error }) error {
	a, c, r, l := &m.machineRule, &m.channelRule, &m.report, &m.latest
	var applyJSON, checkJSON string
	err := row.Scan(&m.id, &m.name, &m.channel, &m.execution, &m.retired, &m.capable,
		&a.Mode, &a.Role, &a.RoleRevision, &a.RoleDigest, &a.AssignmentRevision,
		&c.Mode, &c.Role, &c.RoleRevision, &c.RoleDigest, &c.AssignmentRevision,
		&r.Digest, &r.State, &r.Error, &r.RejectedDigest,
		&applyJSON, &m.applyAt, &m.applySince, &checkJSON, &m.checkAt, &m.checkSince,
		&l.Revision, &l.IssuedAt, &l.ExpiresAt, &l.Execution, &l.Digest, &l.RoleDigest)
	if err != nil {
		return err
	}
	a.ScopeType, a.ScopeID = "machine", m.id
	c.ScopeType, c.ScopeID = "channel", m.channel
	m.apply, m.check = nil, nil
	var apply model.AIPolicyApply
	if applyJSON != "" && aipolicy.DecodeStrict([]byte(applyJSON), &apply) == nil && apply.Valid() {
		m.apply = &apply
	}
	var check model.AIFileCheck
	if checkJSON != "" && aipolicy.DecodeStrict([]byte(checkJSON), &check) == nil && check.Valid() {
		m.check = &check
	}
	return nil
}

func (m aiMachine) effectiveRole() EffectiveAIRole {
	a := m.machineRule
	if a.Mode != "role" && a.Mode != "none" {
		a = m.channelRule
	}
	if a.Mode == "" {
		return EffectiveAIRole{Source: "none"}
	}
	return EffectiveAIRole{Role: a.Role, Revision: a.RoleRevision, Digest: a.RoleDigest, Source: a.ScopeType,
		ScopeID: a.ScopeID, AssignmentRevision: a.AssignmentRevision}
}

// A revocation is done when the agent holds it and the helper either is
// not installed or reports it applied.
func (m aiMachine) revocationDone(accepted string) bool {
	l, a := m.latest, m.apply
	if l.Revision <= 0 || l.RoleDigest != "" || accepted != l.Digest || a == nil {
		return false
	}
	s := a.Status
	return a.Helper == model.AIHelperNotInstalled ||
		(s != nil && s.IssueRevision == l.Revision && s.EnvelopeDigest == l.Digest && s.State == "applied")
}

// The latest issue is outdated when the role or execution mode changed after
// it. The next check-in replaces it.
func (m aiMachine) outdated(e EffectiveAIRole) bool {
	l := m.latest
	return l.Revision > 0 && (l.RoleDigest != e.Digest || l.Execution != m.execution)
}

type aiReceipts struct {
	Delivered, Applied, Checked AIReceipt
	InEffect                    bool
	Helper                      AIHelperReport
	Files                       []AIFileReport
}

func (m aiMachine) receipts(e EffectiveAIRole) aiReceipts {
	l, r, a, c := m.latest, m.report, m.apply, m.check
	outdated := m.outdated(e)
	var out aiReceipts
	var s *model.AIHelperStatus
	if a == nil {
		out.Helper.State = "unreported"
	} else {
		s = a.Status
		out.Helper.ObservedAt = m.applyAt
		switch {
		case a.Helper == model.AIHelperNotInstalled || a.Helper == model.AIHelperConfigUnusable:
			out.Helper.State = a.Helper
		case s == nil:
			out.Helper.State = "status_unavailable"
		default:
			out.Helper.State, out.Helper.Version, out.Helper.Error = s.State, s.HelperVersion, s.Error
		}
	}

	out.Delivered.State = "pending"
	switch {
	case !m.capable && e.Role != "":
		out.Delivered.State = "agent_update_required"
	case l.Revision == 0:
		if e.Role == "" {
			out.Delivered.State = "none"
		} else if m.execution == aipolicy.ExecutionMonitorOnly {
			out.Delivered.State = "monitor_only"
		}
	case outdated:
		out.Delivered.State = "pending"
	case r.State == model.AIPolicyStateRejected && r.RejectedDigest == l.Digest:
		out.Delivered = AIReceipt{State: "rejected", Error: r.Error}
	case r.Digest == l.Digest:
		switch {
		case m.revocationDone(r.Digest):
			out.Delivered.State = "none"
		case l.RoleDigest != "" && l.Execution == aipolicy.ExecutionMonitorOnly:
			out.Delivered.State = "monitor_only"
		default:
			out.Delivered.State = "delivered"
		}
	}
	if out.Delivered.State == "none" {
		out.Applied.State, out.Checked.State = "none", "none"
		return out
	}

	switch {
	case l.Revision == 0 || outdated:
		out.Applied.State = "pending"
	case l.Execution == aipolicy.ExecutionMonitorOnly:
		out.Applied.State = "monitor_only"
	case a == nil:
		out.Applied.State = "pending"
	case a.Helper == model.AIHelperNotInstalled:
		out.Applied.State = "helper_not_installed"
	case a.Helper == model.AIHelperConfigUnusable:
		out.Applied = AIReceipt{State: "rejected", Error: "config_invalid"}
	case s == nil:
		if a.StatusState == "absent" {
			out.Applied.State = "pending"
		} else {
			out.Applied = AIReceipt{State: "problem", Error: "status_unreadable"}
		}
	case s.State == "disabled":
		out.Applied.State = "disabled"
	case s.State == "rejected":
		out.Applied = AIReceipt{State: "rejected", Error: s.Error}
	case s.State == "expired":
		out.Applied.State = "expired"
	case s.EnvelopeDigest != l.Digest:
		out.Applied.State = "pending"
	case s.State == "applied":
		out.Applied.State = "applied"
	case s.State == "partial":
		out.Applied = AIReceipt{State: "problem", Error: "partial"}
	default:
		out.Applied.State = "pending"
	}

	currentCheck := l.Revision > 0 && !outdated && l.RoleDigest != "" && c != nil && c.EnvelopeDigest == l.Digest
	switch {
	case l.Revision == 0 || outdated:
		out.Checked.State = "pending"
	case l.RoleDigest == "":
		out.Checked.State = "none"
	case !currentCheck || out.Applied.State == "pending":
		out.Checked.State = "pending"
	default:
		out.Checked.State = "matches"
		for _, file := range c.Files {
			if file.FileID != "codex/requirements" && file.Content != "matches" {
				out.Checked.State = "problem"
				break
			}
		}
	}
	out.InEffect = out.Delivered.State == "delivered" && out.Applied.State == "applied" && out.Checked.State == "matches"

	out.Files = make([]AIFileReport, len(model.AIFileIDs))
	for i, id := range model.AIFileIDs {
		file := &out.Files[i]
		file.FileID = id
		if l.Revision > 0 && !outdated && s != nil && s.EnvelopeDigest == l.Digest {
			for _, result := range s.Files {
				if result.FileID == id {
					file.Result, file.Authority = result.Result, result.Authority
					break
				}
			}
		}
		if currentCheck {
			// Valid file checks include every file in policy order.
			f := c.Files[i]
			file.PathState, file.Content = f.PathState, f.Content
			if f.Drift != nil {
				file.Drift = f.Drift.Categories
			}
			file.Secret, file.SecretCategories = f.Secret.Status, f.Secret.Categories
		}
	}
	return out
}

func (s *Store) AIPolicyReport(machine string) (AIPolicyReport, error) {
	result := AIPolicyReport{Machines: []AIMachineReport{}}
	rows, err := s.rdb.Query(aiMachineQuery+`m.retired_at IS NULL AND (?='' OR m.machine_id=?) ORDER BY m.machine_id`, machine, machine)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var m aiMachine
		if err := m.scan(rows); err != nil {
			return result, err
		}
		e := m.effectiveRole()
		r := m.receipts(e)
		item := AIMachineReport{MachineID: m.id, DisplayName: m.name, Effective: e,
			Delivered: r.Delivered, Applied: r.Applied, Checked: r.Checked, InEffect: r.InEffect, Helper: r.Helper}
		if machine != "" {
			item.Files = r.Files
			if m.latest.Revision > 0 {
				item.Latest = &m.latest
			}
		}
		result.Machines = append(result.Machines, item)
	}
	return result, rows.Err()
}

// Revision zero denotes an absent issue. The Hub never advances the clock
// synthetically, including when recovering an envelope missing after a restore.
func needsAIIssue(e EffectiveAIRole, execution string, latest AIPolicyIssue, accepted, rejected string, known, revocationDone bool, now time.Time) bool {
	if now.UnixMilli() <= latest.Revision {
		return false
	}
	if accepted != "" && !known && (latest.Revision == 0 || latest.Digest != rejected) {
		return true
	}
	if latest.Revision == 0 {
		return e.Role != "" && execution == aipolicy.ExecutionManaged
	}
	return latest.RoleDigest != e.Digest || latest.Execution != execution ||
		(now.Sub(parseTime(latest.IssuedAt)) >= 24*time.Hour && !revocationDone)
}

func (s *Store) recordAIPolicy(tx dbTx, id string, c model.Checkin, now time.Time) (*model.AIPolicyDelivery, error) {
	var report model.AIPolicyReport
	var err error
	if c.AIPolicy != nil && c.AIPolicy.Valid() {
		report = *c.AIPolicy
		_, err = tx.Exec(`INSERT INTO ai_policy_machine_state
   (machine_id,capability,reported_digest,reported_state,reported_error,reported_rejected_digest,reported_at)
   VALUES(?,?,?,?,?,?,?) ON CONFLICT(machine_id) DO UPDATE SET capability=excluded.capability,
   reported_digest=excluded.reported_digest,reported_state=excluded.reported_state,reported_error=excluded.reported_error,
   reported_rejected_digest=excluded.reported_rejected_digest,reported_at=excluded.reported_at`,
			id, c.AIPolicyV1, report.Digest, report.State, report.Error, report.RejectedDigest, fmtTime(now))
	} else {
		_, err = tx.Exec(`INSERT INTO ai_policy_machine_state(machine_id,capability) VALUES(?,?)
   ON CONFLICT(machine_id) DO UPDATE SET capability=excluded.capability`, id, c.AIPolicyV1)
	}
	if err != nil || s.aiSigner == nil {
		return nil, err
	}
	var m aiMachine
	if err := m.scan(tx.QueryRow(aiMachineQuery+"m.machine_id=?", id)); err != nil {
		return nil, err
	}
	if !m.retired && c.AIPolicyV1 {
		known := report.Digest == m.latest.Digest
		if report.Digest != "" && !known {
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM ai_policy_issues WHERE machine_id=? AND envelope_digest=?)`, id, report.Digest).Scan(&known); err != nil {
				return nil, err
			}
		}
		e := m.effectiveRole()
		if needsAIIssue(e, m.execution, m.latest, report.Digest, report.RejectedDigest, known, m.revocationDone(report.Digest), now) {
			m.latest, err = s.aiSigner.issue(tx, id, e, m.execution, now)
			if err != nil {
				return nil, err
			}
		}
	}
	l := m.latest
	if l.Revision == 0 || l.Digest == report.Digest || l.Digest == report.RejectedDigest {
		return nil, nil
	}
	bundle, err := aiIssueBundle(tx, id, l)
	if err != nil {
		return nil, err
	}
	return &model.AIPolicyDelivery{Digest: l.Digest, PublicKey: s.aiSigner.signing.PublicKey, Bundle: bundle}, nil
}

func aiIssueBundle(tx rowQueryer, id string, l AIPolicyIssue) ([]byte, error) {
	var signed aipolicy.Signed
	var body sql.NullString
	err := tx.QueryRow(`SELECT i.payload,i.signature,r.body FROM ai_policy_issues i
  LEFT JOIN ai_roles r ON r.role=i.role AND r.revision=i.role_revision
  WHERE i.machine_id=? AND i.issue_revision=?`, id, l.Revision).Scan(&signed.Payload, &signed.Signature, &body)
	if err != nil {
		return nil, err
	}
	if !body.Valid && l.RoleDigest != "" {
		return nil, errors.New("missing issued role revision")
	}
	return aipolicy.MarshalBundle(signed, []byte(body.String))
}

func (signer *aiPolicySigner) issue(tx dbTx, id string, e EffectiveAIRole, execution string, now time.Time) (AIPolicyIssue, error) {
	env := aipolicy.Envelope{Schema: aipolicy.EnvelopeSchema, KeyID: signer.signing.KeyID, MachineID: id,
		IssueRevision: now.UnixMilli(), Execution: execution, RoleRevision: e.Revision, RoleDigest: e.Digest,
		ScopeID: e.ScopeID, AssignmentRevision: e.AssignmentRevision,
		IssuedAt: aipolicy.FormatTime(now), ExpiresAt: aipolicy.FormatTime(now.Add(7 * 24 * time.Hour))}
	if e.Source != "none" {
		env.Scope = e.Source
	}
	if e.Role != "" {
		env.Role = &e.Role
	}
	_, signed, digest, err := aipolicy.IssueEnvelope(signer.key, env)
	if err != nil {
		return AIPolicyIssue{}, err
	}
	_, err = tx.Exec(`INSERT INTO ai_policy_issues(machine_id,issue_revision,payload,signature,envelope_digest,
  execution,role,role_revision,role_digest,scope_type,scope_id,assignment_revision,issued_at,expires_at)
  VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, env.IssueRevision, signed.Payload, signed.Signature, digest, execution,
		env.Role, e.Revision, e.Digest, env.Scope, e.ScopeID, e.AssignmentRevision, env.IssuedAt, env.ExpiresAt)
	return AIPolicyIssue{Revision: env.IssueRevision, IssuedAt: env.IssuedAt, ExpiresAt: env.ExpiresAt, Execution: execution, Digest: digest, RoleDigest: e.Digest}, err
}
