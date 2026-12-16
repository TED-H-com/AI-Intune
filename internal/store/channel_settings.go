package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/channels"
)

// OperatorCodeChannelInvalid refuses a channel, binding, bot or chat
// allowlist entry the Hub could not use. A binding to a channel that is not
// configured is refused with OperatorCodeChannelNotFound.
const OperatorCodeChannelInvalid = "CHANNEL_INVALID"

// ChannelSettingsRevision is the revision every channel setting shares:
// destinations, machine bindings, bots and the chat allowlist. A change to any
// of them must name it. Settings never changed read as revision 1.
func (s *Store) ChannelSettingsRevision() (int64, error) {
	var revision int64
	err := s.rdb.QueryRow(`SELECT revision FROM channel_settings WHERE id=1`).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	return revision, err
}

// bumpChannelSettingsRevision moves the shared revision on after a change
// made outside WriteChannelSettings, so a form read before it is refused.
func bumpChannelSettingsRevision(tx dbTx) error {
	_, err := tx.Exec(`INSERT INTO channel_settings(id,revision) VALUES(1,2)
	 ON CONFLICT(id) DO UPDATE SET revision=channel_settings.revision+1`)
	return err
}

// ChannelSettingsChange is one change made from the channels page. Operation
// is save, remove, bind or unbind for a destination; bot-save or bot-remove
// for a bot; allow-save or allow-remove for the chat allowlist.
type ChannelSettingsChange struct {
	Operation        string
	Channel          channels.Config
	MachineID        string
	Bot              ChannelBot
	User             ChatUser
	IdempotencyKey   string
	ExpectedRevision int64
	Audit            AuditEntry
}

// WriteChannelSettings makes one channel settings change under the shared
// safe-write pattern: the key replays the first answer, the change must name
// the revision it was read at, and every outcome writes an audit row in the
// same transaction.
func (s *Store) WriteChannelSettings(ctx context.Context, c ChannelSettingsChange) (RevisionedWriteResult, error) {
	op := c.Operation
	name, subject, detail := AuditChannelManage, c.Channel.ID, op
	var material any = struct {
		Operation string
		Channel   channels.Config
		MachineID string
	}{op, c.Channel, c.MachineID}
	switch {
	case strings.HasPrefix(op, "bot-"):
		subject, detail = c.Bot.Name, "bot "+strings.TrimPrefix(op, "bot-")
		material = struct {
			Operation string
			Bot       ChannelBot
		}{op, c.Bot}
	case strings.HasPrefix(op, "allow-"):
		name, subject, detail = AuditChatAllowlist, c.User.ChannelID, "identity mapping updated"
		if op == "allow-remove" {
			detail = "identity mapping removed"
		}
		material = struct {
			Operation string
			User      ChatUser
		}{op, c.User}
	}
	if strings.TrimSpace(subject) == "" {
		subject = "channels"
	}
	return s.revisionedWrite(ctx, revisionedWrite{
		Name: name, Subject: subject, Detail: detail,
		IdempotencyKey: c.IdempotencyKey, ExpectedRevision: c.ExpectedRevision,
		Material: material, Audit: c.Audit,
		Current: func(tx dbTx, _ *AuditEntry) (int64, error) {
			return singletonRevision(tx, `SELECT revision FROM channel_settings WHERE id=1`)
		},
		Check: func(tx dbTx, _ int64) (string, string, error) {
			return checkChannelSettingsChange(tx, c)
		},
		Apply: func(tx dbTx, current int64) error {
			var err error
			switch {
			case strings.HasPrefix(op, "bot-"):
				err = applyBotChange(tx, strings.TrimPrefix(op, "bot-"), c.Bot)
			case strings.HasPrefix(op, "allow-"):
				err = applyChatUserChange(tx, c.User, op == "allow-remove")
			default:
				err = applyChannelChange(tx, op, c.Channel, c.MachineID)
			}
			if err != nil {
				return err
			}
			return changedOneRow(tx.Exec(`INSERT INTO channel_settings(id,revision) VALUES(1,?)
			 ON CONFLICT(id) DO UPDATE SET revision=excluded.revision WHERE channel_settings.revision=?`, current+1, current))
		},
		ConflictDetail: "The channel settings changed after they were read. Read them again and send their current revision.",
	})
}

// checkChannelSettingsChange refuses a change the tables would reject, so the
// refusal is a code and an audit row rather than a failed statement.
func checkChannelSettingsChange(tx dbTx, c ChannelSettingsChange) (string, string, error) {
	op := c.Operation
	exists := func(query string, args ...any) (bool, error) {
		var one int
		err := tx.QueryRow(query, args...).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	machineKnown := func(id string) (bool, error) {
		return exists(`SELECT 1 FROM machine_registry WHERE machine_id=?`, id)
	}
	switch {
	case strings.HasPrefix(op, "bot-"):
		if err := validateBotChange(strings.TrimPrefix(op, "bot-"), c.Bot); err != nil {
			return OperatorCodeChannelInvalid, "The bot details are not valid: " + err.Error() + ".", nil
		}
		if op == "bot-save" {
			known, err := machineKnown(c.Bot.MachineID)
			if err != nil || !known {
				return OperatorCodeMachineNotFound, "That machine is not enrolled on this Hub.", err
			}
		}
	case strings.HasPrefix(op, "allow-"):
		if op != "allow-save" && op != "allow-remove" {
			return OperatorCodeChannelInvalid, "The channel operation is not one the Hub knows.", nil
		}
		if err := validateChatUser(c.User); err != nil {
			return OperatorCodeChannelInvalid, "The chat identity is not valid: give the channel and a user ID of at most 64 characters.", nil
		}
		if op == "allow-save" {
			known, err := exists(`SELECT 1 FROM hub_accounts WHERE account_id=?`, c.User.AccountID)
			if err != nil || !known {
				return OperatorCodeChannelInvalid, "That Hub account does not exist.", err
			}
		}
	default:
		if err := validateChannelChange(op, c.Channel); err != nil {
			return OperatorCodeChannelInvalid, "The channel details are not valid: " + err.Error() + ".", nil
		}
		if op == "bind" {
			configured, err := exists(`SELECT 1 FROM outbound_channels WHERE id=?`, c.Channel.ID)
			if err != nil || !configured {
				return OperatorCodeChannelNotFound, "That channel is not configured on this Hub.", err
			}
			known, err := machineKnown(c.MachineID)
			if err != nil || !known {
				return OperatorCodeMachineNotFound, "That machine is not enrolled on this Hub.", err
			}
			bound, err := exists(`SELECT 1 FROM channel_bindings WHERE channel_id=? AND machine_id=?`, c.Channel.ID, c.MachineID)
			if err != nil || bound {
				return OperatorCodeChannelInvalid, "That channel already sends to this machine.", err
			}
		}
	}
	return "", "", nil
}
