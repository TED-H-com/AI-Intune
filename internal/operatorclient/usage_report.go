package operatorclient

import (
	"context"
	"errors"
	"net/url"
	"strconv"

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
	if out.SchemaVersion != store.UsageReportSchemaVersion || !out.From.Before(out.To) ||
		out.Days != days || out.Days > operator.MaxUsageReportDays || !validUsageSources(out.Totals.Claude, out.Totals.OpenClaw) ||
		(machine != "" && len(out.Machines) != 1) {
		return store.UsageReport{}, errUsageResponse
	}
	for _, m := range out.Machines {
		if !validUsageSources(m.Claude, m.OpenClaw) || (m.Receiver != nil && !model.ValidUsageReceiver(m.Receiver.State)) ||
			(machine == "" && m.ByDay != nil) || (machine != "" && (m.MachineID != machine || len(m.ByDay) != days)) {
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
