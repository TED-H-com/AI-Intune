package probe

import (
	"context"
	"errors"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAuthHealthFixtures(t *testing.T) {
	home := t.TempDir()
	now := time.Now().UTC()
	write := func(path, body string) {
		t.Helper()
		path = filepath.Join(home, path)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Chmod(path, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(".gemini/antigravity-cli/antigravity-oauth-token", `{"email":"one@example.com","token":{"refresh_token":"synthetic"}}`)
	write(".gemini/antigravity-accounts/acct2-home/.gemini/antigravity-cli/antigravity-oauth-token", `{"email":"two@example.com","token":{"expiry":"2000-01-01T00:00:00Z"}}`)
	write(".gemini/antigravity-accounts/acct8-home/.gemini/antigravity-cli/antigravity-oauth-token", `{malformed`)
	write(".gemini/antigravity-accounts/acct9-home/.gemini/antigravity-cli/antigravity-oauth-token", `{}`)
	write(".config/claude-automation/oauth-token", "sk-ant-oat"+strings.Repeat("Synthetic_", 10))
	write(".grok/auth.json", `{"https://auth.x.ai::fixture":{"expires_at":"`+now.Add(12*time.Hour).Format(time.RFC3339)+`"}}`)
	facts := authHealth(context.Background(), home, now, func(context.Context, string) (string, error) {
		return "✓ Logged in to github.com account example-user (keyring)", nil
	}, hermesUnknown)
	found := map[string]model.AuthHealth{}
	for _, h := range facts {
		key := h.CLI + string(rune('0'+h.Slot))
		found[key] = h
		if strings.Contains(h.Reason, "synthetic") {
			t.Fatal("secret in reason")
		}
	}
	for key, status := range map[string]string{"agy1": "ok", "agy2": "logged_out", "agy8": "unknown", "claude1": "ok", "codex1": "logged_out", "grok1": "expiring", "gh1": "ok"} {
		if found[key].Status != status {
			t.Fatalf("%s: %#v", key, found[key])
		}
	}
	if _, ok := found["agy9"]; ok {
		t.Fatal("unbounded pool")
	}
	if found["agy2"].Account != "two@example.com" || found["gh1"].Account != "example-user" {
		t.Fatal(found)
	}
	facts = authHealth(context.Background(), t.TempDir(), now, func(context.Context, string) (string, error) {
		return "You are not logged into any GitHub hosts", errors.New("exit 1")
	}, hermesUnknown)
	for _, h := range facts {
		if h.CLI == "gh" && h.Status != "logged_out" {
			t.Fatal(h)
		}
	}
}
func TestHealthExpiryAndUnknown(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		status model.CredStatus
		expiry time.Duration
		want   string
	}{{model.CredConfigured, time.Hour, "expiring"}, {model.CredConfigured, 48 * time.Hour, "ok"}, {model.CredExpired, -time.Hour, "logged_out"}, {model.CredUnknown, 0, "unknown"}, {model.CredFailed, 0, "failing"}} {
		exp := now.Add(tc.expiry)
		h := healthFromCredential("codex", 1, model.Credential{Status: tc.status, ExpiresAt: &exp}, now)
		if h.Status != tc.want {
			t.Fatal(h)
		}
	}
}

func TestHealthDistinguishesObservedProviderFailure(t *testing.T) {
	for _, source := range []string{"claude-automation", "agy"} {
		c := model.Credential{Status: model.CredFailed, Source: source, VerificationMethod: model.VerifyFileParse}
		h := healthFromCredential("sample", 1, c, time.Now())
		if h.Status != "unknown" || h.Reason != "Saved sign-in invalid" {
			t.Errorf("%s health = %q, %q", source, h.Status, h.Reason)
		}
	}
	h := healthFromCredential("agy", 1, model.Credential{Status: model.CredFailed, VerificationMethod: model.VerifyLiveRequest, LastError: "secret raw response"}, time.Now())
	if h.Status != "failing" || h.Reason != "Last request failed" {
		t.Fatal(h)
	}
}

func TestAuthHealthSaysWhenGHIsNotInstalled(t *testing.T) {
	now := time.Now().UTC()
	gh := func(facts []model.AuthHealth) model.AuthHealth {
		t.Helper()
		for _, h := range facts {
			if h.CLI == "gh" {
				return h
			}
		}
		t.Fatal("no gh row")
		return model.AuthHealth{}
	}
	missing := gh(authHealth(context.Background(), t.TempDir(), now, func(context.Context, string) (string, error) {
		return "", exec.ErrNotFound
	}, hermesUnknown))
	if !missing.NotInstalled || missing.Status != "unknown" || missing.Reason != "GitHub CLI (gh) is not installed" {
		t.Fatalf("gh not on the machine: %#v", missing)
	}
	for name, run := range map[string]func(context.Context, string) (string, error){
		"signed out": func(context.Context, string) (string, error) {
			return "You are not logged into any GitHub hosts", errors.New("exit 1")
		},
		"unchecked": func(context.Context, string) (string, error) { return "", errGHUnchecked },
		"timeout":   func(context.Context, string) (string, error) { return "", context.DeadlineExceeded },
	} {
		if h := gh(authHealth(context.Background(), t.TempDir(), now, run, hermesUnknown)); h.NotInstalled {
			t.Fatalf("%s: gh reads as not installed: %#v", name, h)
		}
	}
}

func hermesUnknown(context.Context, string) presence { return presenceUnknown }

func TestAuthHealthSaysWhenHermesIsNotInstalled(t *testing.T) {
	now := time.Now().UTC()
	signedIn := func(context.Context, string) (string, error) {
		return "✓ Logged in to github.com account example-user (keyring)", nil
	}
	hermesRow := func(p presence) model.AuthHealth {
		t.Helper()
		for _, h := range authHealth(context.Background(), t.TempDir(), now, signedIn,
			func(context.Context, string) presence { return p }) {
			if h.CLI == "hermes-openai-codex" {
				return h
			}
		}
		t.Fatal("no Hermes row")
		return model.AuthHealth{}
	}
	if h := hermesRow(presenceAbsent); !h.NotInstalled || h.Status != "unknown" || h.Reason != "Hermes Agent is not installed" {
		t.Fatalf("Hermes not on the machine: %#v", h)
	}
	for name, p := range map[string]presence{"found": presenceFound, "unknown": presenceUnknown} {
		h := hermesRow(p)
		if h.NotInstalled || h.Status != "unknown" || h.Reason != "Hermes provider status is unavailable; sign-in is not supported from the Hub" {
			t.Fatalf("%s: %#v", name, h)
		}
	}
}

func TestHermesPresenceFromNeedsEveryPlaceRead(t *testing.T) {
	missing := &fs.PathError{Op: "lstat", Path: "/home/u/.hermes", Err: fs.ErrNotExist}
	denied := &fs.PathError{Op: "lstat", Path: "/home/u/.hermes", Err: fs.ErrPermission}
	unit := func(name string, present, measured bool) model.Unit {
		return model.Unit{Name: name, Present: present, Measured: measured}
	}
	gone := []model.Unit{unit("clawctl-hermes.service", false, true), unit("hermes-gateway.service", false, true)}
	for _, tc := range []struct {
		name    string
		goos    string
		homeErr error
		onPath  bool
		units   []model.Unit
		want    presence
	}{
		{"home folder", "linux", nil, false, nil, presenceFound},
		{"command on the search path", "linux", missing, true, nil, presenceFound},
		{"managed unit", "linux", missing, false, []model.Unit{unit("clawctl-hermes.service", true, true), gone[1]}, presenceFound},
		{"gateway unit", "linux", missing, false, []model.Unit{gone[0], unit("hermes-gateway.service", true, true)}, presenceFound},
		{"no trace on Linux", "linux", missing, false, gone, presenceAbsent},
		{"no trace on a Mac", "darwin", missing, false, nil, presenceAbsent},
		{"systemctl did not answer", "linux", missing, false, []model.Unit{gone[0], unit("hermes-gateway.service", false, false)}, presenceUnknown},
		{"units not read", "linux", missing, false, nil, presenceUnknown},
		{"home folder unreadable", "linux", denied, false, gone, presenceUnknown},
		{"Windows", "windows", missing, false, nil, presenceUnknown},
	} {
		if got := hermesPresenceFrom(tc.goos, tc.homeErr, tc.onPath, tc.units); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestHermesPresenceFindsItsHomeAndCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Agent does not look for Hermes on Windows")
	}
	home := t.TempDir()
	if e := os.Mkdir(filepath.Join(home, ".hermes"), 0o700); e != nil {
		t.Fatal(e)
	}
	if got := hermesPresence(context.Background(), home); got != presenceFound {
		t.Fatalf("~/.hermes: got %d", got)
	}
	home = t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if e := os.MkdirAll(bin, 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(bin, "hermes"), []byte("#!/bin/sh\n"), 0o700); e != nil {
		t.Fatal(e)
	}
	if got := hermesPresence(context.Background(), home); got != presenceFound {
		t.Fatalf("~/.local/bin/hermes: got %d", got)
	}
}
