package store

import (
	"context"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"time"
)

func (s *Store) SigninNotificationChannel() (string, error) {
	setting, err := s.SigninNotificationSetting()
	return setting.ChannelID, err
}

// SigninNotificationSetting is the channel the Hub messages when a fleet
// sign-in signs out, with the revision a change to it must name.
type SigninNotificationSetting struct {
	ChannelID string
	Revision  int64
}

func (s *Store) SigninNotificationSetting() (SigninNotificationSetting, error) {
	var out SigninNotificationSetting
	e := s.rdb.QueryRow(`SELECT channel_id,revision FROM signin_notification_setting WHERE id=1`).Scan(&out.ChannelID, &out.Revision)
	return out, e
}

const OperatorCodeChannelNotFound = "CHANNEL_NOT_FOUND"

// SigninNotificationWrite changes the sign-in notification channel. An empty
// ChannelID turns the messages off.
type SigninNotificationWrite struct {
	ChannelID        string
	ExpectedRevision int64
	IdempotencyKey   string
	Audit            AuditEntry
}

func (s *Store) SetSigninNotificationChannel(ctx context.Context, req SigninNotificationWrite) (RevisionedWriteResult, error) {
	return s.revisionedWrite(ctx, revisionedWrite{
		Name: AuditSigninNotifications, Subject: "signin-notifications",
		IdempotencyKey: req.IdempotencyKey, ExpectedRevision: req.ExpectedRevision,
		Material: struct{ ChannelID string }{req.ChannelID}, Audit: req.Audit,
		Current: func(tx dbTx, _ *AuditEntry) (current int64, err error) {
			err = tx.QueryRow(`SELECT revision FROM signin_notification_setting WHERE id=1`).Scan(&current)
			return
		},
		Check: func(tx dbTx, _ int64) (string, string, error) {
			if req.ChannelID == "" {
				return "", "", nil
			}
			var n int
			if err := tx.QueryRow(`SELECT count(*) FROM outbound_channels WHERE id=?`, req.ChannelID).Scan(&n); err != nil {
				return "", "", err
			}
			if n != 1 {
				return OperatorCodeChannelNotFound, "That notification channel no longer exists.", nil
			}
			return "", "", nil
		},
		Apply: func(tx dbTx, current int64) error {
			return changedOneRow(tx.Exec(`UPDATE signin_notification_setting SET channel_id=?,revision=revision+1 WHERE id=1 AND revision=?`, req.ChannelID, current))
		},
		NotFoundCode: OperatorCodeChannelNotFound, NotFoundDetail: "The sign-in notification setting is missing.",
		ConflictDetail: "The sign-in notification setting changed after it was read. Read it again and send its current revision.",
	})
}
func (s *Store) signinNotificationFacts(tx dbTx, machine string, health []model.AuthHealth, now time.Time) error {
	var channel string
	_ = tx.QueryRow(`SELECT channel_id FROM signin_notification_setting WHERE id=1`).Scan(&channel)
	for _, h := range health {
		var old, last string
		_ = tx.QueryRow(`SELECT status,last_notified_at FROM signin_notification_state WHERE machine_id=? AND cli=? AND slot=?`, machine, h.CLI, h.Slot).Scan(&old, &last)
		pending := 0
		at, _ := time.Parse(time.RFC3339Nano, last)
		if channel != "" && (old == "ok" || old == "expiring") && h.Status == "logged_out" && (at.IsZero() || now.Sub(at) >= 12*time.Hour) {
			pending = 1
		}
		_, e := tx.Exec(`INSERT INTO signin_notification_state(machine_id,cli,slot,status,account,pending) VALUES(?,?,?,?,?,?) ON CONFLICT(machine_id,cli,slot) DO UPDATE SET status=excluded.status,account=excluded.account,pending=CASE WHEN excluded.status!='logged_out' THEN 0 ELSE MAX(signin_notification_state.pending,excluded.pending) END`, machine, h.CLI, h.Slot, h.Status, h.Account, pending)
		if e != nil {
			return e
		}
	}
	return nil
}

type SigninNotification struct {
	MachineID, DisplayName, CLI, Account string
	Slot                                 int
}

// ClaimSigninNotifications reserves the 12-hour dedupe window before sending.
// A crash or uncertain delivery is never automatically retried.
func (s *Store) ClaimSigninNotifications() ([]SigninNotification, error) {
	tx, e := s.beginWrite(context.Background(), "signin_notification_claim")
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	rows, e := tx.Query(`SELECT n.machine_id,m.display_name,n.cli,n.slot,n.account FROM signin_notification_state n JOIN machine_registry m ON n.machine_id=m.machine_id WHERE n.pending=1 AND m.retired_at IS NULL LIMIT 100`)
	if e != nil {
		return nil, e
	}
	out := []SigninNotification{}
	for rows.Next() {
		var n SigninNotification
		if e = rows.Scan(&n.MachineID, &n.DisplayName, &n.CLI, &n.Slot, &n.Account); e != nil {
			rows.Close()
			return nil, e
		}
		out = append(out, n)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	for _, n := range out {
		if _, e = tx.Exec(`UPDATE signin_notification_state SET pending=0,last_notified_at=? WHERE machine_id=? AND cli=? AND slot=?`, fmtTime(s.now()), n.MachineID, n.CLI, n.Slot); e != nil {
			return nil, e
		}
		if e = s.recordAuditTx(tx, AuditEntry{At: s.now(), Action: AuditChannelTest, MachineID: n.MachineID, Subject: "Sign-ins", Detail: "sign-in notification requested", OK: true}); e != nil {
			return nil, e
		}
	}
	return out, tx.Commit()
}

// RecordSigninNotificationResult owns the closed-vocabulary delivery audit.
func (s *Store) RecordSigninNotificationResult(machine, provider string, ok bool) error {
	return s.RecordAudit(AuditEntry{At: s.now(), Action: AuditChannelTest, MachineID: machine, Subject: provider, Detail: "sign-in notification completed", OK: ok})
}
