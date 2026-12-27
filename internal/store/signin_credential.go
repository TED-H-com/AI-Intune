package store

import (
	"encoding/json"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// signinCredential reads the primary account's credential the way health
// does. issue is a state health reports as needing a sign-in: expired beyond
// the renewal grace, failed, or an unreadable agy sign-in. renews is true for
// an expired sign-in still inside that grace, which renews on its next use.
// Only the primary account has a provider credential observation. Use the
// same expiry clock as health, without loading the fleet's refresh history.
// agyPresent is whether the probe found agy, as in state.Facts.
func signinCredential(payload string, now time.Time, agyPresent bool) (issue model.CredStatus, renews bool) {
	var c model.Credential
	if payload == "" || json.Unmarshal([]byte(payload), &c) != nil {
		return "", false
	}
	if c.Provider == "gemini" && c.Source == "" && agyPresent {
		return "", false
	}
	switch c.Status {
	case model.CredExpired:
		_, overdue, inGrace := state.CredGrace(state.CredFact{
			Status: string(c.Status), ExpiresAt: c.ExpiresAt, Lifetime: credLifetime(c),
		}, now)
		if overdue >= 0 && !inGrace {
			return c.Status, false
		}
		return "", true
	case model.CredFailed:
		return c.Status, false
	case model.CredUnknown:
		if c.Source == "agy" {
			return c.Status, false
		}
	}
	return "", false
}

// signinNeeded is the one rule for whether someone needs to sign in to an
// account on a machine: the account is signed out (and not an expired sign-in
// that renews on its next use), its last request failed, or health reports its
// saved sign-in invalid, expired beyond the renewal grace or unreadable. A CLI
// the probe did not find needs a sign-in only for such a saved sign-in. The
// dashboard, the Sign-ins page and its navigation count, the operator API and
// clawctl-hub signins all read it through SigninHost.NeedsSignin.
func signinNeeded(h model.AuthHealth, issue model.CredStatus, renews bool) bool {
	switch {
	case h.NotInstalled:
		return issue != ""
	case h.Status == "ok" || h.Status == "expiring":
		return false
	case issue != "":
		return true
	}
	return h.Status == "failing" || h.Status == "logged_out" && !renews
}

// NeedingSignin lists each machine that needs a sign-in in groups once, in
// the order the groups list them.
func NeedingSignin(groups ...SigninGroup) []SigninHost {
	seen := make(map[string]bool)
	var out []SigninHost
	for _, g := range groups {
		for _, h := range g.Hosts {
			if h.NeedsSignin && !seen[h.MachineID] {
				seen[h.MachineID] = true
				out = append(out, h)
			}
		}
	}
	return out
}
