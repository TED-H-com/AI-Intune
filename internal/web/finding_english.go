package web

import (
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// FindingEvidenceEnglish renders the evidence line from Attention in UTC.
func FindingEvidenceEnglish(item store.FindingItem) string {
	utc := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		at := t.UTC()
		return &at
	}
	item.AbsentSince = utc(item.AbsentSince)
	item.ClearsAfter = utc(item.ClearsAfter)
	item.LastContactAt = utc(item.LastContactAt)
	evidence := attentionRow{FindingItem: item}.Evidence()
	if evidence == nil {
		return ""
	}
	text, _ := evidence.render(navigationLocaleEnglish)
	return text
}

func findingCurrentState(item store.FindingItem) displayText {
	switch {
	case item.Status == "unavailable":
		return localized("attention.unavailable", item.ItemID)
	case item.Resolution == "retired":
		return localized("attention.device_retired")
	case item.Status == "resolved":
		return localized("attention.resolved")
	case item.Decision != nil:
		d := item.Decision
		until := d.Until.UTC().Format(attentionTime)
		// The operator API includes the deadline but no actor or decision time.
		if d.ActorName == "" || d.DecidedAt.IsZero() {
			if d.Decision == "deferred" {
				return localized("attention.defer_deadline", until)
			}
			return localized("attention.ack_deadline", until)
		}
		key := "attention.ack_until"
		if d.Decision == "deferred" {
			key = "attention.defer_until"
		}
		return localized(key, until, verbatimText(d.ActorName), d.DecidedAt.UTC().Format(attentionTime))
	default:
		return localized("attention.needs")
	}
}

// FindingCurrentStateEnglish renders a selected item's state after a refusal.
func FindingCurrentStateEnglish(item store.FindingItem) string {
	text, _ := findingCurrentState(item).render(navigationLocaleEnglish)
	return text
}
