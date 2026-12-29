//go:build unix || windows

package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func (t *targetFile) checkNew(data []byte, before *fileRecord) bool {
	doc, err := aipolicy.ParseObject(data)
	if err != nil {
		return false
	}
	if t.mode == aipolicy.ModeOwnedKeys {
		ok, err := matches(doc, aipolicy.ClaudeTarget(t.v.Role), owned(before))
		return err == nil && ok
	}
	want, err := aipolicy.RoleFileBytes(t.v)
	return err == nil && bytes.Equal(data, want)
}

func backupName(id string, slot int) string {
	return strings.ReplaceAll(id, "/", "_") + "." + strconv.Itoa(slot)
}

func (t *targetFile) backup(slot int, data []byte) error {
	if err := t.dir.Mkdir(aipolicy.HelperBackupsName, 0o700); err != nil {
		return err
	}
	d, state := t.dir.Sub(aipolicy.HelperBackupsName)
	if state != safefile.OK {
		return errWrite
	}
	defer d.Close()
	return d.WriteDurable(backupName(t.id, slot), data, 0o600)
}

func (t *targetFile) write(leaf *safefile.File, op string, data []byte, before, after *fileRecord) (string, error) {
	if op != "delete" && len(data) > safefile.MaxBytes {
		return "too_large", nil
	}
	if op != "delete" && !t.checkNew(data, before) {
		return "write_failed", nil
	}
	next := t.state.next(t.id)
	if op != "create" {
		if t.backup(next, leaf.Data) != nil {
			return "write_failed", nil
		}
		if err := t.event("backup"); err != nil {
			return "", err
		}
		next = (next + 1) % backupSlots
	}
	tx := t.transaction(op, leaf, data, after, next)
	if result, err := tx.commit(); result != "" || err != nil {
		return result, err
	}
	if op != "create" {
		edited, state := leaf.Reread()
		if state != safefile.Regular {
			return "concurrent_change", tx.keepBefore()
		}
		if aipolicy.ContentToken(t.key, edited) != aipolicy.ContentToken(t.key, leaf.Data) {
			return tx.lostEdit(edited, before)
		}
	}
	result := "applied"
	if t.grant != nil {
		result = "restored"
	} else if t.v.Role == nil {
		result = "removed"
	}
	return result, tx.finish(result)
}

type transaction struct {
	*targetFile
	j       journal
	data    []byte
	putBack bool
}

func (t *targetFile) transaction(op string, leaf *safefile.File, data []byte, after *fileRecord, next int) *transaction {
	before := journalBefore{Version: aipolicy.VersionAbsent}
	if leaf != nil {
		before = journalBefore{leaf.Identity, leaf.Version(t.key)}
	}
	var job *journalJob
	if g := t.grant; g != nil {
		job = &journalJob{JobID: g.JobID, TupleDigest: g.TupleDigest}
	}
	return &transaction{
		targetFile: t,
		data:       data,
		j: journal{
			Schema:      journalSchema,
			Op:          op,
			FileID:      t.id,
			Before:      before,
			RAfter:      after,
			Job:         job,
			BackupsNext: next,
		},
	}
}

func (tx *transaction) abandon(result string) (string, error) {
	if tx.j.Op != "delete" && tx.j.TempIdentity != "" {
		if _, err := tx.parent.RemoveIf(tx.j.Temp, tx.j.TempIdentity); err != nil {
			return "", errWrite
		}
		if tx.parent.Sync() != nil {
			return "", errWrite
		}
	}
	if tx.putBack {
		return result, nil // the caller records the lost-edit journal
	}
	return result, tx.removeJournal()
}

// commit runs steps 2 through 7 for both a policy change and a put-back.
// An empty result and nil error mean the new target has been verified.
func (tx *transaction) commit() (string, error) {
	j := &tx.j
	var id [8]byte
	if _, err := io.ReadFull(tx.random, id[:]); err != nil {
		return "write_failed", nil
	}
	j.Txn = hex.EncodeToString(id[:])
	if j.Op != "delete" {
		j.Temp = "." + tx.name + ".clawctl-" + j.Txn
		temp, err := tx.parent.Inspect(j.Temp)
		if err != nil {
			return "write_failed", nil
		}
		temp.Close()
		if temp.State != safefile.Absent {
			return "write_failed", nil
		}
	}
	if err := tx.saveJournal(j); err != nil {
		return "", err
	}
	if err := tx.event("journal1"); err != nil {
		return "", err
	}
	if j.Op != "delete" {
		identity, err := tx.parent.CreateFile(j.Temp, tx.data, 0o644)
		if err != nil {
			return tx.abandon("write_failed")
		}
		if err := tx.event("temp"); err != nil {
			return "", err
		}
		j.TempIdentity = identity
		if err := tx.saveJournal(j); err != nil {
			return "", err
		}
		if err := tx.event("journal2"); err != nil {
			return "", err
		}
	}
	if result, err := tx.commitWithRetry(); result != "" || err != nil {
		return result, err
	}
	if err := tx.event("committed"); err != nil {
		return "", err
	}
	if tx.parent.Sync() != nil {
		return "", errWrite
	}
	if err := tx.event("flushed"); err != nil {
		return "", err
	}
	f := tx.inspect()
	defer f.Close()
	if !tx.expected(f) {
		if tx.putBack {
			return "concurrent_change", nil
		}
		return "concurrent_change", tx.keepBefore()
	}
	return "", nil
}

// Each attempt needs fresh admission. Only a busy operation can be retried
// with the existing journal and temporary file.
func (tx *transaction) commitWithRetry() (string, error) {
	j := &tx.j
	for attempt := range 5 {
		if attempt > 0 {
			tx.sleep(200 * time.Millisecond)
		}
		if result := tx.admit(); result != "" {
			return tx.abandon(result)
		}
		if err := tx.event("admitted"); err != nil {
			return "", err
		}
		if err := tx.event("commit"); err == safefile.ErrBusy {
			continue
		} else if err != nil {
			return "", err
		}

		var err error
		switch j.Op {
		case "create":
			err = tx.parent.RenameNoReplace(j.Temp, tx.name)
			if err == safefile.ErrExist {
				return tx.abandon("concurrent_change")
			}
			if err != nil && err != safefile.ErrBusy {
				finished, linkErr := tx.parent.FinishLink(j.Temp, tx.name, j.TempIdentity)
				if linkErr == safefile.ErrBusy {
					continue
				}
				if linkErr != nil {
					return "", errWrite
				}
				if !finished {
					return tx.abandon("write_failed")
				}
				return "", nil
			}
		case "replace":
			err = tx.parent.Rename(j.Temp, tx.name)
		case "delete":
			var removed bool
			removed, err = tx.parent.RemoveIf(tx.name, j.Before.Identity)
			if err == safefile.ErrNotExist || (err == nil && !removed) {
				return tx.abandon("concurrent_change")
			}
		}
		switch err {
		case nil:
			return "", nil
		case safefile.ErrBusy:
			continue
		default:
			return tx.abandon("write_failed")
		}
	}
	return tx.abandon("write_failed")
}

func (tx *transaction) admit() string {
	now := tx.now()
	if tx.grant != nil && aipolicy.RestoreGrantExpired(*tx.grant, now) {
		return string(aipolicy.CodeGrantExpired)
	}
	if aipolicy.Expired(tx.v, now) {
		tx.writeOK = false
		if tx.grant != nil {
			return "assignment_changed"
		}
		return "out_of_date"
	}
	if _, token := tx.readInbox(aipolicy.InboxBundleName); token != tx.token {
		if tx.restarts < 2 {
			tx.restarts++
			tx.restart = true
		} else {
			tx.writeOK, tx.halted = false, true
		}
		if tx.grant != nil {
			return "assignment_changed"
		}
		return "out_of_date"
	}
	f := tx.inspect()
	defer f.Close()
	if tx.j.Op == "create" {
		if f.State != safefile.Absent {
			return "concurrent_change"
		}
	} else if f.State != safefile.Regular || f.Identity != tx.j.Before.Identity || f.Version(tx.key) != tx.j.Before.Version {
		return "concurrent_change"
	}
	return ""
}

func (tx *transaction) expected(f *safefile.File) bool {
	if tx.j.Op == "delete" {
		return f.State == safefile.Absent
	}
	return f.State == safefile.Regular && f.Identity == tx.j.TempIdentity &&
		aipolicy.ContentToken(tx.key, f.Data) == aipolicy.ContentToken(tx.key, tx.data)
}

// After a commit, even a failed verification consumes the backup slot.
func (tx *transaction) keepBefore() error {
	tx.state.setNext(tx.id, tx.j.BackupsNext)
	if tx.j.Job != nil {
		tx.recordJob(tx.j.Job.JobID, "concurrent_change", "")
	}
	if err := tx.saveState(true); err != nil {
		return err
	}
	return tx.removeJournal()
}

func (tx *transaction) lostEdit(edited []byte, before *fileRecord) (string, error) {
	slot := tx.j.BackupsNext
	final := (slot + 1) % backupSlots
	tx.j.LostEdit = true
	tx.j.RAfter = before
	tx.j.BackupsNext = final
	if err := tx.saveJournal(&tx.j); err != nil {
		return "", err
	}
	if err := tx.event("lost_edit_journal"); err != nil {
		return "", err
	}
	if tx.backup(slot, edited) != nil {
		return "write_failed", tx.finish("write_failed")
	}
	if err := tx.event("lost_edit_kept"); err != nil {
		return "", err
	}
	// Take a fresh snapshot only if the outer commit is still in place.
	// Put-back admission checks this exact version again.
	f := tx.inspect()
	defer f.Close()
	if tx.expected(f) {
		op := "replace"
		if f.State == safefile.Absent {
			op = "create"
			f = nil
		}
		putBack := tx.transaction(op, f, edited, before, final)
		putBack.j.LostEdit = true
		putBack.putBack = true
		if _, err := putBack.commit(); err != nil {
			return "", err
		}
	}
	return "concurrent_change", tx.finish("concurrent_change")
}

func (tx *transaction) finish(outcome string) error {
	if err := tx.recordJournal(&tx.j, "recorded", outcome, tx.version); err != nil {
		return err
	}
	if err := tx.removeJournal(); err != nil {
		return err
	}
	return tx.event("journal_removed")
}
