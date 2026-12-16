package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"time"
)

type FleetHostProfile struct {
	Profile model.HostProfile   `json:"profile"`
	Digest  string              `json:"digest"`
	Hosts   []HostProfileStatus `json:"hosts"`
	// Revision is the revision a change to Profile must name.
	Revision int64 `json:"revision"`
}
type HostProfileStatus struct {
	MachineID   string                 `json:"machine_id"`
	DisplayName string                 `json:"display_name"`
	Status      string                 `json:"status"`
	ReceivedAt  *time.Time             `json:"received_at"`
	Result      *model.HostApplyResult `json:"result"`
}

func (s *Store) HostProfile() (model.HostProfile, error) {
	p, _, err := s.HostProfileSetting()
	return p, err
}

// HostProfileSetting is the fleet host setup profile with the revision a
// change to it must name. A profile never saved reads as revision 1.
func (s *Store) HostProfileSetting() (model.HostProfile, int64, error) {
	var raw string
	var revision int64
	err := s.rdb.QueryRow(`SELECT profile,revision FROM fleet_host_profile WHERE singleton=1`).Scan(&raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return model.HostProfile{}, 1, nil
	}
	if err != nil {
		return model.HostProfile{}, 0, err
	}
	p, err := model.ParseHostProfile([]byte(raw))
	return p, revision, err
}

// HostProfileWrite replaces the fleet host setup profile.
type HostProfileWrite struct {
	Profile          model.HostProfile
	ExpectedRevision int64
	IdempotencyKey   string
	Audit            AuditEntry
}

func (s *Store) WriteHostProfile(ctx context.Context, req HostProfileWrite) (RevisionedWriteResult, error) {
	raw, err := req.Profile.Canonical()
	if err != nil {
		return RevisionedWriteResult{}, err
	}
	return s.revisionedWrite(ctx, revisionedWrite{
		Name: AuditFleetHostProfile, Subject: "fleet",
		IdempotencyKey: req.IdempotencyKey, ExpectedRevision: req.ExpectedRevision,
		Material: json.RawMessage(raw), Audit: req.Audit,
		Current: func(tx dbTx, _ *AuditEntry) (int64, error) {
			return singletonRevision(tx, `SELECT revision FROM fleet_host_profile WHERE singleton=1`)
		},
		Apply: func(tx dbTx, current int64) error {
			return changedOneRow(tx.Exec(`INSERT INTO fleet_host_profile(singleton,profile,revision) VALUES(1,?,?)
			 ON CONFLICT(singleton) DO UPDATE SET profile=excluded.profile,revision=excluded.revision WHERE fleet_host_profile.revision=?`,
				string(raw), current+1, current))
		},
		ConflictDetail: "The host setup profile changed after it was read. Read it again and send its current revision.",
	})
}

func (s *Store) SaveHostProfile(p model.HostProfile, a AuditEntry) error {
	raw, err := p.Canonical()
	if err != nil {
		return err
	}
	tx, err := s.beginWrite(context.Background(), "fleet_host_profile")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO fleet_host_profile(singleton,profile,revision) VALUES(1,?,2) ON CONFLICT(singleton) DO UPDATE SET profile=excluded.profile,revision=fleet_host_profile.revision+1`, string(raw)); err != nil {
		return err
	}
	a.Action = AuditFleetHostProfile
	a.Subject = "fleet"
	a.OK = true
	if err = s.recordAudit(tx, a); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) LinuxMachine(id string) (bool, error) {
	var os string
	err := s.rdb.QueryRow(`SELECT COALESCE(os,'') FROM machine_registry WHERE machine_id=?`, id).Scan(&os)
	return linuxOS(os), err
}

// linuxOS reports whether a registry OS name is Linux. A Linux Agent enrolls
// with its os-release name, such as "Ubuntu 24.04.5 LTS", not the word linux.
func linuxOS(name string) bool {
	return scriptcatalog.OSFamily(name) == "linux"
}
func (s *Store) FleetHostProfile(now time.Time) (FleetHostProfile, error) {
	v := FleetHostProfile{Hosts: []HostProfileStatus{}}
	var err error
	v.Profile, v.Revision, err = s.HostProfileSetting()
	if err != nil {
		return v, err
	}
	v.Digest, err = v.Profile.Digest()
	if err != nil {
		return v, err
	}
	// Select one observation per host inside the set query. The correlated
	// lookup visits the small current projection, never the retained ledger.
	rows, err := s.rdb.Query(`SELECT m.machine_id,m.display_name,COALESCE(m.os,''),o.payload,o.received_at,o.machine_type,o.profile_source
 FROM machine_registry m
 LEFT JOIN observed_latest o ON o.machine_id=m.machine_id AND o.kind='host_profile_apply'
 AND o.subject=(SELECT x.subject FROM observed_latest x
   WHERE x.machine_id=m.machine_id AND x.kind='host_profile_apply'
   ORDER BY x.received_at DESC,x.measured_at DESC,x.observation_sequence DESC LIMIT 1)
 ORDER BY m.display_name,m.machine_id`)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var host HostProfileStatus
		var osName string
		var payload, received, machineType, profileSource sql.NullString
		if err = rows.Scan(&host.MachineID, &host.DisplayName, &osName, &payload, &received, &machineType, &profileSource); err != nil {
			return v, err
		}
		if !linuxOS(osName) {
			continue
		}
		v.Hosts = append(v.Hosts, host)
		h := &v.Hosts[len(v.Hosts)-1]
		h.Status = "Waiting"
		if !payload.Valid {
			continue
		}
		raw, recv := payload.String, received.String
		if json.Unmarshal([]byte(raw), &h.Result) != nil || h.Result == nil {
			continue
		}
		h.Result.MachineType = machineType.String
		h.Result.ProfileSource = profileSource.String
		t := parseTime(recv)
		h.ReceivedAt = &t
		if !model.ValidHostApplyResult(h.Result) {
			h.Result = nil
			continue
		}
		if h.Result.ProfileDigest == v.Digest && now.Sub(h.Result.AppliedAt) <= 90*time.Minute && !h.Result.AppliedAt.After(now.Add(time.Minute)) && now.Sub(t) <= 15*time.Minute && !t.After(now.Add(time.Minute)) {
			h.Status = "Up to date"
		}
		for _, item := range h.Result.Items {
			if item.Status == "failed" {
				h.Status = "Failed"
			}
		}
	}
	return v, rows.Err()
}
