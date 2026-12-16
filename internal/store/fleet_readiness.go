package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"sort"
)

func (s *Store) FleetReadinessProfile() (model.FleetReadinessProfile, error) {
	setting, err := s.FleetReadinessSetting()
	return setting.Profile, err
}

// FleetReadinessSetting is the fleet readiness profile with the revision a
// change to it must name. A profile never saved reads as revision 1.
type FleetReadinessSetting struct {
	Profile  model.FleetReadinessProfile
	Revision int64
}

func (s *Store) FleetReadinessSetting() (FleetReadinessSetting, error) {
	var out FleetReadinessSetting
	var raw string
	err := s.rdb.QueryRow(`SELECT config,revision FROM fleet_readiness_profile WHERE id=1`).Scan(&raw, &out.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		// Only an absent profile gets default-on; saved false stays false.
		out.Profile.AutoRemediateUserUnits = true
		out.Revision = 1
		return out, nil
	}
	if err != nil {
		return out, err
	}
	err = json.Unmarshal([]byte(raw), &out.Profile)
	return out, err
}

// OperatorCodeReadinessInvalid refuses readiness targets or fleet defaults
// that the Agent could not use.
const OperatorCodeReadinessInvalid = "READINESS_INVALID"

// FleetReadinessWrite replaces the fleet readiness defaults.
type FleetReadinessWrite struct {
	Profile          model.FleetReadinessProfile
	ExpectedRevision int64
	IdempotencyKey   string
	Audit            AuditEntry
}

func (s *Store) WriteFleetReadinessProfile(ctx context.Context, req FleetReadinessWrite) (RevisionedWriteResult, error) {
	raw, err := json.Marshal(req.Profile)
	if err != nil {
		return RevisionedWriteResult{}, err
	}
	return s.revisionedWrite(ctx, revisionedWrite{
		Name: AuditFleetReadinessProfile, Subject: "fleet",
		IdempotencyKey: req.IdempotencyKey, ExpectedRevision: req.ExpectedRevision,
		Material: json.RawMessage(raw), Audit: req.Audit,
		Current: func(tx dbTx, _ *AuditEntry) (int64, error) {
			return singletonRevision(tx, `SELECT revision FROM fleet_readiness_profile WHERE id=1`)
		},
		Check: func(dbTx, int64) (string, string, error) {
			if err := req.Profile.Validate(); err != nil {
				return OperatorCodeReadinessInvalid, err.Error(), nil
			}
			return "", "", nil
		},
		Apply: func(tx dbTx, current int64) error {
			return changedOneRow(tx.Exec(`INSERT INTO fleet_readiness_profile(id,config,revision) VALUES(1,?,?)
			 ON CONFLICT(id) DO UPDATE SET config=excluded.config,revision=excluded.revision WHERE fleet_readiness_profile.revision=?`,
				string(raw), current+1, current))
		},
		ConflictDetail: "The fleet readiness defaults changed after they were read. Read them again and send their current revision.",
	})
}

// singletonRevision reads the revision of a settings row that may not exist
// yet. A setting never saved reads as revision 1, and its first save writes
// revision 2.
func singletonRevision(tx dbTx, query string, args ...any) (int64, error) {
	var current int64
	err := tx.QueryRow(query, args...).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	return current, err
}
func (s *Store) SaveFleetReadinessProfile(p model.FleetReadinessProfile, audits ...AuditEntry) error {
	if err := p.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(context.Background(), "fleet_readiness_profile")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO fleet_readiness_profile(id,config,revision) VALUES(1,?,2) ON CONFLICT(id) DO UPDATE SET config=excluded.config,revision=fleet_readiness_profile.revision+1`, string(raw)); err != nil {
		return err
	}
	for _, a := range audits {
		a.Action = AuditFleetReadinessProfile
		a.Subject = "fleet"
		a.MachineID = ""
		a.OK = true
		if err = s.recordAudit(tx, a); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Store) EffectiveReadinessConfig(id string) (model.ReadinessConfig, error) {
	c, err := s.HostReadinessConfig(id)
	if err != nil {
		return c, err
	}
	p, err := s.FleetReadinessProfile()
	return p.Effective(c), err
}

// ReadinessMachineIDs avoids building the expensive fleet overview.
func (s *Store) ReadinessMachineIDs() ([]string, error) {
	rows, err := s.rdb.Query(`SELECT machine_id FROM machine_registry WHERE retired_at IS NULL`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, id := range ids {
		names[id] = s.DisplayName(id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if names[ids[i]] == names[ids[j]] {
			return ids[i] < ids[j]
		}
		return names[ids[i]] < names[ids[j]]
	})
	return ids, nil
}
