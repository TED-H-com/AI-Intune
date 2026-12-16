package web

import (
	"strconv"
	"strings"
	"time"
)

// certificateFlagIDs name the flags internal/certificates gives a monitor.
// The flags themselves stay English because the Hub's chat notices use
// them; the console shows these lines instead.
var certificateFlagIDs = map[string]string{
	"stale probe":   "certificates.flag.stale",
	"probe failed":  "certificates.flag.probe_failed",
	"expired":       "certificates.flag.expired",
	"chain invalid": "certificates.flag.chain_invalid",
	"SAN gap":       "certificates.flag.san_gap",
}

// certificateNextActionIDs name the next steps internal/certificates gives.
var certificateNextActionIDs = map[string]string{
	"No action needed; Hub probes hourly.":                                                             "certificates.next.none",
	"Check Hub connectivity, endpoint and TLS listener; request a probe.":                              "certificates.next.connectivity",
	"Ask the owner to renew/reissue with all expected SANs and serve a valid full chain; probe again.": "certificates.next.renew",
}

// certificateFlag says what a certificate flag means. "expires within N
// days" carries its number; a flag this console does not know shows as it
// came.
func certificateFlag(flag string) displayText {
	if n, ok := strings.CutPrefix(flag, "expires within "); ok {
		if n, ok := strings.CutSuffix(n, " days"); ok {
			if days, err := strconv.Atoi(n); err == nil && strconv.Itoa(days) == n {
				return localized("certificates.flag.expires_within", days)
			}
		}
	}
	return codeText(certificateFlagIDs, flag)
}

// certificateTime is a probe time to the minute, in UTC.
func certificateTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") }

var channelKindIDs = map[string]string{
	"discord":  "channels.kind.discord",
	"telegram": "channels.kind.telegram",
	"webhook":  "channels.kind.webhook",
}

var channelStatusIDs = map[string]string{
	"ready":       "channels.status.ready",
	"unavailable": "channels.status.unavailable",
}

var channelAgentIDs = map[string]string{
	"hermes":   "channels.agent.hermes",
	"openclaw": "channels.agent.openclaw",
	"other":    "channels.agent.other",
}

var channelBotStatusIDs = map[string]string{
	"unknown":  "channels.bot_status.unknown",
	"active":   "channels.bot_status.active",
	"disabled": "channels.bot_status.disabled",
}

// unixTime is a time stored as Unix seconds, such as a pending chat
// approval's expiry.
func unixTime(unix int64) time.Time { return time.Unix(unix, 0).UTC() }

func init() {
	code := func(ids map[string]string) func(string) displayText {
		return func(c string) displayText { return codeText(ids, c) }
	}
	funcs["certificateFlag"] = certificateFlag
	funcs["certificateNextAction"] = code(certificateNextActionIDs)
	funcs["certificateTime"] = certificateTime
	funcs["joinWords"] = func(words []string) string { return strings.Join(words, " ") }
	funcs["channelKind"] = code(channelKindIDs)
	funcs["channelStatus"] = code(channelStatusIDs)
	funcs["channelAgent"] = code(channelAgentIDs)
	funcs["channelBotStatus"] = code(channelBotStatusIDs)
	funcs["channelBotKinds"] = func() []string { return []string{"discord", "telegram"} }
	funcs["channelKinds"] = func() []string { return []string{"discord", "telegram", "webhook"} }
	funcs["channelAgents"] = func() []string { return []string{"hermes", "openclaw", "other"} }
	funcs["channelBotStatuses"] = func() []string { return []string{"unknown", "active", "disabled"} }
	funcs["unixTime"] = unixTime
}
