package store

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/totp"
)

func testTOTPSealer(t *testing.T) totpSealer {
	t.Helper()
	sealer, err := newTOTPSealer(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return sealer
}

func TestTOTPSealerBindsSecretToAccount(t *testing.T) {
	sealer := testTOTPSealer(t)
	const secret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	sealed, err := sealer.seal("account-a", secret)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, sealedTOTPPrefix) || strings.Contains(sealed, secret) {
		t.Fatalf("sealed value %q", sealed)
	}
	if got, err := sealer.open("account-a", sealed); err != nil || got != secret {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	if again, _ := sealer.seal("account-a", secret); again == sealed {
		t.Fatal("two seals of one secret share a nonce")
	}
	if _, err := sealer.open("account-b", sealed); !errors.Is(err, errTOTPSecretUnreadable) {
		t.Fatalf("other account opened the secret: %v", err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(sealed, sealedTOTPPrefix))
	raw[len(raw)-1] ^= 1
	tampered := sealedTOTPPrefix + base64.RawURLEncoding.EncodeToString(raw)
	if _, err := sealer.open("account-a", tampered); !errors.Is(err, errTOTPSecretUnreadable) {
		t.Fatalf("tampered secret opened: %v", err)
	}
	if _, err := sealer.open("account-a", secret); !errors.Is(err, errTOTPSecretUnreadable) {
		t.Fatalf("plaintext opened as sealed: %v", err)
	}
	if _, err := (totpSealer{}).seal("account-a", secret); !errors.Is(err, errTOTPKeyUnconfigured) {
		t.Fatalf("seal without key: %v", err)
	}
}

type totpKeyFixture struct {
	dbPath, keyPath string
	alice, bob      HubAccount
	secret          string
}

// newPlaintextTOTPFixture writes the rows an earlier Hub left: alice has an
// enabled plaintext authenticator, bob a plaintext pending enrollment.
func newPlaintextTOTPFixture(t *testing.T) totpKeyFixture {
	t.Helper()
	fastAccountHashes(t)
	f := totpKeyFixture{dbPath: filepath.Join(t.TempDir(), "hub.db"), secret: "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"}
	f.keyPath = TOTPKeyPath(f.dbPath)
	s := openTOTPStore(t, f.dbPath)
	var err error
	if f.alice, err = s.CreateFirstAdmin("alice", testAdminPassword); err != nil {
		t.Fatal(err)
	}
	if err = s.MutateHubUser("created", "bob", "", testAdminPassword, f.alice.AccountID); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow(`SELECT account_id FROM hub_accounts WHERE username='bob'`).Scan(&f.bob.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`INSERT INTO hub_account_mfa(account_id,totp_secret,enabled_at,last_used_step,pending_secret) VALUES (?,?,?,0,NULL),(?,'',NULL,0,?)`,
		f.alice.AccountID, f.secret, fmtTime(time.Now()), f.bob.AccountID, "KRSXG5CTMVRXEZLUKRSXG5CTMVRXEZLU"); err != nil {
		t.Fatal(err)
	}
	return f
}

func openTOTPStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func storedTOTPValues(t *testing.T, s *Store) map[string]string {
	t.Helper()
	rows, err := s.db.Query(`SELECT account_id,totp_secret,COALESCE(pending_secret,'') FROM hub_account_mfa`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, active, pending string
		if err := rows.Scan(&id, &active, &pending); err != nil {
			t.Fatal(err)
		}
		out[id] = active + "|" + pending
	}
	return out
}

func TestConfigureTOTPKeySealsPlaintextSecretsOnce(t *testing.T) {
	f := newPlaintextTOTPFixture(t)
	s := openTOTPStore(t, f.dbPath)
	report, err := s.ConfigureTOTPKey(f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if report != (TOTPKeyReport{Path: f.keyPath, Created: true, Sealed: 2}) {
		t.Fatalf("first start = %+v", report)
	}
	info, err := os.Stat(f.keyPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v, %v", info, err)
	}
	first := storedTOTPValues(t, s)
	for id, value := range first {
		for _, part := range strings.Split(value, "|") {
			if part != "" && !strings.HasPrefix(part, sealedTOTPPrefix) {
				t.Fatalf("account %s still stores %q", id, part)
			}
		}
	}
	if strings.Contains(first[f.alice.AccountID], f.secret) {
		t.Fatal("sealed value contains the plaintext secret")
	}
	code, _ := totp.Code(f.secret, time.Now().Unix()/30)
	if err := s.VerifySecondFactor(f.alice.AccountID, "192.0.2.1", code); err != nil {
		t.Fatalf("migrated authenticator rejected its code: %v", err)
	}
	s.Close()

	s = openTOTPStore(t, f.dbPath)
	report, err = s.ConfigureTOTPKey(f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if report != (TOTPKeyReport{Path: f.keyPath}) {
		t.Fatalf("second start = %+v", report)
	}
	second := storedTOTPValues(t, s)
	for id := range first {
		if first[id] != second[id] {
			t.Fatalf("second start rewrote account %s", id)
		}
	}
}

func TestConfigureTOTPKeyRefusesMissingKey(t *testing.T) {
	f := newPlaintextTOTPFixture(t)
	s := openTOTPStore(t, f.dbPath)
	if _, err := s.ConfigureTOTPKey(f.dbPath); err != nil {
		t.Fatal(err)
	}
	before := storedTOTPValues(t, s)
	s.Close()
	if err := os.Remove(f.keyPath); err != nil {
		t.Fatal(err)
	}

	s = openTOTPStore(t, f.dbPath)
	_, err := s.ConfigureTOTPKey(f.dbPath)
	if !errors.Is(err, ErrTOTPKeyMissing) {
		t.Fatalf("missing key = %v", err)
	}
	for _, want := range []string{f.keyPath, "alice, bob", "reset-admin-password --db " + f.dbPath} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
	if _, statErr := os.Stat(f.keyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("a replacement key was created: %v", statErr)
	}
	code, _ := totp.Code(f.secret, time.Now().Unix()/30)
	if err := s.VerifySecondFactor(f.alice.AccountID, "192.0.2.1", code); err == nil || errors.Is(err, ErrAccountAuth) {
		t.Fatalf("second factor without a key = %v", err)
	}
	if after := storedTOTPValues(t, s); len(after) != len(before) || after[f.alice.AccountID] != before[f.alice.AccountID] {
		t.Fatal("refused start changed the stored secrets")
	}

	// The recovery step that the error names works without the key, and the
	// next start then creates a new one.
	for _, username := range []string{"alice", "bob"} {
		if err := s.DisableAdminMFA(username); err != nil {
			t.Fatalf("disable MFA for %s: %v", username, err)
		}
	}
	report, err := s.ConfigureTOTPKey(f.dbPath)
	if err != nil || !report.Created || report.Sealed != 0 {
		t.Fatalf("start after recovery = %+v, %v", report, err)
	}
}

func TestConfigureTOTPKeyRefusesUnsafeOrForeignKey(t *testing.T) {
	f := newPlaintextTOTPFixture(t)
	s := openTOTPStore(t, f.dbPath)
	if _, err := s.ConfigureTOTPKey(f.dbPath); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(f.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	cases := []struct {
		name    string
		prepare func(t *testing.T)
		want    error
		names   string
	}{
		{"group readable", func(t *testing.T) { mustChmod(t, f.keyPath, 0o640) }, ErrTOTPKeyUnsafe, "chmod 600 " + f.keyPath},
		{"symlink", func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "key")
			if err := os.WriteFile(target, original, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(f.keyPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, f.keyPath); err != nil {
				t.Fatal(err)
			}
		}, ErrTOTPKeyUnsafe, f.keyPath},
		{"not a key", func(t *testing.T) { writeKeyFile(t, f.keyPath, "short\n") }, ErrTOTPKeyInvalid, f.keyPath},
		{"another key", func(t *testing.T) {
			writeKeyFile(t, f.keyPath, base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n")
		}, ErrTOTPKeyMismatch, "alice, bob"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.prepare(t)
			t.Cleanup(func() { writeKeyFile(t, f.keyPath, string(original)) })
			s := openTOTPStore(t, f.dbPath)
			_, err := s.ConfigureTOTPKey(f.dbPath)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("ConfigureTOTPKey = %v, want %v naming %q", err, tc.want, tc.names)
			}
		})
	}
}

func TestMovedSealedSecretDoesNotVerifyForAnotherAccount(t *testing.T) {
	f := newPlaintextTOTPFixture(t)
	s := openTOTPStore(t, f.dbPath)
	if _, err := s.ConfigureTOTPKey(f.dbPath); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE hub_account_mfa SET totp_secret=(SELECT totp_secret FROM hub_account_mfa WHERE account_id=?),pending_secret=NULL,enabled_at=? WHERE account_id=?`,
		f.alice.AccountID, fmtTime(time.Now()), f.bob.AccountID); err != nil {
		t.Fatal(err)
	}
	code, _ := totp.Code(f.secret, time.Now().Unix()/30)
	if err := s.VerifySecondFactor(f.bob.AccountID, "192.0.2.1", code); err == nil {
		t.Fatal("bob passed MFA with alice's sealed secret")
	}
	s.Close()
	s = openTOTPStore(t, f.dbPath)
	if _, err := s.ConfigureTOTPKey(f.dbPath); !errors.Is(err, ErrTOTPKeyMismatch) || !strings.Contains(err.Error(), "of bob.") {
		t.Fatalf("restart with a moved secret = %v", err)
	}
}

func mustChmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func writeKeyFile(t *testing.T, path, content string) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
