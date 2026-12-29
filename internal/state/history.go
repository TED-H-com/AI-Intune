package state

import "github.com/TED-H-com/AI-Intune/internal/phrase"

type durationKind string

const (
	elapsed   durationKind = "elapsed"
	countdown durationKind = "countdown"
	window    durationKind = "window"
	offset    durationKind = "offset"

	dropSuffix phrase.Code = "-"
)

// Keys are zero-based argument positions, counting all verbs. WatchedFor
// grows from the first observation. A future timestamp on another clock
// measures an offset, unlike time remaining until an expected expiry.
type durationArgs map[int]durationKind

var durationRules = map[phrase.Code]struct {
	args    durationArgs
	history phrase.Code // empty keeps this part
}{
	sayOpenClawStalled:        {durationArgs{0: elapsed}, historyOpenClawStalled},
	sayTaskAhead:              {durationArgs{0: offset}, ""},
	sayTaskAgo:                {durationArgs{0: elapsed}, historyTaskAgo},
	sayArtifactStale:          {durationArgs{2: elapsed, 3: window}, historyArtifactStale},
	sayArtifactAhead:          {durationArgs{2: offset}, ""},
	sayArtifactFresh:          {durationArgs{2: elapsed}, historyArtifactFresh},
	sayEventsReported:         {durationArgs{1: window}, ""},
	sayEventsQuiet:            {durationArgs{1: window}, ""},
	sayUnreachable:            {durationArgs{0: elapsed}, historyUnreachable},
	sayUnreachableAt:          {nil, historyUnreachable},
	sayUnreachableSince:       {nil, historyUnreachable},
	sayObservationStale:       {durationArgs{0: elapsed}, historyObservationStale},
	sayCredentialExpiryAhead:  {durationArgs{1: offset}, ""},
	sayCredentialGrace:        {durationArgs{1: elapsed, 2: window, 3: countdown}, historyCredentialGrace},
	sayCredentialGraceWatched: {durationArgs{0: elapsed}, historyCredentialGraceWatched},
	sayCredentialGraceOnce:    {durationArgs{0: elapsed}, historyCredentialGraceOnce},
	sayCredentialExpiredAgo:   {durationArgs{1: elapsed}, sayCredentialExpired},
	sayCredentialStopped:      {durationArgs{0: elapsed}, historyCredentialStopped},
	sayCredentialStoppedOnce:  {durationArgs{0: elapsed}, historyCredentialStoppedOnce},
	sayCredentialNeverRenewed: {durationArgs{0: elapsed}, historyCredentialNeverRenewed},
	sayCredentialPeerAhead:    {durationArgs{0: offset}, ""},
	sayCredentialPeerRecent:   {durationArgs{0: elapsed}, dropSuffix},
	sayCredentialExpiresIn:    {durationArgs{1: countdown}, sayCredentialExpiresSoon},
	sayClockSkew:              {durationArgs{0: offset}, ""},
	sayOnline:                 {durationArgs{0: elapsed}, historyOnline},
	sayOnlineTaskAhead:        {durationArgs{0: offset}, ""},
	sayOnlineTaskAgo:          {durationArgs{0: elapsed}, dropSuffix},
	historyArtifactStale:      {durationArgs{2: window}, ""},
	historyCredentialGrace:    {durationArgs{1: window}, ""},
}

// HistoryParts removes moving amounts from a parsed judge sentence. A span's
// own timestamps tell the reader when the condition held and for how long.
func HistoryParts(parts []phrase.Part) []phrase.Part {
	var out []phrase.Part
	for _, part := range parts {
		rule := durationRules[part.Code]
		switch rule.history {
		case "":
			out = append(out, part)
		case dropSuffix:
			continue
		case historyUnreachable:
			// Neither the last check-in nor the deadline includes a date.
			out = append(out, phrase.P(historyUnreachable))
		default:
			history := phrase.P(rule.history)
			for i, arg := range part.Args {
				if kind := rule.args[i]; kind != elapsed && kind != countdown {
					history.Args = append(history.Args, arg)
				}
			}
			out = append(out, history)
		}
	}
	return out
}

// HistoryReason writes a span's reason in English, preserving unrecognized text.
func HistoryReason(text string) string {
	parts, ok := ParseSentence(text)
	if !ok {
		return text
	}
	return say(HistoryParts(parts)...)
}
