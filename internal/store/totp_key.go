package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A stored authenticator secret is empty, a legacy base32 value, or
// sealedTOTPPrefix followed by base64url(nonce || AES-256-GCM ciphertext) with
// the account ID as associated data. Base32 never contains ':'.
const sealedTOTPPrefix = "v1:"

var (
	ErrTOTPKeyMissing  = errors.New("TOTP key file is missing")
	ErrTOTPKeyUnsafe   = errors.New("TOTP key file is not private")
	ErrTOTPKeyInvalid  = errors.New("TOTP key file does not hold a 32-byte base64 key")
	ErrTOTPKeyMismatch = errors.New("TOTP key file does not open the stored authenticator secrets")

	errTOTPKeyUnconfigured  = errors.New("store: TOTP key is not configured")
	errTOTPSecretUnreadable = errors.New("store: stored authenticator secret does not open with the TOTP key")
)

// TOTPKeyPath is the key file that seals the authenticator secrets of dbPath.
func TOTPKeyPath(dbPath string) string { return dbPath + ".totp.key" }

type totpSealer struct{ aead cipher.AEAD }

func newTOTPSealer(key []byte) (totpSealer, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return totpSealer{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return totpSealer{}, err
	}
	return totpSealer{aead: aead}, nil
}

func (k totpSealer) seal(accountID, secret string) (string, error) {
	if k.aead == nil {
		return "", errTOTPKeyUnconfigured
	}
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealedTOTPPrefix + base64.RawURLEncoding.EncodeToString(k.aead.Seal(nonce, nonce, []byte(secret), []byte(accountID))), nil
}

func (k totpSealer) open(accountID, stored string) (string, error) {
	if k.aead == nil {
		return "", errTOTPKeyUnconfigured
	}
	encoded, ok := strings.CutPrefix(stored, sealedTOTPPrefix)
	if !ok {
		return "", errTOTPSecretUnreadable
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	n := k.aead.NonceSize()
	if err != nil || len(raw) < n+k.aead.Overhead() {
		return "", errTOTPSecretUnreadable
	}
	plain, err := k.aead.Open(nil, raw[:n], raw[n:], []byte(accountID))
	if err != nil {
		return "", errTOTPSecretUnreadable
	}
	return string(plain), nil
}

// TOTPKeyReport says what ConfigureTOTPKey changed. It holds no key material.
type TOTPKeyReport struct {
	Path    string
	Created bool
	Sealed  int
}

type storedTOTPSecret struct {
	accountID, username string
	active              string
	pending             sql.NullString
}

// ConfigureTOTPKey loads the key file of dbPath, or creates it when no stored
// secret is sealed yet, then seals every legacy plaintext secret in one
// transaction. Running it again changes nothing. It refuses a key that does
// not open every sealed secret, so a lost key never turns MFA off.
func (s *Store) ConfigureTOTPKey(dbPath string) (TOTPKeyReport, error) {
	report := TOTPKeyReport{Path: TOTPKeyPath(dbPath)}
	tx, err := s.beginWrite(context.Background(), "seal_totp_secrets")
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	secrets, err := storedTOTPSecretsTx(tx)
	if err != nil {
		return report, err
	}
	key, err := readTOTPKey(report.Path)
	if errors.Is(err, fs.ErrNotExist) {
		var owners []string
		for _, row := range secrets {
			if strings.HasPrefix(row.active, sealedTOTPPrefix) || strings.HasPrefix(row.pending.String, sealedTOTPPrefix) {
				owners = append(owners, row.username)
			}
		}
		if len(owners) > 0 {
			return report, fmt.Errorf("%w at %s, and the authenticator secrets of %s are sealed with it. Put the saved key file back at that path with mode 0600, then start again. %s",
				ErrTOTPKeyMissing, report.Path, strings.Join(owners, ", "), totpResetStep(dbPath))
		}
		key, err = createTOTPKey(report.Path)
		report.Created = err == nil
	}
	if err != nil {
		return report, err
	}
	sealer, err := newTOTPSealer(key)
	if err != nil {
		return report, err
	}
	var unreadable []string
	for _, row := range secrets {
		active, activeChanged, activeOK := sealer.reseal(row.accountID, row.active)
		pending, pendingChanged, pendingOK := sealer.reseal(row.accountID, row.pending.String)
		if !activeOK || !pendingOK {
			unreadable = append(unreadable, row.username)
			continue
		}
		if !activeChanged && !pendingChanged {
			continue
		}
		row.pending.String = pending
		if _, err := tx.Exec(`UPDATE hub_account_mfa SET totp_secret=?,pending_secret=? WHERE account_id=?`, active, row.pending, row.accountID); err != nil {
			return report, err
		}
		report.Sealed++
	}
	if len(unreadable) > 0 {
		return TOTPKeyReport{Path: report.Path}, fmt.Errorf("%w: %s does not open the authenticator secrets of %s. Put back the key file saved with this database, then start again. %s",
			ErrTOTPKeyMismatch, report.Path, strings.Join(unreadable, ", "), totpResetStep(dbPath))
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	s.totpSealer = sealer
	return report, nil
}

// reseal returns the sealed form of one stored value. ok is false when a
// sealed value does not open with this key.
func (k totpSealer) reseal(accountID, stored string) (sealed string, changed, ok bool) {
	switch {
	case stored == "":
		return "", false, true
	case strings.HasPrefix(stored, sealedTOTPPrefix):
		_, err := k.open(accountID, stored)
		return stored, false, err == nil
	default:
		sealed, err := k.seal(accountID, stored)
		return sealed, err == nil, err == nil
	}
}

func totpResetStep(dbPath string) string {
	return fmt.Sprintf("Without it, remove each listed authenticator while the Hub is stopped: clawctl-hub reset-admin-password --db %s --username USER --disable-mfa < password-file", dbPath)
}

func storedTOTPSecretsTx(tx dbTx) ([]storedTOTPSecret, error) {
	rows, err := tx.Query(`SELECT m.account_id,a.username,m.totp_secret,m.pending_secret FROM hub_account_mfa m JOIN hub_accounts a USING(account_id) ORDER BY a.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedTOTPSecret
	for rows.Next() {
		var row storedTOTPSecret
		if err := rows.Scan(&row.accountID, &row.username, &row.active, &row.pending); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func readTOTPKey(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("%w: %s must be a regular file, not a symlink", ErrTOTPKeyUnsafe, path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s must be a regular file", ErrTOTPKeyUnsafe, path)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Geteuid() {
		return nil, fmt.Errorf("%w: %s is owned by uid %d and the Hub runs as uid %d. Give it to the Hub user, then start again: sudo chown %d %s", ErrTOTPKeyUnsafe, path, stat.Uid, os.Geteuid(), os.Geteuid(), path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%w: %s is readable by group or other. Make it private, then start again: chmod 600 %s", ErrTOTPKeyUnsafe, path, path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("%w: %s. Put back the key file saved with this database, then start again", ErrTOTPKeyInvalid, path)
	}
	return key, nil
}

// createTOTPKey writes a new key by rename, so a crash never leaves a partial
// key file at path. The caller holds the database writer lock.
func createTOTPKey(path string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return nil, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return key, d.Sync()
}
