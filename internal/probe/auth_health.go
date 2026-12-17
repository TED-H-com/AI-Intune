package probe

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

// AuthHealth reuses credential parsing; no token values are added to observations.
func AuthHealth(ctx context.Context, home string, now time.Time) []model.AuthHealth {
	return authHealth(ctx, home, now, ghAuthStatus, hermesPresence)
}

func authHealth(ctx context.Context, home string, now time.Time, gh func(context.Context, string) (string, error),
	hermes func(context.Context, string) presence) []model.AuthHealth {
	out := []model.AuthHealth{}
	for _, p := range []struct {
		name string
		cred func(string, time.Time) model.Credential
	}{{"codex", codexCred}, {"claude", claudeCred}, {"grok", grokCred}, {"agy", geminiCred}} {
		h := healthFromCredential(p.name, 1, p.cred(home, now), now)
		h.Account = authAccount(home, p.name)
		out = append(out, h)
	}
	for slot := 2; slot <= 8; slot++ {
		h := filepath.Join(home, ".gemini", "antigravity-accounts", "acct"+string(rune('0'+slot))+"-home")
		// Never follow an account-home symlink outside the supported pool.
		if st, e := os.Lstat(h); e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
			health := healthFromCredential("agy", slot, geminiCred(h, now), now)
			health.Account = authAccount(h, "agy")
			out = append(out, health)
		}
	}
	status := model.AuthHealth{CLI: "gh", Slot: 1, Status: "unknown", Reason: "GitHub sign-in could not be checked"}
	text, err := gh(ctx, home)
	if m := ghLogin.FindStringSubmatch(text); len(m) > 1 {
		status.Account = m[1]
	}
	if errors.Is(err, exec.ErrNotFound) {
		// Not installed is still unknown to a Hub that predates NotInstalled,
		// so an older Hub neither counts it nor offers a sign-in.
		status.Reason = "GitHub CLI (gh) is not installed"
		status.NotInstalled = true
	} else if err == nil && status.Account != "" {
		status.Status = "ok"
		status.Reason = "GitHub reports signed in"
	} else if strings.Contains(text, "not logged") || strings.Contains(text, "token") && strings.Contains(text, "invalid") {
		status.Status = "logged_out"
		status.Reason = "GitHub reports signed out"
	}
	out = append(out, status)
	// No documented, stable Hermes auth-store schema is present in this tree.
	hermesRow := model.AuthHealth{CLI: "hermes-openai-codex", Slot: 1, Status: "unknown", Reason: "Hermes provider status is unavailable; sign-in is not supported from the Hub"}
	if hermes(ctx, home) == presenceAbsent {
		hermesRow.Reason = "Hermes Agent is not installed"
		hermesRow.NotInstalled = true
	}
	out = append(out, hermesRow)
	return out
}

// presence is whether a program is on the machine, as far as the Agent can
// tell. Unknown is never reported as absent.
type presence int

const (
	presenceUnknown presence = iota
	presenceFound
	presenceAbsent
)

// hermesUnits are the systemd user units Hermes Agent runs under: AI-Intune's
// managed image and the gateway Hermes installs for itself.
var hermesUnits = []string{"clawctl-hermes.service", "hermes-gateway.service"}

// hermesPresence looks for any trace of Hermes Agent: its home folder
// ~/.hermes, a hermes command where a person's login shell or the Agent
// would find one, or (on Linux) either of its systemd units.
func hermesPresence(ctx context.Context, home string) presence {
	if runtime.GOOS == "windows" || home == "" {
		// lookPathIn reads Unix permission bits, so it cannot rule out a
		// hermes.exe, and Windows has no systemd units to read.
		return presenceUnknown
	}
	_, homeErr := os.Lstat(filepath.Join(home, ".hermes"))
	dirs := append([]string{filepath.Join(home, ".local", "bin")}, cachedLoginSearchPath(ctx).Dirs...)
	dirs = append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
	_, onPath := lookPathIn(dirs, "hermes")
	var units []model.Unit
	if runtime.GOOS == "linux" && homeErr != nil && !onPath {
		units = collectUnits(ctx, hermesUnits)
	}
	return hermesPresenceFrom(runtime.GOOS, homeErr, onPath, units)
}

// hermesPresenceFrom decides from what hermesPresence read. Hermes is absent
// only when nothing of it was found and every place was actually read: a
// home folder that could not be checked, or a unit systemctl did not answer
// for, leaves it unknown.
func hermesPresenceFrom(goos string, homeErr error, onPath bool, units []model.Unit) presence {
	if homeErr == nil || onPath {
		return presenceFound
	}
	if !errors.Is(homeErr, fs.ErrNotExist) {
		return presenceUnknown
	}
	switch goos {
	case "darwin":
		// No systemd; Hermes on a Mac runs from its own command and home.
		return presenceAbsent
	case "linux":
		if len(units) != len(hermesUnits) {
			return presenceUnknown
		}
		for _, u := range units {
			if u.Present {
				return presenceFound
			}
			if !u.Measured {
				return presenceUnknown
			}
		}
		return presenceAbsent
	}
	return presenceUnknown
}

var errGHUnchecked = errors.New("gh was not looked for on this system")

var ghLogin = regexp.MustCompile(`Logged in to github\.com account ([A-Za-z0-9-]{1,39})`)

func ghAuthStatus(ctx context.Context, home string) (string, error) {
	// Look where a person's login shell looks too, as the CLI reads do, so a
	// gh that only the login PATH reaches is not reported as not installed.
	login := cachedLoginSearchPath(ctx).Dirs
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dirs := append([]string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".grok", "bin")}, login...)
	dirs = append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
	binary, ok := lookPathIn(dirs, "gh")
	if !ok {
		if runtime.GOOS == "windows" {
			// lookPathIn reads Unix permission bits and finds no gh.exe, so
			// a miss on Windows says nothing about whether gh is installed.
			return "", errGHUnchecked
		}
		return "", exec.ErrNotFound
	}
	cmd := processenv.CommandContext(ctx, binary, "auth", "status", "--hostname", "github.com")
	cmd.Env = append(cmd.Env, "HOME="+home, "GH_PROMPT_DISABLED=1")
	// status never requests --show-token; cap even a broken CLI's output.
	b := &authStatusBuffer{}
	cmd.Stdout = b
	cmd.Stderr = b
	err := cmd.Run()
	return b.text, err
}

type authStatusBuffer struct{ text string }

func (b *authStatusBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.text) < 8192 {
		left := 8192 - len(b.text)
		if len(p) > left {
			p = p[:left]
		}
		b.text += string(p)
	}
	return n, nil
}
func healthFromCredential(cli string, slot int, c model.Credential, now time.Time) model.AuthHealth {
	h := model.AuthHealth{CLI: cli, Slot: slot, Status: "unknown", Reason: "Local sign-in status is unknown", ExpiresAt: c.ExpiresAt, LastSuccessAt: c.VerifiedAt}
	switch c.Status {
	case model.CredConfigured:
		h.Status = "ok"
		h.Reason = "Local sign-in file is configured; provider access has not been tested"
	case model.CredAbsent, model.CredExpired:
		h.Status = "logged_out"
		h.Reason = "Sign-in is missing or expired"
	case model.CredFailed:
		h.Status = "unknown"
		h.Reason = "Sign-in file could not be safely read"
		if c.VerificationMethod == model.VerifyLiveRequest {
			h.Status, h.Reason = "failing", "Recent provider request failed"
		}
	}
	if h.Status == "ok" && c.ExpiresAt != nil && c.ExpiresAt.Before(now.Add(24*time.Hour)) {
		h.Status = "expiring"
		h.Reason = "Local sign-in expires within 24 hours"
	}
	return h
}

// Only explicitly named plain metadata fields are inspected. JWTs are never
// decoded for identity; the existing Codex expiry parser remains unchanged.
func authAccount(home, cli string) string {
	paths := map[string]string{"agy": filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"), "codex": filepath.Join(home, ".codex", "codex-accounts.json"), "claude": filepath.Join(home, ".claude.json"), "grok": filepath.Join(home, ".grok", "auth.json")}
	b, _, _ := privateCredential(cli, "metadata", paths[cli], false)
	if b == nil {
		return ""
	}
	var doc struct {
		Email           string `json:"email"`
		Login           string `json:"login"`
		ActiveAccountID string `json:"activeAccountId"`
		User            struct {
			Email string `json:"email"`
		} `json:"user"`
		OAuth struct {
			Email string `json:"emailAddress"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return ""
	}
	for _, v := range []string{doc.Email, doc.User.Email, doc.OAuth.Email, doc.ActiveAccountID} {
		if plainEmail.MatchString(v) {
			return v
		}
	}
	return ""
}

var plainEmail = regexp.MustCompile(`^[A-Za-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]{1,64}@[A-Za-z0-9.-]{1,189}$`)
