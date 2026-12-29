package store

import (
	"database/sql"
	"errors"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// aiIssueRoleQuery reads the role digest and execution mode of one issue of a
// machine by its envelope digest.
const aiIssueRoleQuery = `SELECT role_digest, execution FROM ai_policy_issues WHERE machine_id=? AND envelope_digest=?`

func (s *Store) aiPolicyFacts(machineID string) (*state.AIPolicyFacts, error) {
	var m aiMachine
	err := m.scan(s.rdb.QueryRow(aiMachineQuery+"m.machine_id=?", machineID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// A daily refresh can precede the next observation of the same role.
	sameRole := func(digest string) (bool, error) {
		if digest == m.latest.Digest {
			return true, nil
		}
		if digest == "" {
			return false, nil
		}
		var role, execution string
		err := s.rdb.QueryRow(aiIssueRoleQuery, machineID, digest).Scan(&role, &execution)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return role == m.latest.RoleDigest && execution == m.latest.Execution, nil
	}
	return m.policyFacts(m.effectiveRole(), sameRole)
}

func (m aiMachine) policyFacts(e EffectiveAIRole, sameRole func(digest string) (bool, error)) (*state.AIPolicyFacts, error) {
	l := m.latest
	if l.Revision == 0 || m.outdated(e) || !m.capable || m.revocationDone(m.report.Digest) {
		return nil, nil
	}
	out := &state.AIPolicyFacts{Managed: l.Execution == aipolicy.ExecutionManaged}
	for _, id := range model.AIFileIDs {
		out.Files = append(out.Files, state.AIFileFacts{FileID: id})
	}
	if r := m.report; r.State == model.AIPolicyStateRejected && r.RejectedDigest != "" {
		same, err := sameRole(r.RejectedDigest)
		if err != nil {
			return nil, err
		}
		if same {
			out.EnvelopeRejected = r.Error
		}
	}
	var status *model.AIHelperStatus
	if a := m.apply; a != nil {
		status = a.Status
		if a.Helper == model.AIHelperConfigUnusable {
			out.HelperRejected = "config_invalid"
		} else if status != nil && status.State == "rejected" {
			out.HelperRejected = status.Error
		}
	}
	if l.RoleDigest == "" {
		return out, nil
	}
	if c := m.check; c != nil {
		same, err := sameRole(c.EnvelopeDigest)
		if err != nil {
			return nil, err
		}
		if same {
			// scan validates file order and the token on each regular file.
			for i, f := range c.Files {
				file := &out.Files[i]
				file.PathState, file.Content, file.Secret = f.PathState, f.Content, f.Secret.Status
				if file.Secret == "found" {
					file.Token = f.CheckToken[3:15]
				}
			}
		}
	}
	if status != nil && status.EnvelopeDigest != "" {
		same, err := sameRole(status.EnvelopeDigest)
		if err != nil {
			return nil, err
		}
		if same {
			for _, result := range status.Files {
				for i := range out.Files {
					if out.Files[i].FileID == result.FileID {
						out.Files[i].Result = result.Result
						break
					}
				}
			}
		}
	}
	return out, nil
}
