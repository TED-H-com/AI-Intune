package operatorclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func usageResponse() store.UsageReport {
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	c := store.UsageClaude{State: "data", Counts: &store.UsageClaudeCounts{LastWindow: now}}
	o := store.UsageOpenClaw{State: "no_data"}
	n := int64(0)
	return store.UsageReport{SchemaVersion: 1, Zone: "UTC", EvaluatedAt: now, Days: 1, From: to.AddDate(0, 0, -1), To: to,
		Machines: []store.UsageMachine{{MachineID: "m+1", Receiver: &store.UsageReceiver{State: "listening", ReportedAt: now}, Claude: c, OpenClaw: o, Partial: true, TotalTokens: &n,
			ByDay: []store.UsageDay{{Day: "2026-12-29", Claude: c.Counts, TotalTokens: &n}}}},
		Totals: store.UsageTotals{Claude: c, OpenClaw: o, Partial: true, TotalTokens: &n}}
}

func TestUsageReportClient(t *testing.T) {
	body := usageResponse()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/v1/operator/usage?days=1&machine=m%2B1" {
			t.Errorf("request %s", r.RequestURI)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	got, err := operatorClientForServer(t, server).UsageReport(t.Context(), "m+1", 1)
	if err != nil || !reflect.DeepEqual(got, body) {
		t.Fatalf("read %+v %v", got, err)
	}
	fleet := usageResponse()
	fleet.Days = 7
	fleet.From = fleet.To.AddDate(0, 0, -7)
	fleet.Machines[0].ByDay = nil
	if _, err := complianceClientServer(t, fleet).UsageReport(t.Context(), "", 0); err != nil {
		t.Fatal(err)
	}
}

func TestUsageReportClientRefusals(t *testing.T) {
	for name, change := range map[string]func(*store.UsageReport){
		"version":         func(r *store.UsageReport) { r.SchemaVersion++ },
		"period":          func(r *store.UsageReport) { r.From = r.To },
		"days":            func(r *store.UsageReport) { r.Days = 7 },
		"claude state":    func(r *store.UsageReport) { r.Machines[0].Claude = store.UsageClaude{State: "not_installed"} },
		"openclaw state":  func(r *store.UsageReport) { r.Machines[0].OpenClaw.State = "off" },
		"claude counts":   func(r *store.UsageReport) { r.Machines[0].Claude.State = "no_data" },
		"openclaw counts": func(r *store.UsageReport) { r.Machines[0].OpenClaw.Counts = &store.UsageOpenClawCounts{} },
		"missing counts":  func(r *store.UsageReport) { r.Machines[0].Claude.Counts = nil },
		"totals":          func(r *store.UsageReport) { r.Totals.OpenClaw.State = "data" },
		"receiver":        func(r *store.UsageReport) { r.Machines[0].Receiver.State = "other" },
		"absent":          func(r *store.UsageReport) { r.Machines[0].ByDay = nil },
		"length":          func(r *store.UsageReport) { r.Machines[0].ByDay = make([]store.UsageDay, 2) },
		"machine":         func(r *store.UsageReport) { r.Machines[0].MachineID = "other" },
		"empty":           func(r *store.UsageReport) { r.Machines = []store.UsageMachine{} },
		"many":            func(r *store.UsageReport) { r.Machines = append(r.Machines, r.Machines[0]) },
	} {
		r := usageResponse()
		change(&r)
		if _, err := complianceClientServer(t, r).UsageReport(t.Context(), "m+1", 1); !errors.Is(err, errUsageResponse) {
			t.Errorf("%s: %v", name, err)
		}
	}
	fleet := usageResponse()
	fleet.Machines[0].ByDay = nil
	raw, err := json.Marshal(fleet)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []any{
		usageResponse(),
		json.RawMessage(strings.Replace(string(raw), "{", `{"extra":true,`, 1)),
		json.RawMessage(strings.Replace(string(raw), `"machine_id"`, `"by_day":null,"machine_id"`, 1)),
		json.RawMessage(strings.Replace(string(raw), `"machine_id"`, `"by_day":[],"machine_id"`, 1)),
		json.RawMessage(strings.Replace(string(raw), `,"counts":null`, "", 1)),
	} {
		if _, err := complianceClientServer(t, body).UsageReport(t.Context(), "", 1); !errors.Is(err, errUsageResponse) {
			t.Errorf("fleet: %v", err)
		}
	}
}
