package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func usageReportFixture(t *testing.T) jobsFixture {
	t.Helper()
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id, _, err := st.CreateEnrollTokenFor("Build box", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var b model.UsageBatch
	if err := json.Unmarshal([]byte(usageAPIBody), &b); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RecordUsageBatch(id, b, now); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&hub{store: st}).operatorRoutes(mux)
	return jobsFixture{store: st, mux: mux, machine: enrolled{id: id}}
}

func TestUsageReportAPI(t *testing.T) {
	f := usageReportFixture(t)
	for query, days := range map[string]int{"": 7, "?days=30": 30, "?days=1&machine=" + f.machine.id: 1} {
		rec := reportGet(t, f, "/v1/operator/usage"+query)
		var report store.UsageReport
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &report) != nil ||
			report.Days != days || report.EvaluatedAt != f.store.Now() || report.Zone != "UTC" || len(report.Machines) != 1 ||
			*report.Totals.TotalTokens != 175 || (days == 1 && len(report.Machines[0].ByDay) != 1) || (days != 1 && report.Machines[0].ByDay != nil) {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	refused := func(query string, status int, code, detail string) {
		t.Helper()
		rec := reportGet(t, f, "/v1/operator/usage?"+query)
		var api model.APIError
		if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &api) != nil || api.Code != code || api.Message != detail {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	for _, q := range []string{"days=0", "days=31", "days=07", "days=%207", "days=7&days=7", "days=7&other=x", "machine=", "machine=+m", "machine=m+", "machine=a&machine=b", "days=%zz", ""} {
		refused(q, 400, "BAD_REQUEST", "Check the query parameters.")
	}
	refused("machine=missing", 404, store.OperatorCodeMachineNotFound, "Machine not found.")
	if err := f.store.RetireMachine(f.machine.id, f.store.Now()); err != nil {
		t.Fatal(err)
	}
	refused("machine="+f.machine.id, 404, store.OperatorCodeMachineNotFound, "Machine not found.")
}
