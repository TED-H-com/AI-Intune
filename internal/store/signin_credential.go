package store

import (
	"encoding/json"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// Only the primary account has a provider credential observation. Use the
// same expiry clock as health, without loading the fleet's refresh history.
func savedSigninIssue(payload string, now time.Time) model.CredStatus {
	var c model.Credential
	if payload == "" || json.Unmarshal([]byte(payload), &c) != nil {
		return ""
	}
	switch c.Status {
	case model.CredExpired:
		_, overdue, inGrace := state.CredGrace(state.CredFact{
			Status: string(c.Status), ExpiresAt: c.ExpiresAt, Lifetime: credLifetime(c),
		}, now)
		if overdue >= 0 && !inGrace {
			return c.Status
		}
	case model.CredFailed:
		return c.Status
	case model.CredUnknown:
		if c.Source == "agy" {
			return c.Status
		}
	}
	return ""
}
