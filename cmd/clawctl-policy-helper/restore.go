//go:build unix || windows

package main

import (
	"bytes"
	"encoding/base64"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

// An invalid signature still needs an answer for the waiting agent. Use
// only a well-formed job ID for correlation, never for replay or admission.
func rejectedJobID(raw []byte) string {
	var signed aipolicy.Signed
	if aipolicy.DecodeStrict(raw, &signed) != nil {
		return ""
	}
	payload, err := base64.StdEncoding.Strict().DecodeString(signed.Payload)
	var grant aipolicy.RestoreGrant
	if err != nil || aipolicy.DecodeStrict(payload, &grant) != nil || !aipolicy.ValidRestoreID(grant.JobID) {
		return ""
	}
	return grant.JobID
}

func (p *pass) restore(raw []byte) error {
	g, err := aipolicy.OpenRestoreGrant(raw, p.publicKey)
	res := &aipolicy.RestoreResult{Schema: aipolicy.RestoreResultSchema, JobID: g.JobID}
	p.result = res
	switch {
	case err != nil:
		res.JobID, res.Outcome = rejectedJobID(raw), string(aipolicy.CodeGrantInvalid)
		return nil
	case g.MachineID != p.cfg.MachineID:
		res.Outcome = string(aipolicy.CodeGrantInvalid)
		return nil
	}
	if job := p.state.job(g.JobID); job != nil {
		*res = job.result()
		return nil
	}
	if aipolicy.RestoreGrantExpired(g, p.now()) {
		res.Outcome = string(aipolicy.CodeGrantExpired)
		return nil
	}

	p.active = g.FileID
	res.Outcome, res.VersionAfter, err = p.activeRestore(&g)
	if err != nil || p.restart {
		return err
	}
	// A completed transaction already recorded its job with R. Decisions
	// without a commit include any loss of identity in this state write.
	if p.state.job(g.JobID) == nil {
		p.recordJob(g.JobID, res.Outcome, res.VersionAfter)
		return p.saveState(false)
	}
	return nil
}

func (p *pass) activeRestore(g *aipolicy.RestoreGrant) (string, string, error) {
	e := p.v.Envelope
	switch {
	case aipolicy.Expired(p.v, p.now()) || e.IssueRevision != g.IssueRevision || e.RoleDigest != g.RoleDigest:
		return "assignment_changed", "", nil
	case e.Execution == aipolicy.ExecutionMonitorOnly:
		return "monitor_only", "", nil
	case e.Role == nil:
		return "no_role", "", nil
	}

	target, _ := aipolicy.TargetByID(g.FileID)
	var digest string
	var roleFile []byte
	if target.Mode == aipolicy.ModeOwnedKeys {
		digest = aipolicy.ClaudeTarget(p.v.Role).Digest()
	} else {
		var err error
		roleFile, err = aipolicy.RoleFileBytes(p.v)
		if err != nil {
			return "write_failed", "", nil
		}
		digest = aipolicy.Digest(roleFile)
	}
	if digest != g.TargetDigest {
		return "target_changed", "", nil
	}

	t, state := p.openTarget(target)
	t.grant = g
	var leaf *safefile.File
	switch state {
	case safefile.Absent:
		t.version = aipolicy.VersionAbsent
	case safefile.OK:
		defer t.parent.Close()
		f := t.inspect()
		defer f.Close()
		switch f.State {
		case safefile.Regular:
			leaf = f
		case safefile.Absent:
		default:
			return string(f.State), "", nil
		}
	default:
		return string(state), "", nil
	}
	outcome, err := t.restoreFile(leaf, roleFile)
	if aipolicy.RestorePassed(outcome) {
		return outcome, t.version, err
	}
	return outcome, "", err
}

func (t *targetFile) restoreFile(leaf *safefile.File, roleFile []byte) (string, error) {
	g := t.grant
	rec := t.state.record(t.id)
	doc := &aipolicy.Object{}
	equal := false
	if leaf != nil {
		rec = t.presentRecord(leaf)
		var err error
		doc, err = aipolicy.ParseObject(leaf.Data)
		if err == nil {
			if t.mode == aipolicy.ModeOwnedKeys {
				equal, err = matches(doc, aipolicy.ClaudeTarget(t.v.Role), owned(rec))
			} else {
				_, err = aipolicy.Project(doc, nil)
				equal = bytes.Equal(leaf.Data, roleFile)
			}
		}
		if err != nil && g.Operation != aipolicy.RestoreOperationRecreate {
			return "parse_failed", nil
		}
	}

	authorized := rec != nil && (rec.Authority == "created" || rec.Authority == "taken_over")
	if t.version != g.Precondition {
		if equal && authorized {
			return "not_needed", nil
		}
		return "precondition_changed", nil
	}

	var authority string
	switch {
	case g.Operation == aipolicy.RestoreOperationRestore && leaf != nil && authorized && !equal:
		authority = rec.Authority
	case g.Operation == aipolicy.RestoreOperationTakeover && leaf != nil && (rec == nil || rec.Authority == "none"):
		authority = "taken_over"
	case g.Operation == aipolicy.RestoreOperationRecreate && leaf == nil:
		authority = "created"
	default:
		return "precondition_changed", nil
	}
	if !t.writeOK || t.parent == nil {
		return "write_failed", nil
	}
	return t.assign(leaf, doc, authority, rec)
}
