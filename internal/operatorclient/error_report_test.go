package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestErrorReportClient(t *testing.T) {
	for _, tc := range []struct {
		name, cache, body string
		ok                bool
	}{
		{"empty", "no-store", `{"rows":[],"more":false}`, true},
		{"cacheable", "public", `{"rows":[],"more":false}`, false},
		{"unknown", "no-store", `{"rows":[],"more":false,"extra":1}`, false},
		{"missing", "no-store", `{"rows":[]}`, false},
		{"false cap", "no-store", `{"rows":[],"more":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/operator/error-records/summary" || r.URL.Query().Get("component") != "a&x" || r.URL.Query().Get("since") != "30d" || r.URL.Query().Get("machine") != "sample-1" {
					t.Error("request filters")
				}
				w.Header().Set("Cache-Control", tc.cache)
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(tc.body))
			}))
			defer server.Close()
			_, err := operatorClientForServer(t, server).ErrorSummary(t.Context(), operator.ErrorReportRequest{Since: "30d", Machine: "sample-1", Component: "a&x"})
			if (err == nil) != tc.ok {
				t.Errorf("response validation %v", err)
			}
		})
	}
}

func TestErrorReportClientRejectsUnsafeText(t *testing.T) {
	label := operator.EvidenceText{Text: "agent", Bytes: 5, MaxBytes: operator.ErrorLabelBytes, Issues: []string{}}
	row := operator.ErrorDeviceRow{Device: operator.ErrorDevice{MachineID: "sample-1", Name: label, State: "active"}, Component: label, Records: 1, Occurrences: 1, LastReceipt: "2026-01-01T00:00:00Z"}
	row.Component.Text = "a\u202eb"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(operator.ErrorDevices{Rows: []operator.ErrorDeviceRow{row}})
	}))
	defer server.Close()
	if _, err := operatorClientForServer(t, server).ErrorDevices(t.Context(), operator.ErrorReportRequest{}); err == nil {
		t.Fatal("accepted bidi control")
	}
}

func TestErrorReportClientEnabledIndex(t *testing.T) {
	index, err := operator.ReportIndexFor(store.DefaultRetention(), time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := complianceClientServer(t, index).Reports(t.Context())
	if err != nil || got.Total != len(operator.ReportKinds(true)) {
		t.Fatal("enabled index", err)
	}
}

func TestErrorReportClientLegacyMarker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marked bool
		link   string
		valid  bool
	}{
		{"unlinked", true, "", true},
		{"unmarked", false, "", false},
		{"linked", true, "/reports/errors/records?fingerprint=x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := operator.ErrorSummaryRow{
				Fingerprint:        operator.EvidenceText{Text: "sample…", Bytes: 129, MaxBytes: operator.ErrorLabelBytes, Truncated: true, Issues: []string{"truncated"}},
				FingerprintTooLong: tc.marked, RecordsURL: tc.link, Records: 1, Occurrences: 2, Devices: 1, FirstReceipt: "2026-01-01T00:00:00Z", LastReceipt: "2026-01-01T00:00:00Z",
			}
			client := complianceClientServer(t, operator.ErrorSummary{Rows: []operator.ErrorSummaryRow{row}})
			if _, err := client.ErrorSummary(t.Context(), operator.ErrorReportRequest{}); (err == nil) != tc.valid {
				t.Errorf("marker validation: %v", err)
			}
		})
	}
}
