package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

type AIRoleRequest struct {
	Draft            json.RawMessage `json:"draft"`
	ExpectedRevision *int64          `json:"expected_revision,omitempty"`
	PreviewDigest    string          `json:"preview_digest,omitempty"`
}

type AIAssignmentRequest struct {
	ScopeType                  string `json:"scope_type"`
	ScopeID                    string `json:"scope_id"`
	Mode                       string `json:"mode"`
	Role                       string `json:"role,omitempty"`
	RoleRevision               int64  `json:"role_revision,omitempty"`
	ExpectedAssignmentRevision *int64 `json:"expected_assignment_revision,omitempty"`
	PreviewDigest              string `json:"preview_digest,omitempty"`
}

type AIRoleTarget struct {
	FileID     aipolicy.FileID `json:"file_id"`
	Mode       aipolicy.Mode   `json:"mode"`
	Linux      string          `json:"linux"`
	Darwin     string          `json:"darwin"`
	Windows    string          `json:"windows"`
	Deliver    bool            `json:"deliver"`
	EnforcedBy string          `json:"enforced_by"`
	VerifiedBy string          `json:"verified_by"`
}

func aiTargets() []AIRoleTarget {
	var targets []AIRoleTarget
	for _, t := range aipolicy.Targets() {
		enforced := "none"
		switch t.ID {
		case aipolicy.FileClaudeSettings:
			enforced = "claude_code"
		case aipolicy.FileCodexRequirements:
			enforced = "codex_if_admin_configured"
		}
		targets = append(targets, AIRoleTarget{FileID: t.ID, Mode: t.Mode, Linux: t.DisplayPath("linux"),
			Darwin: t.DisplayPath("darwin"), Windows: t.DisplayPath("windows"), Deliver: t.Writable(),
			EnforcedBy: enforced, VerifiedBy: "content_check"})
	}
	return targets
}

type AIRolePreview struct {
	Document         aipolicy.Role     `json:"document"`
	Digest           string            `json:"digest"`
	CurrentRevision  int64             `json:"current_revision"`
	Revision         int64             `json:"revision"`
	Unchanged        bool              `json:"unchanged"`
	Diff             aipolicy.RoleDiff `json:"diff"`
	Targets          []AIRoleTarget    `json:"targets"`
	OlderAssignments int               `json:"older_assignments"`
	PreviewDigest    string            `json:"preview_digest"`
}

type AIRoleAssignment struct {
	ScopeType          string `json:"scope_type"`
	ScopeID            string `json:"scope_id"`
	Mode               string `json:"mode"`
	Role               string `json:"role,omitempty"`
	RoleRevision       int64  `json:"role_revision,omitempty"`
	RoleDigest         string `json:"role_digest,omitempty"`
	AssignmentRevision int64  `json:"assignment_revision"`
	CreatedBy          string `json:"created_by"`
	CreatedAt          string `json:"created_at"`
}

type AIChange struct {
	MachineID   string          `json:"machine_id"`
	DisplayName string          `json:"display_name"`
	Before      EffectiveAIRole `json:"before"`
	After       EffectiveAIRole `json:"after"`
	Eligibility string          `json:"eligibility"`
}

type AIAssignmentPreview struct {
	CurrentRevision    int64      `json:"current_assignment_revision"`
	AssignmentRevision int64      `json:"assignment_revision"`
	RoleDigest         string     `json:"role_digest"`
	Machines           []AIChange `json:"machines"`
	PreviewDigest      string     `json:"preview_digest"`
}

type AIRoleRevision struct {
	Revision  int64  `json:"revision"`
	Digest    string `json:"digest"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
}

type AIRoleSummary struct {
	Role string `json:"role"`
	AIRoleRevision
	AssignmentCount int `json:"assignment_count"`
}

type AIRoleList struct {
	Signing     AISigningState     `json:"signing"`
	Roles       []AIRoleSummary    `json:"roles"`
	Assignments []AIRoleAssignment `json:"assignments"`
}

type AIRoleDetail struct {
	Revisions []AIRoleRevision `json:"revisions"`
	Document  aipolicy.Role    `json:"document"`
	Targets   []AIRoleTarget   `json:"targets"`
}

func (s *Store) AIRoles() (AIRoleList, error) {
	out := AIRoleList{Signing: AISigningState{State: "not_configured"}, Roles: []AIRoleSummary{}, Assignments: []AIRoleAssignment{}}
	if s.aiSigner != nil {
		out.Signing = s.aiSigner.signing
	}
	tx, err := s.rdb.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT role,revision,digest,created_by,created_at,
  (SELECT count(*) FROM ai_role_assignments a WHERE a.role=r.role AND a.role_revision=r.revision AND superseded_at IS NULL)
  FROM ai_roles r WHERE revision=(SELECT max(revision) FROM ai_roles WHERE role=r.role) ORDER BY role`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r AIRoleSummary
		if err := rows.Scan(&r.Role, &r.Revision, &r.Digest, &r.CreatedBy, &r.CreatedAt, &r.AssignmentCount); err != nil {
			return out, err
		}
		out.Roles = append(out.Roles, r)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = tx.Query(`SELECT a.scope_type,a.scope_id,a.mode,ifnull(a.role,''),ifnull(a.role_revision,0),
  ifnull(r.digest,''),a.assignment_revision,a.created_by,a.created_at FROM ai_role_assignments a
  LEFT JOIN ai_roles r ON r.role=a.role AND r.revision=a.role_revision
  WHERE a.superseded_at IS NULL ORDER BY a.scope_type,a.scope_id`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var a AIRoleAssignment
		if err := rows.Scan(&a.ScopeType, &a.ScopeID, &a.Mode, &a.Role, &a.RoleRevision, &a.RoleDigest, &a.AssignmentRevision, &a.CreatedBy, &a.CreatedAt); err != nil {
			return out, err
		}
		out.Assignments = append(out.Assignments, a)
	}
	return out, rows.Err()
}

func aiRoleNotFound() error {
	return operatorError("role_not_found", "Select a published role revision.")
}

func (s *Store) AIRole(role string, revision int64) (AIRoleDetail, error) {
	out := AIRoleDetail{Targets: aiTargets()}
	rows, err := s.rdb.Query(`SELECT revision,digest,created_by,created_at,
  CASE WHEN revision=coalesce(nullif(?,0),(SELECT max(revision) FROM ai_roles WHERE role=?)) THEN body ELSE '' END
  FROM ai_roles WHERE role=? ORDER BY revision DESC`, revision, role, role)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var rev AIRoleRevision
		var body string
		if err := rows.Scan(&rev.Revision, &rev.Digest, &rev.CreatedBy, &rev.CreatedAt, &body); err != nil {
			return out, err
		}
		out.Revisions = append(out.Revisions, rev)
		if body != "" {
			out.Document, err = aipolicy.ParseCanonical([]byte(body))
			if err != nil {
				return out, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if out.Document.Revision == 0 {
		return out, aiRoleNotFound()
	}
	return out, nil
}

func invalidAIRole(path string) error {
	if path == "" {
		path = "draft"
	}
	return operatorError("role_invalid", "Check "+path+".")
}

func aiRoleError(err error) error {
	var problem *aipolicy.Error
	if errors.As(err, &problem) {
		return invalidAIRole(problem.Path)
	}
	return invalidAIRole("")
}

func aiExpected(expected *int64, current int64, apply bool) error {
	if expected == nil && apply {
		return operatorError("missing_expected_revision", "Supply the revision from the preview.")
	}
	if expected != nil && *expected != current {
		return operatorError("revision_conflict", "The current revision changed. Preview again.")
	}
	return nil
}

func aiRolePlan(q rowQueryer, req AIRoleRequest, apply bool) (AIRolePreview, error) {
	var out AIRolePreview
	draft, err := aipolicy.DecodeDraft(req.Draft)
	if err != nil {
		return out, aiRoleError(err)
	}
	var old aipolicy.Role
	var body string
	err = q.QueryRow(`SELECT body FROM ai_roles WHERE role=? ORDER BY revision DESC LIMIT 1`, draft.Role).Scan(&body)
	if err == nil {
		old, err = aipolicy.ParseCanonical([]byte(body))
		if err != nil {
			return out, err
		}
		out.Unchanged = aipolicy.SameContent(old, draft)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if err := aiExpected(req.ExpectedRevision, old.Revision, apply); err != nil {
		return out, err
	}
	out.CurrentRevision = old.Revision
	draft.Revision = old.Revision + 1
	if out.Unchanged {
		draft.Revision = old.Revision
	}
	canonical, err := aipolicy.Canonical(draft)
	if err != nil {
		return out, aiRoleError(err)
	}
	out.Revision, out.Document, out.Digest = draft.Revision, draft, aipolicy.Digest(canonical)
	out.PreviewDigest = digestOf(fmt.Sprintf("ai-role:v1:%s:%d:%s", draft.Role, old.Revision, out.Digest))
	if apply {
		if req.PreviewDigest != out.PreviewDigest {
			return out, operatorError("stale_preview", "Preview the role again.")
		}
		return out, nil
	}
	out.Diff = aipolicy.Diff(old, draft)
	out.Targets = aiTargets()
	err = q.QueryRow(`SELECT count(*) FROM ai_role_assignments WHERE role=? AND role_revision<? AND superseded_at IS NULL`, draft.Role, draft.Revision).Scan(&out.OlderAssignments)
	return out, err
}

func (s *Store) PreviewAIRole(req AIRoleRequest) (AIRolePreview, error) {
	tx, err := s.rdb.Begin()
	if err != nil {
		return AIRolePreview{}, err
	}
	defer tx.Rollback()
	return aiRolePlan(tx, req, false)
}

func (s *Store) aiAssignmentPlan(q rowQueryer, req AIAssignmentRequest, apply bool) (AIAssignmentPreview, error) {
	var out AIAssignmentPreview
	if s.aiSigner == nil {
		return out, operatorError("signing_key_unavailable", "Configure the AI policy signing key.")
	}
	validScope := req.ScopeType == "channel" && (req.ScopeID == "canary" || req.ScopeID == "stable")
	if req.ScopeType == "machine" {
		if err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM machine_registry WHERE machine_id=?)`, req.ScopeID).Scan(&validScope); err != nil {
			return out, err
		}
	}
	if !validScope {
		return out, operatorError("scope_not_found", "Select a registered machine or channel.")
	}
	rev := ""
	switch req.Mode {
	case "role":
		if req.Role == "" {
			return out, invalidAIRole("role")
		}
		if req.RoleRevision < 1 {
			return out, invalidAIRole("role_revision")
		}
		err := q.QueryRow(`SELECT digest FROM ai_roles WHERE role=? AND revision=?`, req.Role, req.RoleRevision).Scan(&out.RoleDigest)
		if errors.Is(err, sql.ErrNoRows) {
			return out, aiRoleNotFound()
		}
		if err != nil {
			return out, err
		}
		rev = strconv.FormatInt(req.RoleRevision, 10)
	case "inherit", "none":
		if req.Mode == "inherit" && req.ScopeType != "machine" {
			return out, invalidAIRole("mode")
		}
		if req.Role != "" {
			return out, invalidAIRole("role")
		}
		if req.RoleRevision != 0 {
			return out, invalidAIRole("role_revision")
		}
	default:
		return out, invalidAIRole("mode")
	}
	err := q.QueryRow(`SELECT coalesce(max(assignment_revision),0) FROM ai_role_assignments
 WHERE scope_type=? AND scope_id=?`, req.ScopeType, req.ScopeID).Scan(&out.CurrentRevision)
	if err != nil {
		return out, err
	}
	if err := aiExpected(req.ExpectedAssignmentRevision, out.CurrentRevision, apply); err != nil {
		return out, err
	}
	out.AssignmentRevision = out.CurrentRevision + 1
	out.PreviewDigest = digestOf(fmt.Sprintf("ai-role-assign:v1:%s:%s:%d:%s:%s:%s:%s",
		req.ScopeType, req.ScopeID, out.CurrentRevision, req.Mode, req.Role, rev, out.RoleDigest))
	if apply && req.PreviewDigest != out.PreviewDigest {
		return out, operatorError("stale_preview", "Preview the assignment again.")
	}
	return out, nil
}

func (s *Store) PreviewAIAssignment(req AIAssignmentRequest) (AIAssignmentPreview, error) {
	tx, err := s.rdb.Begin()
	if err != nil {
		return AIAssignmentPreview{}, err
	}
	defer tx.Rollback()
	out, err := s.aiAssignmentPlan(tx, req, false)
	if err != nil {
		return out, err
	}
	filter := "m.machine_id=?"
	if req.ScopeType == "channel" {
		filter = "m.channel=? AND m.retired_at IS NULL AND (a.mode IS NULL OR a.mode='inherit')"
	}
	rows, err := tx.Query(aiMachineQuery+filter+" ORDER BY m.machine_id", req.ScopeID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Machines = []AIChange{}
	next := AIRoleAssignment{ScopeType: req.ScopeType, ScopeID: req.ScopeID, Mode: req.Mode, Role: req.Role,
		RoleRevision: req.RoleRevision, RoleDigest: out.RoleDigest, AssignmentRevision: out.AssignmentRevision}
	for rows.Next() {
		var m aiMachine
		if err := m.scan(rows); err != nil {
			return out, err
		}
		item := AIChange{MachineID: m.id, DisplayName: m.name, Before: m.effectiveRole(), Eligibility: m.execution}
		if m.retired {
			item.Eligibility = "retired"
		} else if !m.capable {
			item.Eligibility = "agent_update_required"
		}
		if req.ScopeType == "machine" {
			m.machineRule = next
		} else {
			m.channelRule = next
		}
		item.After = m.effectiveRole()
		out.Machines = append(out.Machines, item)
	}
	return out, rows.Err()
}

// AIWrite is supplied by the authenticated operator adapter, never by the body.
type AIWrite struct {
	Actor string
	Key   string
	Audit AuditEntry
}

type AIRoleResult struct {
	Role      string `json:"role"`
	Revision  int64  `json:"revision"`
	Digest    string `json:"digest"`
	Unchanged bool   `json:"unchanged"`
	Replayed  bool   `json:"replayed"`
	Audited   bool   `json:"-"`
}

type AIAssignmentResult struct {
	Assignment AIRoleAssignment `json:"assignment"`
	Replayed   bool             `json:"replayed"`
	Audited    bool             `json:"-"`
}

func applyAIWrite[T any](s *Store, write AIWrite, action AuditAction, request any,
	perform func(dbTx, *AuditEntry) (T, string, error)) (T, bool, error) {
	var result T
	if strings.TrimSpace(write.Key) == "" || len(write.Key) > 200 {
		return result, false, operatorError(OperatorCodeIdempotencyKeyRequired, "Supply an Idempotency-Key of 1 to 200 bytes.")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return result, false, invalidAIRole("")
	}
	op, digest := string(action), digestOf(string(raw))
	audit := write.Audit
	audit.Action, audit.IdempotencyKey, audit.RequestDigest = action, write.Key, digest
	tx, err := s.beginWrite(context.Background(), op)
	if err != nil {
		return result, false, err
	}
	defer tx.Rollback()
	cached, rejected, err := s.policyIdempotency(tx, write.Key, op, digest, &audit, func(raw string) (any, error) {
		var out T
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, err
		}
		return out, nil
	}, "The recorded result was returned.")
	if err != nil {
		return result, false, err
	}
	if rejected != nil {
		return result, false, rejected
	}
	if cached != nil {
		return cached.(T), true, nil
	}
	result, detail, err := perform(tx, &audit)
	var refusal *OperatorRequestError
	if errors.As(err, &refusal) {
		return result, false, s.policyReject(tx, write.Key, op, digest, &audit, refusal.Code, refusal.Detail)
	}
	if err != nil {
		return result, false, err
	}
	return result, false, s.policyCommitDetail(tx, write.Key, op, digest, &audit, result, detail)
}

func (s *Store) PublishAIRole(req AIRoleRequest, write AIWrite) (AIRoleResult, error) {
	out, replayed, err := applyAIWrite(s, write, AuditAIRolePublish, req, func(tx dbTx, audit *AuditEntry) (AIRoleResult, string, error) {
		p, err := aiRolePlan(tx, req, true)
		if err != nil {
			return AIRoleResult{}, "", err
		}
		audit.Subject = p.Document.Role
		result := AIRoleResult{Role: p.Document.Role, Revision: p.Revision, Digest: p.Digest, Unchanged: p.Unchanged}
		detail := fmt.Sprintf("revision=%d digest=%s", p.Revision, p.Digest)
		if p.Unchanged {
			return result, "unchanged " + detail, nil
		}
		body, err := aipolicy.Canonical(p.Document)
		if err != nil {
			return AIRoleResult{}, "", aiRoleError(err)
		}
		_, err = tx.Exec(`INSERT INTO ai_roles(role,revision,body,digest,created_by,created_at) VALUES(?,?,?,?,?,?)`,
			result.Role, p.Revision, string(body), p.Digest, write.Actor, fmtTime(s.now()))
		return result, detail, err
	})
	out.Replayed, out.Audited = replayed, err == nil
	return out, err
}

func (s *Store) AssignAIRole(req AIAssignmentRequest, write AIWrite) (AIAssignmentResult, error) {
	out, replayed, err := applyAIWrite(s, write, AuditAIRoleAssign, req, func(tx dbTx, audit *AuditEntry) (AIAssignmentResult, string, error) {
		p, err := s.aiAssignmentPlan(tx, req, true)
		if err != nil {
			return AIAssignmentResult{}, "", err
		}
		audit.Subject = req.ScopeType + ":" + req.ScopeID
		if req.ScopeType == "machine" {
			audit.MachineID = req.ScopeID
		}
		a := AIRoleAssignment{ScopeType: req.ScopeType, ScopeID: req.ScopeID, Mode: req.Mode, Role: req.Role, RoleRevision: req.RoleRevision,
			RoleDigest: p.RoleDigest, AssignmentRevision: p.AssignmentRevision, CreatedAt: fmtTime(s.now()), CreatedBy: write.Actor}
		_, err = tx.Exec(`UPDATE ai_role_assignments SET superseded_at=? WHERE scope_type=? AND scope_id=? AND superseded_at IS NULL`, a.CreatedAt, a.ScopeType, a.ScopeID)
		if err != nil {
			return AIAssignmentResult{}, "", err
		}
		_, err = tx.Exec(`INSERT INTO ai_role_assignments(scope_type,scope_id,assignment_revision,mode,role,role_revision,created_by,created_at)
   VALUES(?,?,?,?,?,nullif(?,0),?,?)`, a.ScopeType, a.ScopeID, a.AssignmentRevision, a.Mode, nullStr(a.Role), a.RoleRevision, a.CreatedBy, a.CreatedAt)
		detail := fmt.Sprintf("mode=%s role=%s revision=%d assignment_revision=%d", a.Mode, a.Role, a.RoleRevision, a.AssignmentRevision)
		return AIAssignmentResult{Assignment: a}, detail, err
	})
	out.Replayed, out.Audited = replayed, err == nil
	return out, err
}
