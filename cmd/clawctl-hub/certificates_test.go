package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/TED-H-com/AI-Intune/internal/certificates"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCertificateAPIAndBoundary(t *testing.T) {
	st := boundaryStore(t)
	h := &hub{store: st}
	ui, err := web.New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	auth := &boundaryAuthorizer{allow: true}
	handler, err := newHubHTTPHandler(h, ui, auth, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	key := ""
	call := func(method, path, body string, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := newBoundaryRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = boundaryPrincipal(operatorauth.View).SourceAddr + ":1234"
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	create := `{"endpoint":"example.test:443","expected":["example.test"],"owner":"Example team"}`
	w := call("POST", "/v1/operator/certificates", create, "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "IDEMPOTENCY_KEY_REQUIRED") {
		t.Fatalf("create without a key %d %s", w.Code, w.Body.String())
	}
	key = "cert-create"
	var receipt store.CertificateWriteResult
	for i, replay := range []bool{false, true} {
		w = call("POST", "/v1/operator/certificates", create, "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt.Replayed != replay || (w.Header().Get("Idempotency-Replayed") == "true") != replay {
			t.Fatalf("create attempt %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if w = call("POST", "/v1/operator/certificates", `{"endpoint":"example.test:443","expected":["example.test"],"owner":"Another team"}`, ""); w.Code != 409 || !strings.Contains(w.Body.String(), "IDEMPOTENCY_CONFLICT") {
		t.Fatalf("key reuse %d %s", w.Code, w.Body.String())
	}
	items, _ := st.Certificates()
	if len(items) != 1 || items[0].ID != receipt.ID || receipt.Revision != 1 {
		t.Fatal(items, receipt)
	}
	id := items[0].ID
	w = call("GET", "/v1/operator/certificates/"+id, "", "")
	var out certificates.Status
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID != id || len(out.Days) != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	for i, tc := range []struct {
		method, path, body string
		code               int
		errCode            string
	}{
		{"PUT", "/v1/operator/certificates/" + id, `{"revision":1,"endpoint":"example.test:8443","expected":["www.example.test"],"days":[21,7]}`, 200, ""},
		{"PUT", "/v1/operator/certificates/" + id, `{"revision":1,"endpoint":"example.test:443","expected":["example.test"]}`, 409, "REVISION_CONFLICT"},
		{"PUT", "/v1/operator/certificates/" + id, `{"endpoint":"example.test:443","expected":["example.test"]}`, 428, store.OperatorCodePreconditionRequired},
		{"POST", "/v1/operator/certificates/no-such-monitor/probe", `{"revision":1}`, 404, store.OperatorCodeCertificateNotFound},
		{"POST", "/v1/operator/certificates/" + id + "/probe", `{"revision":2}`, 200, ""},
		{"POST", "/v1/operator/certificates", `{"endpoint":"user:password@example.test:443","expected":["example.test"]}`, 400, store.OperatorCodeCertificateInvalid},
		{"POST", "/v1/operator/certificates", `{"endpoint":"example.test:443","expected":["example.test"],"unknown":true}`, 400, ""},
		{"GET", "/v1/operator/certificates?extra=1", "", 400, ""},
	} {
		key = fmt.Sprintf("cert-step-%d", i)
		w = call(tc.method, tc.path, tc.body, "")
		if w.Code != tc.code || tc.errCode != "" && !strings.Contains(w.Body.String(), `"code":"`+tc.errCode+`"`) {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	key = "cert-delete"
	w = call("DELETE", "/v1/operator/certificates/"+id, `{"revision":3}`, "https://other.example.test")
	if w.Code != 403 {
		t.Fatal("cross-origin delete accepted", w.Code)
	}
	if w = call("DELETE", "/v1/operator/certificates/"+id, `{"revision":3}`, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("GET", "/v1/operator/certificates/"+id, "", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	audits, err := st.Audit("", 100)
	if err != nil {
		t.Fatal(err)
	}
	applied, refused := 0, 0
	for _, a := range audits {
		if strings.HasPrefix(string(a.Action), "certificate_") {
			if a.AuthSubject == "" {
				t.Fatal("missing actor")
			}
			if a.OK {
				applied++
			} else {
				refused++
			}
		}
	}
	// Applied: create, its replay, update, probe, delete. Refused: the key
	// reuse, the stale and the unbound update, the unknown monitor and the
	// invalid endpoint. A body that fails to decode never reaches the Store.
	if applied != 5 || refused != 5 {
		t.Fatalf("mutation audits: %d applied, %d refused", applied, refused)
	}
	perms := auth.snapshotCalls()
	foundAdmin := false
	for _, p := range perms {
		if p == operatorauth.Admin {
			foundAdmin = true
		}
	}
	if !foundAdmin {
		t.Fatal("admin not required")
	}
	auth.mu.Lock()
	auth.allow = false
	auth.mu.Unlock()
	if w = call("GET", "/v1/operator/certificates", "", ""); w.Code != 403 {
		t.Fatal("unauthorized read accepted")
	}
}
func TestCertificateNotificationDedupAndThresholdChange(t *testing.T) {
	st := boundaryStore(t)
	h := &hub{store: st}
	c := certificates.Config{Endpoint: "example.test:443", Expected: []string{"example.test"}, Notes: "private operator note"}
	_, err := st.SaveCertificate("", 0, c)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := st.Certificates()
	m := items[0]
	now := time.Now()
	m.Result = certificates.Result{ObservedAt: now, NotAfter: now.Add(13 * 24 * time.Hour)}
	status := certificates.Evaluate(m, now)
	h.notifyCertificate(status)
	h.notifyCertificate(status)
	kind := certificateNotifyKind(status)
	stats, err := st.NotifyKindStats(kind)
	if err != nil || stats.ConsecutiveFailures != 1 {
		t.Fatalf("stats %+v %v", stats, err)
	}
	m.Result.NotAfter = now.Add(6 * 24 * time.Hour)
	status = certificates.Evaluate(m, now)
	h.notifyCertificate(status)
	kind = certificateNotifyKind(status)
	stats, err = st.NotifyKindStats(kind)
	if err != nil || stats.ConsecutiveFailures != 1 {
		t.Fatalf("new threshold %+v %v", stats, err)
	}
}

func TestCertificatePeriodicProbeRespectsInterval(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected HTTP payload") }))
	defer server.Close()
	st := boundaryStore(t)
	h := &hub{store: st}
	_, err := st.SaveCertificate("", 0, certificates.Config{Endpoint: strings.TrimPrefix(server.URL, "https://"), Expected: []string{"example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	h.probeCertificates(context.Background())
	items, err := st.Certificates()
	if err != nil || len(items) != 1 {
		t.Fatal(err)
	}
	first := items[0]
	if first.Result.ObservedAt.IsZero() || first.Result.VerificationError == "" || len(first.Result.Gaps) != 1 {
		t.Fatalf("missing probe evidence: %+v", first.Result)
	}
	h.probeCertificates(context.Background())
	items, _ = st.Certificates()
	if !items[0].Result.AttemptedAt.Equal(first.Result.AttemptedAt) {
		t.Fatal("probed again before interval")
	}
	if err = st.RequestCertificateProbe(first.ID, first.Revision); err != nil {
		t.Fatal(err)
	}
	h.probeCertificates(context.Background())
	items, _ = st.Certificates()
	if !items[0].Result.AttemptedAt.After(first.Result.AttemptedAt) {
		t.Fatal("manual probe did not run")
	}
}
