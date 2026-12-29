package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) usageAlertLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			h.sweepUsageAlerts(now)
		}
	}
}

func (h *hub) sweepUsageAlerts(now time.Time) {
	if err := h.store.EvaluateUsageAlerts(now); err != nil {
		log.Printf("usage alert sweep failed: %v", err)
		return
	}
	if h.notifier() == nil {
		return
	}
	items, err := h.store.DueUsageAlerts(now)
	if err != nil {
		log.Printf("usage alert delivery read failed: %v", err)
		return
	}
	for _, item := range items {
		if err := h.sendUsageAlert(item, now); err != nil {
			log.Printf("usage alert delivery failed: %v", err)
		}
	}
}

func usageAlertKind(item store.UsageAlertDelivery) string {
	kind := "usage-" + item.Light + ":" + item.EpisodeID
	if item.Lane == "recovery" {
		kind += ":recovery"
	}
	return kind
}

func (h *hub) sendUsageAlert(item store.UsageAlertDelivery, now time.Time) error {
	kind := usageAlertKind(item)
	stats, err := h.store.NotifyKindStats(kind)
	if err != nil {
		return err
	}
	if stats.HasSuccess {
		return h.store.MarkUsageAlertDelivered(item, stats.LastSuccess)
	}
	if stats.HasAttempt && now.Sub(stats.LastAttempt) < notifyBackoff(int(stats.ConsecutiveFailures)) {
		return nil
	}
	var zone string
	if item.Light == "budget" {
		settings, err := h.store.UsageAlertSettings()
		if err != nil {
			return err
		}
		zone = settings.DayZone
	}
	eligible, err := h.store.UsageAlertDeliveryEligible(item, now)
	if err != nil || !eligible {
		return err
	}
	seq, err := h.store.ReserveUsageAlertDelivery(item.MachineID, item.EpisodeID, item.Lane, now)
	if err != nil || seq == 0 {
		return err
	}
	delivered := h.deliver(kind, usageAlertBody(item, zone, h.publicURL), now)
	return h.store.FinishUsageAlertDelivery(seq, delivered, now)
}

func usageAlertBody(item store.UsageAlertDelivery, zone, baseURL string) string {
	device := findingText(item.MachineID)
	if name := findingText(item.DisplayName); name != "" {
		device = name + " (" + device + ")"
	}
	var body string
	switch item.Light {
	case "budget":
		body = fmt.Sprintf("%s used %d AI tokens on %s (%s). Daily budget: %d.", device, item.Value, item.Subject, zone, item.Threshold)
	case "rate":
		if item.Lane == "recovery" {
			body = fmt.Sprintf("%s AI token rate stayed below 80%% of %d for 30 minutes.", device, item.Threshold)
		} else {
			body = fmt.Sprintf("%s used %d AI tokens in the last 15 minutes. Rate threshold: %d.", device, item.Value, item.Threshold)
		}
	case "stall":
		job := findingText(item.Subject)
		if item.Lane == "recovery" {
			body = fmt.Sprintf("%s OpenClaw job %s succeeded again.", device, job)
		} else {
			body = fmt.Sprintf("%s OpenClaw job %s: the last %d runs used tokens and the last %d failed, with no successful run in %d hours.", device, job, item.Runs, item.Failures, item.Threshold)
		}
	}
	body += "\n"
	if baseURL != "" {
		body += "\u2192 " + baseURL + "/machines/" + url.PathEscape(item.MachineID) + "\n"
	}
	return body
}
