package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"
)

const JoinQueueCapacity = 20

var ErrJoinFull = errors.New("too many waiting machines")
var ErrJoinState = errors.New("join request is no longer waiting")

type JoinRequest struct {
	Code             string     `json:"join_code"`
	Hostname         string     `json:"hostname"`
	OS               string     `json:"os"`
	Arch             string     `json:"arch"`
	User             string     `json:"user"`
	ClientIP         string     `json:"client_ip"`
	CreatedAt        time.Time  `json:"created_at"`
	ExpiresAt        time.Time  `json:"expires_at"`
	State            string     `json:"state"`
	LastContactAt    *time.Time `json:"last_contact_at,omitempty"`
	InstallerWaiting bool       `json:"installer_waiting"`
	// Digest is the JoinDigest of this request as read. A decision sends it
	// back as preview_digest so it acts only on what the operator reviewed.
	Digest string `json:"preview_digest"`
	// ApprovedName is the display name an approved request's installer has
	// not collected yet. The console shows it; the operator document does not
	// carry it.
	ApprovedName string `json:"-"`
}

func (s *Store) StartJoin(j JoinRequest, hash []byte) error {
	tx, err := s.beginWrite(context.Background(), "join_start")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now().UTC()
	if _, err = tx.Exec(`DELETE FROM join_requests WHERE expires_at < ?`, fmtTime(now.Add(-7*24*time.Hour))); err != nil {
		return err
	}
	var count int
	var first string
	if err = tx.QueryRow(`SELECT count(*), coalesce(min(expires_at), '') FROM join_requests WHERE state IN ('pending','approved','approval_expired') AND expires_at > ?`, fmtTime(now)).Scan(&count, &first); err != nil {
		return err
	}
	if count >= JoinQueueCapacity {
		return &JoinQueueFullError{RetryAfter: int(min(900, max(1, parseTime(first).Unix()-now.Unix())))}
	}
	_, err = tx.Exec(`INSERT INTO join_requests VALUES (?,?,?,?,?,?,?,?,?,'pending')`, j.Code, hash, j.Hostname, j.OS, j.Arch, j.User, j.ClientIP, fmtTime(j.CreatedAt), fmtTime(j.ExpiresAt))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// JoinQueueFullUntil returns the earliest expiry in a full ListJoins result.
// The list is ordered by creation time, not expiry.
func JoinQueueFullUntil(rows []JoinRequest) (time.Time, bool) {
	if len(rows) < JoinQueueCapacity {
		return time.Time{}, false
	}
	first := rows[0].ExpiresAt
	for _, row := range rows[1:] {
		if row.ExpiresAt.Before(first) {
			first = row.ExpiresAt
		}
	}
	return first.UTC(), true
}

// WaitingForApproval reports a request an operator can approve now or as
// soon as its installer asks again: a pending request whose installer is
// asking or has not asked since the Hub started (a running installer asks
// again within seconds), and an expired approval whose installer is asking.
// The console, Attention and the CLI count these.
func (j JoinRequest) WaitingForApproval() bool {
	switch j.State {
	case "pending":
		return j.InstallerWaiting || j.LastContactAt == nil
	case "approval_expired":
		return j.InstallerWaiting
	}
	return false
}

func (s *Store) ListJoins(now time.Time) ([]JoinRequest, error) {
	if _, err := s.execWrite(context.Background(), "join_prune", `DELETE FROM join_requests WHERE expires_at < ?`, fmtTime(now.Add(-7*24*time.Hour))); err != nil {
		return nil, err
	}
	return s.LiveJoins(now)
}

// LiveJoins reads the requests ListJoins lists, without its housekeeping.
func (s *Store) LiveJoins(now time.Time) ([]JoinRequest, error) {
	rows, err := s.rdb.Query(`SELECT code,hostname,os,arch,user,client_ip,created_at,expires_at,state FROM join_requests WHERE state IN ('pending','approved','approval_expired') AND expires_at > ? ORDER BY created_at,code LIMIT ?`, fmtTime(now), JoinQueueCapacity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JoinRequest{}
	for rows.Next() {
		var j JoinRequest
		var created, expires string
		if err := rows.Scan(&j.Code, &j.Hostname, &j.OS, &j.Arch, &j.User, &j.ClientIP, &created, &expires, &j.State); err != nil {
			return nil, err
		}
		j.CreatedAt, j.ExpiresAt = parseTime(created), parseTime(expires)
		j.Digest = JoinDigest(j)
		out = append(out, j)
	}
	return out, rows.Err()
}

// LookupJoin compares fixed-size hashes in constant time. The scan is bounded
// by retention and the admission cap; SQL never compares bearer secrets.
func (s *Store) LookupJoin(hash []byte, now time.Time) (JoinRequest, error) {
	rows, err := s.rdb.Query(`SELECT code,secret_hash,hostname,os,arch,user,client_ip,created_at,expires_at,state FROM join_requests WHERE expires_at >= ?`, fmtTime(now.Add(-7*24*time.Hour)))
	if err != nil {
		return JoinRequest{}, err
	}
	defer rows.Close()
	var found JoinRequest
	matched := 0
	for rows.Next() {
		var j JoinRequest
		var h []byte
		var created, expires string
		if err := rows.Scan(&j.Code, &h, &j.Hostname, &j.OS, &j.Arch, &j.User, &j.ClientIP, &created, &expires, &j.State); err != nil {
			return JoinRequest{}, err
		}
		j.CreatedAt, j.ExpiresAt = parseTime(created), parseTime(expires)
		if subtle.ConstantTimeCompare(hash, h) == 1 {
			found = j
			matched = 1
		}
	}
	if err := rows.Err(); err != nil {
		return JoinRequest{}, err
	}
	if matched == 0 {
		return JoinRequest{}, ErrNotFound
	}
	return found, nil
}

// JoinState refreshes the mutable part of an authenticated poll after it
// acquires the decision lock, without repeating the secret hash scan.
func (s *Store) JoinState(code string) (string, error) {
	var state string
	err := s.rdb.QueryRow(`SELECT state FROM join_requests WHERE code=?`, code).Scan(&state)
	return state, err
}

// RejectedJoin reads a rejected request by its code, so the console can name
// the code and host after a reject. Any other state is ErrNotFound.
func (s *Store) RejectedJoin(code string) (JoinRequest, error) {
	j := JoinRequest{State: "rejected"}
	err := s.rdb.QueryRow(`SELECT code,hostname FROM join_requests WHERE code=? AND state='rejected'`, code).Scan(&j.Code, &j.Hostname)
	if errors.Is(err, sql.ErrNoRows) {
		return JoinRequest{}, ErrNotFound
	}
	if err != nil {
		return JoinRequest{}, err
	}
	return j, nil
}

// TransitionJoin and the operator decision audit either both commit or neither.
func (s *Store) TransitionJoin(code, from, to string, audit *AuditEntry) error {
	tx, err := s.beginWrite(context.Background(), "join_transition")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE join_requests SET state=? WHERE code=? AND state=? AND expires_at>?`, to, code, from, fmtTime(s.now().UTC()))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrJoinState
	}
	if audit != nil {
		if err = s.recordAuditTx(tx, *audit); err != nil {
			return err
		}
	}
	return tx.Commit()
}
