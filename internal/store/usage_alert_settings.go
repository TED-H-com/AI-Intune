package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
)

const (
	usageSettingsOperation              = "usage-alert-settings:v1"
	AuditUsageAlertSettings AuditAction = "usage-alert-settings"
	UsageAlertTokenMax                  = 1_000_000_000_000
)

type UsageAlertValues struct {
	DayZone           string `json:"day_zone"`
	DailyBudgetTokens *int64 `json:"daily_budget_tokens"`
	Rate15mTokens     *int64 `json:"rate_15m_tokens"`
	StallRuns         int    `json:"stall_runs"`
	StallFailures     int    `json:"stall_failures"`
	StallHours        int    `json:"stall_hours"`
}

type UsageAlertSettings struct {
	UsageAlertValues
	Revision int64 `json:"revision"`
}

type UsageAlertSettingsPreview struct {
	Current       UsageAlertSettings `json:"current"`
	Values        UsageAlertValues   `json:"values"`
	PreviewDigest string             `json:"preview_digest"`
}

type UsageAlertSettingsRequest struct {
	UsageAlertValues
	ExpectedRevision *int64 `json:"expected_revision"`
	PreviewDigest    string `json:"preview_digest"`
	Reason           string `json:"reason"`
	Confirm          string `json:"confirm"`
}

type UsageAlertSettingsResult struct {
	Settings UsageAlertSettings `json:"settings"`
	Replayed bool               `json:"replayed"`
}

var usageZoneName = regexp.MustCompile(`^[A-Za-z0-9_+/-]{1,64}$`)

func ValidUsageDayZone(name string) bool {
	if name == "Local" || !usageZoneName.MatchString(name) {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

func InvalidUsageAlertField(v UsageAlertValues) string {
	invalid := func(n *int64) bool { return n != nil && (*n < 1 || *n > UsageAlertTokenMax) }
	switch {
	case !ValidUsageDayZone(v.DayZone):
		return "day_zone"
	case invalid(v.DailyBudgetTokens):
		return "daily_budget_tokens"
	case invalid(v.Rate15mTokens):
		return "rate_15m_tokens"
	case v.StallRuns < 1 || v.StallRuns > 20:
		return "stall_runs"
	case v.StallFailures < 1 || v.StallFailures > 20:
		return "stall_failures"
	case v.StallHours < 1 || v.StallHours > 168:
		return "stall_hours"
	}
	return ""
}

func (v UsageAlertValues) Equal(other UsageAlertValues) bool {
	same := func(a, b *int64) bool { return a == b || a != nil && b != nil && *a == *b }
	return v.DayZone == other.DayZone && same(v.DailyBudgetTokens, other.DailyBudgetTokens) &&
		same(v.Rate15mTokens, other.Rate15mTokens) && v.StallRuns == other.StallRuns &&
		v.StallFailures == other.StallFailures && v.StallHours == other.StallHours
}

func readUsageAlertSettings(db interface{ QueryRow(string, ...any) *sql.Row }) (UsageAlertSettings, error) {
	var v UsageAlertSettings
	err := db.QueryRow(`SELECT day_zone,daily_budget_tokens,rate_15m_tokens,stall_runs,stall_failures,stall_hours,revision FROM ai_usage_alert_settings WHERE id=1`).Scan(
		&v.DayZone, &v.DailyBudgetTokens, &v.Rate15mTokens, &v.StallRuns, &v.StallFailures, &v.StallHours, &v.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		v.UsageAlertValues = UsageAlertValues{DayZone: "UTC", StallRuns: 3, StallFailures: 3, StallHours: 6}
		return v, nil
	}
	if err == nil && (InvalidUsageAlertField(v.UsageAlertValues) != "" || v.Revision < 0) {
		err = errors.New("invalid usage alert settings")
	}
	return v, err
}

func (s *Store) UsageAlertSettings() (UsageAlertSettings, error) {
	return readUsageAlertSettings(s.rdb)
}

func usageSettingsDigest(current UsageAlertSettings, values UsageAlertValues) string {
	a, _ := json.Marshal(current)
	b, _ := json.Marshal(values)
	return digestOf(usageSettingsOperation + ":" + string(a) + ":" + string(b))
}

func (s *Store) PreviewUsageAlertSettings(values UsageAlertValues) (UsageAlertSettingsPreview, error) {
	if field := InvalidUsageAlertField(values); field != "" {
		return UsageAlertSettingsPreview{}, operatorError("USAGE_ALERT_INVALID", usageFieldDetails[field])
	}
	current, err := s.UsageAlertSettings()
	return UsageAlertSettingsPreview{Current: current, Values: values, PreviewDigest: usageSettingsDigest(current, values)}, err
}

var usageFieldDetails = map[string]string{
	"day_zone":            "Set day_zone to an IANA time zone such as UTC or America/New_York.",
	"daily_budget_tokens": "Set daily_budget_tokens to null or a whole number from 1 to 1000000000000.",
	"rate_15m_tokens":     "Set rate_15m_tokens to null or a whole number from 1 to 1000000000000.",
	"stall_runs":          "Set stall_runs to a whole number from 1 to 20.",
	"stall_failures":      "Set stall_failures to a whole number from 1 to 20.",
	"stall_hours":         "Set stall_hours to a whole number from 1 to 168.",
}

func (s *Store) ApplyUsageAlertSettings(req UsageAlertSettingsRequest, key string, audit AuditEntry) (UsageAlertSettingsResult, error) {
	var out UsageAlertSettingsResult
	reason, err := boundedtext.Reason(req.Reason)
	if err != nil {
		return out, operatorError(OperatorCodeReasonRequired, err.Error())
	}
	req.Reason = reason
	if strings.TrimSpace(key) == "" || len(key) > 200 {
		return out, operatorError(OperatorCodeIdempotencyKeyRequired, "Idempotency-Key required (max 200 bytes)")
	}
	raw, _ := json.Marshal(req)
	digest := digestOf(string(raw))
	audit.Action = AuditUsageAlertSettings
	audit.Subject = "usage-alerts"
	audit.Reason = reason
	audit.IdempotencyKey = key
	audit.RequestDigest = digest
	tx, err := s.beginWrite(context.Background(), "usage_alert_settings")
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	replay, rejected, err := s.policyIdempotency(tx, key, usageSettingsOperation, digest, &audit, func(raw string) (any, error) {
		var r UsageAlertSettingsResult
		e := json.Unmarshal([]byte(raw), &r)
		if e == nil && (InvalidUsageAlertField(r.Settings.UsageAlertValues) != "" || r.Settings.Revision < 0) {
			e = errors.New("invalid cached usage settings")
		}
		r.Replayed = true
		return r, e
	}, "usage alert settings unchanged")
	if err != nil {
		return out, err
	}
	if rejected != nil {
		return out, rejected
	}
	if replay != nil {
		return replay.(UsageAlertSettingsResult), nil
	}
	reject := func(code, detail string) (UsageAlertSettingsResult, error) {
		return out, s.policyReject(tx, key, usageSettingsOperation, digest, &audit, code, detail)
	}
	if field := InvalidUsageAlertField(req.UsageAlertValues); field != "" {
		return reject("USAGE_ALERT_INVALID", usageFieldDetails[field])
	}
	if req.Confirm != "USAGE ALERTS" {
		return reject(OperatorCodeConfirmationMismatch, "Type USAGE ALERTS to confirm.")
	}
	if req.ExpectedRevision == nil {
		return reject(OperatorCodePreconditionRequired, "Set expected_revision from the preview.")
	}
	current, err := readUsageAlertSettings(tx)
	if err != nil {
		return out, err
	}
	if *req.ExpectedRevision != current.Revision {
		return reject(OperatorCodeSettingPolicyConflict, "The usage alert settings changed after your preview. Preview again.")
	}
	if req.PreviewDigest != usageSettingsDigest(current, req.UsageAlertValues) {
		return reject(OperatorCodePreviewStale, "The usage alert preview changed. Preview again.")
	}
	next := current
	if !next.UsageAlertValues.Equal(req.UsageAlertValues) {
		if next.Revision == math.MaxInt64 {
			return reject(OperatorCodeSettingPolicyConflict, "usage alert revision exhausted")
		}
		next.UsageAlertValues = req.UsageAlertValues
		next.Revision++
		if _, err = tx.Exec(`INSERT INTO ai_usage_alert_settings
 (id,day_zone,daily_budget_tokens,rate_15m_tokens,stall_runs,stall_failures,stall_hours,revision)
 VALUES(1,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET day_zone=excluded.day_zone,
 daily_budget_tokens=excluded.daily_budget_tokens,rate_15m_tokens=excluded.rate_15m_tokens,
 stall_runs=excluded.stall_runs,stall_failures=excluded.stall_failures,
 stall_hours=excluded.stall_hours,revision=excluded.revision`, next.DayZone, next.DailyBudgetTokens,
			next.Rate15mTokens, next.StallRuns, next.StallFailures, next.StallHours, next.Revision); err != nil {
			return out, err
		}
	}
	out.Settings = next
	return out, s.policyCommit(tx, key, usageSettingsOperation, digest, &audit, out)
}
