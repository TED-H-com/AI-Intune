package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func findingsHub(t *testing.T) jobsFixture {
	t.Helper()
	f := newJobsFixture(t, "sample-host-1")
	(&hub{store: f.store}).operatorRoutes(f.mux)
	for _, name := range []string{"sample-host-2", "sample-host-3"} {
		if _, _, err := f.store.CreateEnrollTokenFor(name, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	now := f.store.Now()
	for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := f.store.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestFindingsAPI(t *testing.T) {
	f := findingsHub(t)
	const path = "/v1/operator/findings"
	type response struct {
		Items []struct {
			store.FindingItem
			ActionKinds []string `json:"action_kinds"`
		} `json:"items"`
		NextCursor  string              `json:"next_cursor"`
		Counts      store.FindingCounts `json:"counts"`
		FleetCounts store.FindingCounts `json:"fleet_counts"`
	}
	get := func(query string, operate bool) response {
		t.Helper()
		rec := machineActionsRequest(t, f, path+query, operate, false)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("list status %d, cache %q", rec.Code, rec.Header().Get("Cache-Control"))
		}
		var page response
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	query := "?limit=1&status=needs-action"
	cursor := ""
	for want := int64(3); want > 0; want-- {
		p := get(query+cursor, false)
		if p.Counts.NeedsAction != 3 || p.FleetCounts != p.Counts || len(p.Items) != 1 || p.Items[0].ItemID != want || len(p.Items[0].ActionKinds) != 0 || (want == 1) != (p.NextCursor == "") {
			t.Fatalf("page %+v", p)
		}
		cursor = "&cursor=" + url.QueryEscape(p.NextCursor)
	}
	p := get("?machine="+f.machine.id+"&code=reachability.never-reported", true)
	if len(p.Items) != 1 || p.Counts.NeedsAction != 1 || p.FleetCounts.NeedsAction != 3 || len(p.Items[0].ActionKinds) != 0 || p.Items[0].Message == "" {
		t.Fatalf("machine page: %+v", p)
	}
	if empty := get("?code=disk.space", false); len(empty.Items) != 0 || empty.Counts != (store.FindingCounts{}) || empty.FleetCounts != p.FleetCounts {
		t.Fatal("code filter ignored")
	}
	for _, q := range []string{"?limit=0", "?limit=101", "?code=a&code=b", "?other=a"} {
		rec := operatorRequest(t, f.mux, "GET", path+q, "", "")
		if rec.Code != 400 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("bad query %s: %d", q, rec.Code)
		}
	}
	for _, suffix := range []string{"/decision-preview", "/decisions", "/reopen-preview", "/reopens"} {
		policy := operatorRoutePolicies["POST "+path+suffix]
		if policy.Permission != operatorauth.Admin || policy.ServiceTokenEligible != serviceIneligible || policy.SecurityProfile != operatorSecurityLocked {
			t.Errorf("policy %s: %+v", suffix, policy)
		}
	}
	post := func(route, key string, r store.FindingRequest, want int) store.FindingReceipt {
		t.Helper()
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		rec := operatorRequest(t, f.mux, "POST", path+route, key, string(raw))
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s status %d want %d", route, rec.Code, want)
		}
		var receipt store.FindingReceipt
		if want == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil {
				t.Fatal(err)
			}
			if receipt.Replayed != (rec.Header().Get("Idempotency-Replayed") == "true") {
				t.Fatal("replay header")
			}
		}
		return receipt
	}
	until := f.store.Now().Add(3 * time.Hour)
	req := store.FindingRequest{ItemIDs: []int64{1, 2}, Decision: "deferred", Reason: "review", Until: &until}
	post("/decisions", "key", req, 428)
	req.PreviewDigest = post("/decision-preview", "", req, 200).PreviewDigest
	post("/decisions", "", req, 400)
	post("/decisions", "key", req, 200)
	if !post("/decisions", "key", req, 200).Replayed {
		t.Fatal("no replay")
	}
	post("/decisions", "another", req, 412)
	p = get("?status=quiet", false)
	if p.Counts.Quiet != 2 || p.Counts.NeedsAction != 1 || len(p.Items) != 2 || p.Items[0].Decision == nil || p.Items[0].Decision.Actor != "tailscale-user:42" {
		t.Fatalf("quiet: %+v", p)
	}
	scoped := get("?machine="+p.Items[0].DisplayName+"&status=needs-action", false)
	if len(scoped.Items) != 0 || scoped.Counts != (store.FindingCounts{Quiet: 1}) || scoped.FleetCounts != p.Counts {
		t.Fatal("status changed scoped or fleet counts")
	}
	reopen := store.FindingRequest{ItemIDs: req.ItemIDs, Reason: "verify"}
	reopen.PreviewDigest = post("/reopen-preview", "", reopen, 200).PreviewDigest
	post("/reopens", "again", reopen, 200)
	if p := get("?status=needs-action", false); p.Counts.NeedsAction != 3 || p.Items[1].LastDecision == nil || p.Items[1].LastDecision.EndReason != "reopened" {
		t.Fatalf("reopened items: %+v", p)
	}
	expired := f.store.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	if _, err := f.store.DB().Exec("UPDATE finding_decisions SET ended_at=NULL,end_reason=NULL,decided_at=?,until=? WHERE decision_id=1", expired.Add(-time.Minute).Format(time.RFC3339), expired.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	checkExpiry := func() {
		for _, item := range get("", false).Items {
			if d := item.LastDecision; d != nil && d.DecisionID == 1 {
				if d.EndReason != "expired" || d.EndedAt == nil || !d.EndedAt.Equal(expired) {
					t.Error("expiry changed")
				}
				return
			}
		}
		t.Fatal("missing expiry")
	}
	checkExpiry()
	if err := f.store.ReconcileFleet(f.store.Now()); err != nil {
		t.Fatal(err)
	}
	checkExpiry()
}

func TestFindingsAPIReceipt(t *testing.T) {
	f := findingsHub(t)
	post := func(route, key string, req store.FindingRequest) (string, map[string]json.RawMessage) {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/"+route, key, string(raw))
		var body struct {
			Digest string                       `json:"preview_digest"`
			Items  []map[string]json.RawMessage `json:"items"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body.Items) != 1 || string(body.Items[0]["item_id"]) != "2" {
			t.Fatalf("%s: status %d, items %v", route, rec.Code, body.Items)
		}
		return body.Digest, body.Items[0]
	}
	now := f.store.Now().UTC().Truncate(time.Second)
	deferUntil, ackUntil := now.Add(3*time.Hour), now.Add(time.Hour)
	var previous, lastID, activeUntil string
	for _, req := range []store.FindingRequest{
		{ItemIDs: []int64{2}, Decision: "deferred", Reason: "wait", Until: &deferUntil},
		{ItemIDs: []int64{2}, Decision: "acknowledged", Reason: "review", Until: &ackUntil},
		{ItemIDs: []int64{2}, Reopen: true, Reason: "resume"},
	} {
		route := "decision"
		if req.Reopen {
			route = "reopen"
		}
		digest, preview := post(route+"-preview", "", req)
		if preview["replaced_decision"] != nil || string(preview["current_decision"]) != previous ||
			string(preview["active_until"]) != activeUntil || string(preview["last_decision_id"]) != lastID {
			t.Errorf("%s preview: %s", req.Reason, preview)
		}
		req.PreviewDigest = digest
		_, item := post(route+"s", req.Reason, req)
		if string(item["replaced_decision"]) != previous {
			t.Errorf("%s replaced_decision: got %s, want %s", req.Reason, item["replaced_decision"], previous)
		}
		if req.Reopen {
			if item["current_decision"] != nil || item["active_until"] != nil || string(item["last_decision_id"]) != lastID {
				t.Errorf("reopened: %s", item)
			}
			continue
		}
		var d store.FindingDecision
		if err := json.Unmarshal(item["current_decision"], &d); err != nil || d.Decision != req.Decision ||
			d.DecisionID <= 0 || !d.Until.Equal(*req.Until) || d.Reason != req.Reason || d.Actor != "tailscale-user:42" || d.ActorName != d.Actor {
			t.Fatalf("%s current_decision: %+v %v", req.Reason, d, err)
		}
		id := strconv.FormatInt(d.DecisionID, 10)
		activeUntil = strconv.Quote(req.Until.Format(time.RFC3339))
		if id == lastID || string(item["last_decision_id"]) != id || string(item["active_until"]) != activeUntil {
			t.Errorf("%s applied: %s", req.Reason, item)
		}
		previous, lastID = string(item["current_decision"]), id
	}
}

func TestFindingsAPIFilters(t *testing.T) {
	f := findingsHub(t)
	for _, tc := range []struct {
		field, message string
		values         []string
	}{
		{"status", "Set status to needs-action, quiet or resolved.", []string{"bad"}},
		{"machine", "Set machine to a device name or ID of up to 256 bytes, without leading or trailing spaces.", []string{" name", "a\nb", "\xff", strings.Repeat("字", 86)}},
		{"code", "Set code to a finding code of up to 128 bytes, without leading or trailing spaces.", []string{"code ", "a\tb", "\xff", strings.Repeat("a", 129)}},
		{"cursor", "Use next_cursor from the previous page with the same filters, or leave cursor out to start from the first page.", []string{"bad", strings.Repeat("a", 4097)}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			for _, value := range tc.values {
				rec := operatorRequest(t, f.mux, "GET", "/v1/operator/findings?"+tc.field+"="+url.QueryEscape(value), "", "")
				assertAPIError(t, rec, 400, "BAD_REQUEST")
				var refusal model.APIError
				if json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Message != tc.message || rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("got %q, want %q with no-store", refusal.Message, tc.message)
				}
			}
		})
	}
}

func TestFindingsAPIStale(t *testing.T) {
	for _, scenario := range []string{"cleared", "retired", "decision changed", "reopened"} {
		t.Run(scenario, func(t *testing.T) {
			f := findingsHub(t)
			post := func(route, key string, request store.FindingRequest) *httptest.ResponseRecorder {
				t.Helper()
				raw, err := json.Marshal(request)
				if err != nil {
					t.Fatal(err)
				}
				return operatorRequest(t, f.mux, "POST", "/v1/operator/findings/"+route, key, string(raw))
			}
			success := func(route, key string, request store.FindingRequest) store.FindingReceipt {
				t.Helper()
				rec := post(route, key, request)
				var receipt store.FindingReceipt
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || len(receipt.Items) != len(request.ItemIDs) {
					t.Fatalf("%s: status %d, items %d", route, rec.Code, len(receipt.Items))
				}
				return receipt
			}
			until := f.store.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
			req := store.FindingRequest{ItemIDs: []int64{3, 1}, Decision: "acknowledged", Until: &until, Reason: "review"}
			preview := success("decision-preview", "", req)
			req.PreviewDigest = preview.PreviewDigest
			// Receipts sort by ID. Refusals must preserve the original selection.
			row := func(target store.FindingTarget, state string) map[string]any {
				return map[string]any{"item_id": float64(target.ItemID), "machine_id": target.MachineID,
					"display_name": target.DisplayName, "code": "reachability.never-reported", "current_state": state}
			}
			first, last := preview.Items[1], preview.Items[0]
			want := []map[string]any{row(first, "needs-action"), row(last, "needs-action")}
			message := "Nothing changed. Some selected items changed since the preview. List findings and preview again."
			check := func(route string, status int, code string, request store.FindingRequest) {
				t.Helper()
				rec := post(route, "retry", request)
				assertAPIError(t, rec, status, code)
				var refusal struct {
					Message string           `json:"message"`
					Items   []map[string]any `json:"items"`
				}
				if json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Message != message ||
					!reflect.DeepEqual(refusal.Items, want) || rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("%s: got %q, items %+v, want %q, items %+v with no-store", route, refusal.Message, refusal.Items, message, want)
				}
			}
			switch scenario {
			case "cleared", "retired":
				if scenario == "retired" {
					if err := f.store.RetireMachine(first.MachineID, f.store.Now()); err != nil {
						t.Fatal(err)
					}
				} else if _, err := f.store.DB().Exec("UPDATE finding_items SET resolved_at=?,resolution='cleared' WHERE item_id=?", f.store.Now().UTC().Format(time.RFC3339), first.ItemID); err != nil {
					t.Fatal(err)
				}
				want[0]["current_state"] = scenario
				check("decisions", 400, "FINDING_NOT_OPEN", req)
				req.PreviewDigest = ""
				message = "Nothing changed. Item 3 is unavailable. Run clawctl-hub findings list to see current items."
				check("decision-preview", 400, "FINDING_NOT_OPEN", req)
				req.ItemIDs = append(req.ItemIDs, 99)
				want = append(want, map[string]any{"item_id": float64(99), "machine_id": "", "display_name": "", "code": "", "current_state": "unavailable"})
				message = "Nothing changed. Items 3, 99 are unavailable. Run clawctl-hub findings list to see current items."
				check("decision-preview", 400, "FINDING_NOT_OPEN", req)
			case "decision changed":
				for i, decision := range []string{"deferred", "acknowledged"} {
					other := store.FindingRequest{ItemIDs: req.ItemIDs[i : i+1], Decision: decision, Until: &until, Reason: "inspection"}
					other.PreviewDigest = success("decision-preview", "", other).PreviewDigest
					success("decisions", decision, other)
					want[i]["current_state"], want[i]["until"] = decision, until.Format(time.RFC3339)
				}
				check("decisions", 412, "PRECONDITION_FAILED", req)
			case "reopened":
				success("decisions", "ack", req)
				reopen := store.FindingRequest{ItemIDs: req.ItemIDs, Reason: "verify"}
				reopen.PreviewDigest = success("reopen-preview", "", reopen).PreviewDigest
				success("reopens", "resume", reopen)
				check("reopens", 400, "FINDING_NOT_QUIET", reopen)
				reopen.PreviewDigest = ""
				message = "Nothing changed. Only acknowledged or deferred items can be reopened. Items 3, 1 need action. Run clawctl-hub findings list --status quiet."
				check("reopen-preview", 400, "FINDING_NOT_QUIET", reopen)
			}
		})
	}
}

func TestFindingsAPIBodyErrors(t *testing.T) {
	f := findingsHub(t)
	for _, tc := range []struct{ body, code, message string }{
		{`{"item_ids":["x"]}`, "BAD_REQUEST", "Set item_ids.0 to a whole number."},
		{`{"item_ids":1}`, "BAD_REQUEST", "Set item_ids to a list."},
		{`{"reason":2}`, "BAD_REQUEST", "Set reason to text."},
		{`{"item_ids":[`, "BAD_REQUEST", "Send the request body as one valid JSON object."},
		{`{}{}`, "BAD_REQUEST", "Send the request body as one valid JSON object."},
		{`{"item_ids":[-1]}`, "FINDING_ITEMS_INVALID", "Select items by their positive item IDs."},
		{`{"item_ids":[0]}`, "FINDING_ITEMS_INVALID", "Select items by their positive item IDs."},
		{`{"item_ids":[1,1]}`, "FINDING_ITEMS_INVALID", "Select each open item once."},
	} {
		rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/decision-preview", "", tc.body)
		assertAPIError(t, rec, 400, tc.code)
		var refusal model.APIError
		if json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Message != tc.message {
			t.Errorf("%s: got %q, want %q", tc.body, refusal.Message, tc.message)
		}
		for _, leak := range []string{"json:", "int64", "unmarshal"} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("%s: response contains %q", tc.body, leak)
			}
		}
	}
}

func TestFindingsRequestFields(t *testing.T) {
	f := findingsHub(t)
	until := f.store.Now().Add(2 * time.Hour)
	r := store.FindingRequest{ItemIDs: []int64{1}, Decision: "acknowledged", Until: &until, Reason: "review"}
	preview, err := f.store.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = preview.PreviewDigest
	if _, err := f.store.ApplyFindings(r, "review", store.AuditEntry{AuthSubject: "operator"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ route, body string }{
		{"reopen-preview", `{"item_ids":[1],"reason":"verify","decision":""}`},
		{"reopen-preview", `{"item_ids":[1],"reason":"verify","preview_digest":""}`},
		{"decision-preview", `{"item_ids":[1],"reason":"review","decision":"deferred","until":"invalid-date-input"}`},
	} {
		rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/"+tc.route, "", tc.body)
		if rec.Code != 400 || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(rec.Body.String(), "invalid-date-input") {
			t.Errorf("%s got status %d, want a non-cacheable rejection without echoing input", tc.route, rec.Code)
		}
	}
}

func TestFindingsAPIBatchLimit(t *testing.T) {
	for _, n := range []int{200, 201} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			f := findingsHub(t)
			now := f.store.Now().UTC().Truncate(time.Second)
			stamp := now.Format(time.RFC3339)
			until := now.Add(8 * time.Hour)
			req := store.FindingRequest{Decision: "deferred", Reason: "inspection", Until: &until}
			for i := 1; i <= n; i++ {
				if i > 3 {
					subject := fmt.Sprintf("provider-%d", i)
					if _, err := f.store.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,2,?)`, f.machine.id, "credential|credential.health|"+subject, subject, stamp, stamp); err != nil {
						t.Fatal(err)
					}
				}
				req.ItemIDs = append(req.ItemIDs, int64(i))
			}
			for _, route := range []string{"decision-preview", "decisions", "reopen-preview", "reopens"} {
				if route == "reopen-preview" {
					req = store.FindingRequest{ItemIDs: req.ItemIDs, Reason: "resume"}
				}
				raw, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/"+route, route, string(raw))
				t.Logf("%s, %d items: %v", route, n, time.Since(start))
				if n == 201 {
					var refusal struct{ Code string }
					if rec.Code != 400 || json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Code != "FINDING_ITEMS_INVALID" {
						t.Fatalf("%s status %d code %q", route, rec.Code, refusal.Code)
					}
					req.PreviewDigest = "invalid"
					continue
				}
				var receipt store.FindingReceipt
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || len(receipt.Items) != n || receipt.PreviewDigest == "" {
					t.Fatalf("%s status %d, %d items", route, rec.Code, len(receipt.Items))
				}
				req.PreviewDigest = receipt.PreviewDigest
			}
		})
	}
}

func TestFindingsAPIReasonWhitespace(t *testing.T) {
	f := findingsHub(t)
	body := `{"item_ids":[1],"decision":"acknowledged","for_seconds":3600,"reason":" inspection "}`
	rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/decision-preview", "", body)
	var refusal struct{ Code string }
	if rec.Code != 400 || json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Code != store.OperatorCodeReasonRequired {
		t.Fatalf("reason with surrounding spaces: status %d code %q", rec.Code, refusal.Code)
	}
}

// TestFindingsAPIDeadlineAndReasonRefusals names the one correction each
// refused decision needs, on preview and on apply.
func TestFindingsAPIDeadlineAndReasonRefusals(t *testing.T) {
	f := findingsHub(t)
	until := f.store.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	const (
		both      = "Choose a duration or an end time, not both."
		oneLine   = "Enter the reason on one line without control characters."
		reasonLen = "Enter a reason of 1 to 200 characters without credentials or surrounding spaces."
	)
	decision := func(fields string) string {
		return `{"item_ids":[1],"decision":"acknowledged",` + fields + `}`
	}
	for i, tc := range []struct{ route, body, code, message string }{
		{"decision-preview", decision(`"for_seconds":3600,"until":"` + until + `","reason":"review"`), "FINDING_DURATION_INVALID", both},
		{"decisions", decision(`"for_seconds":3600,"until":"` + until + `","reason":"review","preview_digest":"sha256:review"`), "FINDING_DURATION_INVALID", both},
		{"decision-preview", decision(`"for_seconds":3599,"reason":"review"`), "FINDING_DURATION_INVALID", "Choose a duration from 1 hour to 7 days."},
		{"decisions", decision(`"for_seconds":3600,"reason":"review","preview_digest":"sha256:review"`), "FINDING_DURATION_INVALID", "Apply with the deadline from the preview."},
		{"decision-preview", decision(`"for_seconds":3600,"reason":"first line\nsecond line"`), store.OperatorCodeReasonRequired, oneLine},
		{"decision-preview", decision(`"for_seconds":3600,"reason":"review\n"`), store.OperatorCodeReasonRequired, oneLine},
		{"decision-preview", decision(`"for_seconds":3600,"reason":"first\u2028second"`), store.OperatorCodeReasonRequired, oneLine},
		{"decision-preview", decision(`"until":"` + until + `","reason":"tab\there"`), store.OperatorCodeReasonRequired, oneLine},
		{"decisions", decision(`"until":"` + until + `","reason":"bell\u0007","preview_digest":"sha256:review"`), store.OperatorCodeReasonRequired, oneLine},
		{"reopen-preview", `{"item_ids":[1],"reason":"first line\r\nsecond line"}`, store.OperatorCodeReasonRequired, oneLine},
		{"decision-preview", decision(`"for_seconds":3600,"reason":" review "`), store.OperatorCodeReasonRequired, reasonLen},
		{"decision-preview", decision(`"for_seconds":3600,"reason":"` + strings.Repeat("r", 201) + `"`), store.OperatorCodeReasonRequired, reasonLen},
		{"decisions", decision(`"until":"` + until + `","reason":"","preview_digest":"sha256:review"`), store.OperatorCodeReasonRequired, reasonLen},
	} {
		rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/"+tc.route, fmt.Sprintf("refusal-%d", i), tc.body)
		var refusal model.APIError
		if rec.Code != 400 || json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Code != tc.code || refusal.Message != tc.message {
			t.Errorf("%s %s: status %d, %s %q; want %s %q", tc.route, tc.body, rec.Code, refusal.Code, refusal.Message, tc.code, tc.message)
		}
	}
	var decisions, audits int
	if err := f.store.DB().QueryRow(`SELECT (SELECT count(*) FROM finding_decisions),(SELECT count(*) FROM audit_log WHERE action LIKE 'finding-%')`).Scan(&decisions, &audits); err != nil || decisions != 0 || audits != 0 {
		t.Fatalf("refusals wrote %d decisions and %d audit rows (%v)", decisions, audits, err)
	}
}

func TestFindingsMachineFilter(t *testing.T) {
	f := findingsHub(t)
	const path = "/v1/operator/findings?machine="
	assertAPIError(t, operatorRequest(t, f.mux, "GET", path+"missing", "", ""), 404, store.OperatorCodeMachineNotFound)
	for i, id := range []string{"sample-id-1", "sample-id-2"} {
		at := f.store.Now()
		if err := f.store.UpsertMachine(store.Machine{MachineID: id, DisplayName: "sample-shared", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := f.store.RetireMachine(id, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, filter := range []string{"sample-id-1", "sample-id-2", "sample-shared", "sample-host-1&code=disk.space"} {
		rec := operatorRequest(t, f.mux, "GET", path+filter, "", "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"items":[]`) {
			t.Errorf("filter %s: expected empty page, got %d", filter, rec.Code)
		}
	}
}

func TestFindingsConfirmingAPI(t *testing.T) {
	f := newJobsFixture(t, "sample-host-1")
	(&hub{store: f.store}).operatorRoutes(f.mux)
	if _, _, err := f.store.CreateEnrollTokenFor("sample-host-2", time.Hour); err != nil {
		t.Fatal(err)
	}
	start := f.store.Now().UTC().Truncate(time.Second)
	check := func(q string, scoped, fleet int) {
		t.Helper()
		w := machineActionsRequest(t, f, "/v1/operator/findings"+q, false, false)
		var page map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 {
			t.Fatal(w.Code, err)
		}
		for key, n := range map[string]int{"counts": scoped, "fleet_counts": fleet} {
			var c map[string]json.RawMessage
			if err := json.Unmarshal(page[key], &c); err != nil {
				t.Fatal(err)
			}
			want := ""
			if n > 0 {
				want = start.Add(5 * time.Minute).Format(`"2006-01-02T15:04:05Z"`)
			}
			if string(c["confirming"]) != strconv.Itoa(n) || string(c["confirming_at"]) != want {
				t.Errorf("%s %s got %s, want confirming %d at %s", q, key, page[key], n, want)
			}
		}
	}
	check("", 0, 0)
	if err := f.store.ReconcileFleet(start); err != nil {
		t.Fatal(err)
	}
	check("", 2, 2)
	check("?machine="+f.machine.id, 1, 2)
	check("?machine=sample-host-2&status=resolved", 1, 2)
	check("?code=disk.space", 0, 2)
}

func TestFindingsAPIPreviewRefusals(t *testing.T) {
	f := findingsHub(t)
	for _, tc := range []struct {
		route, body, code, message, state string
		id                                int64
	}{
		{"decision-preview", `{"item_ids":[999999],"decision":"acknowledged","for_seconds":3600,"reason":"audit"}`, "FINDING_NOT_OPEN",
			"Nothing changed. Item 999999 is unavailable. Run clawctl-hub findings list to see current items.", "unavailable", 999999},
		{"reopen-preview", `{"item_ids":[2],"reason":"audit"}`, "FINDING_NOT_QUIET",
			"Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action. Run clawctl-hub findings list --status quiet.", "needs-action", 2},
	} {
		rec := operatorRequest(t, f.mux, "POST", "/v1/operator/findings/"+tc.route, "", tc.body)
		assertAPIError(t, rec, 400, tc.code)
		var refusal operator.FindingStateError
		if json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Message != tc.message || len(refusal.Items) != 1 || refusal.Items[0].ItemID != tc.id || refusal.Items[0].CurrentState != tc.state || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: message %q, items %+v", tc.route, refusal.Message, refusal.Items)
		}
	}
}

// An unknown field lists the fields of that route; a miscased one gets its
// exact spelling. The reply never repeats a name the request supplied.
func TestOperatorUnknownFieldListsTheRouteFields(t *testing.T) {
	f := findingsHub(t)
	const (
		remove   = "Remove fields that are not allowed. Allowed fields: "
		decision = "item_ids, decision, for_seconds, until, reason"
	)
	for _, tc := range []struct{ path, body, want string }{
		{"findings/decision-preview", `{"item_ids":[1],"reason":"review","extra":1}`, remove + decision + "."},
		{"findings/decision-preview", `{"item_ids":[1],"Reason":"review"}`, "Write the field as reason. Allowed fields: " + decision + "."},
		{"findings/decision-preview", `{"item_ids":[1],"reason":"review","preview_digest":"sha256:review"}`, remove + decision + "."},
		{"findings/decision-preview", `{"item_ids":[1],"reason":"review","bad\u001b[31mfield":1}`, remove + decision + "."},
		{"findings/decisions", `{"item_ids":[1],"reason":"review","extra":1}`, remove + decision + ", preview_digest."},
		{"findings/reopen-preview", `{"item_ids":[1],"reason":"verify","decision":"acknowledged"}`, remove + "item_ids, reason."},
		{"findings/reopens", `{"item_ids":[1],"reason":"verify","until":"2026-01-02T00:00:00Z"}`, remove + "item_ids, reason, preview_digest."},
		{"verifiers/sample-verifier/revocation-preview", `{"extra":1}`, "Send an empty JSON object."},
	} {
		rec := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/"+tc.path, "", tc.body)
		var got model.APIError
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusBadRequest || got.Code != "BAD_REQUEST" || got.Message != tc.want {
			t.Errorf("%s %s: HTTP %d %+v, want %q", tc.path, tc.body, rec.Code, got, tc.want)
		}
	}
}
