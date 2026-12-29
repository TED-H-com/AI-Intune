package operatorclient

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var errUsageResponse = errors.New("operator client: invalid AI usage response")

func (c *Client) UsageReport(ctx context.Context, machine string, days int) (store.UsageReport, error) {
	var out store.UsageReport
	query := url.Values{}
	if days > 0 {
		query.Set("days", strconv.Itoa(days))
	} else if days == 0 {
		days = operator.DefaultUsageReportDays
	} else {
		return out, store.ErrInvalidUsageReport
	}
	if machine != "" {
		query.Set("machine", machine)
	}
	path := "usage"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	if err := c.aiRead(ctx, path, nil, &out); err != nil {
		if errors.Is(err, errAIResponse) {
			return store.UsageReport{}, errUsageResponse
		}
		return store.UsageReport{}, err
	}
	first, firstErr := time.Parse(time.DateOnly, out.FirstDay)
	last, lastErr := time.Parse(time.DateOnly, out.LastDay)
	if !store.ValidUsageDayZone(out.Zone) || out.SettingsRevision < 0 || firstErr != nil || lastErr != nil || !first.AddDate(0, 0, days-1).Equal(last) ||
		out.SchemaVersion != store.UsageReportSchemaVersion || !out.From.Before(out.To) ||
		out.Days != days || out.Days > operator.MaxUsageReportDays || !validUsageSources(out.Totals.Claude, out.Totals.OpenClaw) ||
		(machine != "" && len(out.Machines) != 1) {
		return store.UsageReport{}, errUsageResponse
	}
	for _, m := range out.Machines {
		if !validUsageLights(m.Lights) || !validUsageSources(m.Claude, m.OpenClaw) || (m.Receiver != nil && !model.ValidUsageReceiver(m.Receiver.State)) ||
			(machine == "" && m.ByDay != nil) || (machine != "" && (m.MachineID != machine || len(m.ByDay) != days || m.ByDay[0].Day != out.LastDay || m.ByDay[days-1].Day != out.FirstDay)) {
			return store.UsageReport{}, errUsageResponse
		}
	}
	return out, nil
}

func validUsageSources(c store.UsageClaude, o store.UsageOpenClaw) bool {
	switch c.State {
	case store.UsageStateData, store.UsageStateNoData, store.UsageStateOff:
	default:
		return false
	}
	switch o.State {
	case store.UsageStateData, store.UsageStateNoData, store.UsageStateNotInstalled, store.UsageStateNotReported:
	default:
		return false
	}
	return (c.State == store.UsageStateData) == (c.Counts != nil) && (o.State == store.UsageStateData) == (o.Counts != nil)
}

func validUsageLights(l store.UsageLights) bool {
	b, r, s := l.Budget, l.Rate, l.Stall
	switch b.State {
	case "off", "within", "over":
	default:
		return false
	}
	switch r.State {
	case "off", "not_enough_data", "below", "high":
	default:
		return false
	}
	if (b.Threshold == nil) != (b.State == "off") || (r.Threshold == nil) != (r.State == "off") ||
		b.TokensToday < 0 || b.TokensToday > store.UsageTotalMax || r.Tokens15m < 0 || r.Tokens15m > store.UsageTotalMax ||
		r.DataMinutes < 0 || r.DataMinutes > 60 {
		return false
	}
	if s.State != "none" && s.State != "suspected" || s.Jobs == nil || (len(s.Jobs) == 0) != (s.State == "none") {
		return false
	}
	for i, name := range s.Jobs {
		if name == "" || i > 0 && s.Jobs[i-1] >= name {
			return false
		}
	}
	return true
}
