package main

import (
	"context"
	"log"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) sendOfflineAlerts(now time.Time) {
	started := time.Now()
	h.sendOfflineAlertsWithClock(now, func() time.Time { return now.Add(time.Since(started)) })
}

func (h *hub) sendOfflineAlertsWithClock(now time.Time, current func() time.Time) {
	// No configured channel means no reservations and no backlog of stale alerts.
	if h.notifier() == nil {
		return
	}
	items, err := h.store.ClaimOfflineAlerts(now)
	if err != nil {
		log.Printf("offline alert sweep failed: %v", err)
		return
	}
	for _, item := range items {
		sendAt := current()
		eligible, err := h.store.OfflineAlertEligible(item, sendAt)
		if err != nil || !eligible {
			_ = h.store.FinishOfflineAlert(item, false)
			continue
		}
		delivered := h.deliver(item.Kind, offlineAlertBody(item, h.publicURL), sendAt)
		if err := h.store.FinishOfflineAlert(item, delivered); err != nil {
			log.Printf("offline alert delivery latch failed: %v", err)
		}
	}
}

// offlineAlertBody names the device, its machine ID and the outage, and links
// to the device page from the base URL the daily report uses. Without a base
// URL there is no link, as in the daily report.
func offlineAlertBody(item store.OfflineAlertSend, baseURL string) string {
	device := findingText(item.MachineID)
	if name := findingText(item.DisplayName); name != "" {
		device = name + " (" + device + ")"
	}
	body := device + " unreachable"
	switch {
	case item.Recovery:
		body = device + " reporting again (stable for 2 minutes)"
	case !item.UnreachableSince.IsZero():
		body += " since " + item.UnreachableSince.UTC().Format("2006-01-02 15:04 UTC")
	}
	body += "\n"
	if baseURL != "" {
		body += "→ " + baseURL + "/machines/" + url.PathEscape(item.MachineID) + "\n"
	}
	return body
}

// Independent from the daily loop: a failing immediate alert cannot delay the
// scheduled daily report or update its external dead-man stamp.
func (h *hub) offlineAlertLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			h.sendOfflineAlerts(now)
		}
	}
}
