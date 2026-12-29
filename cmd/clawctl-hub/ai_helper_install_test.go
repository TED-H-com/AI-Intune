package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/helperdist"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func helperInstallFixture(t *testing.T) (jobsFixture, *hub) {
	t.Helper()
	f := newJobsFixture(t, "helper-install")
	aiSignerFixture(t, f)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for arch, machine := range map[string]byte{"amd64": 62, "arm64": 183} {
		b := make([]byte, 64)
		copy(b, "\x7fELF\x02\x01")
		b[18] = machine
		if err := os.WriteFile(filepath.Join(dir, "clawctl-policy-helper-linux-"+arch), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	helpers, err := helperdist.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &hub{store: f.store, helpers: helpers, publicURL: "http://" + testOperatorAuthority}
	h.operatorRoutes(f.mux)
	return f, h
}

func TestAIHelperInstallAPI(t *testing.T) {
	f, h := helperInstallFixture(t)
	const path = "/v1/operator/ai-policy/helper-install"
	request := func(granted operatorauth.Permission, query string, want int) *httptest.ResponseRecorder {
		t.Helper()
		auth := boundaryAuthorizeFunc(func(r *http.Request, need operatorauth.Permission) (*http.Request, operatorauth.Decision) {
			a := &boundaryAuthorizer{allow: granted == need}
			return a.Authorize(r, need)
		})
		b := newOperatorBoundary(f.mux, auth, f.store, operatorRoutePolicies, testOperatorAuthority)
		req := newBoundaryRequest("GET", path+query, nil)
		req.RemoteAddr = "100.100.10.20:4321"
		w := httptest.NewRecorder()
		b.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") != lockedOperatorContentSecurityPolicy {
			t.Fatalf("%s query %q: HTTP %d, want %d with locked headers", granted, query, w.Code, want)
		}
		return w
	}
	query := "?machine=" + f.machine.id
	request(operatorauth.View, query, 403)
	request(operatorauth.Operate, query, 403)
	for _, bad := range []string{"", "?", "?machine=", "?machine=+x", "?machine=x+", "?machine=x&machine=x", "?machine=x&extra=", "?other=x", "?machine=%zz"} {
		if !strings.Contains(request(operatorauth.Admin, bad, 400).Body.String(), "Check the query parameters.") {
			t.Error("incorrect query refusal")
		}
	}
	before, err := f.store.Audit("", 100)
	if err != nil {
		t.Fatal(err)
	}
	w := request(operatorauth.Admin, query, 200)
	after, err := f.store.Audit("", 100)
	if err != nil || len(before) != len(after) {
		t.Fatal("read changed audit")
	}
	doc := readOperatorOpenAPIDocument(t)
	op := openAPIDocumentOperation(t, doc, "GET "+path)
	schema := openAPIDocumentSuccessSchema(t, op, "200")
	validator := openAPIValidator{root: doc}
	if problems := validator.validate("$", schema, decodeOpenAPIJSON(t, w.Body.Bytes()), true); len(problems) != 0 {
		t.Fatal(problems)
	}
	var got operator.AIHelperInstall
	want, err := operator.New(f.store).AIHelperInstall(f.machine.id, h.publicURL, h.helpers, jobsTestNow)
	if err != nil || json.Unmarshal(w.Body.Bytes(), &got) != nil || got != want {
		t.Fatal("incorrect descriptor")
	}
}

func TestHelperInstallDownloadLogging(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	mux := http.NewServeMux()
	new(web.Server).JoinPublicRoutes(mux)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/ai-policy/helper/linux-amd64?expires=123&sig=private-test-query", nil)
	newLoggingMiddleware(1000, hubNow)(mux).ServeHTTP(w, req)
	if w.Code != 404 || w.Body.String() != "Download unavailable\n" ||
		!strings.Contains(buf.String(), "GET /v1/ai-policy/helper/{target}") || strings.Contains(buf.String(), "expires=") || strings.Contains(buf.String(), "private-test-query") {
		t.Error("unexpected helper download refusal or request log")
	}
}

func TestAIHelperInstallCLI(t *testing.T) {
	f, h := helperInstallFixture(t)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	// The CLI reaches the API on another address than the public URL.
	h.publicURL = "https://hub.example"
	server.Start()
	base, deps := machineHTTPTestDeps(t, server)
	defer server.Close()
	args := []string{"ai-policy", "helper-install", "--hub-url", base}
	run := func(argv []string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := runAIWithDeps(t.Context(), argv, &out, io.Discard, deps)
		return out.String(), err
	}
	if _, err := run(args); err == nil || !strings.Contains(err.Error(), "--machine") {
		t.Error("missing machine accepted")
	}
	args = append(args, "--machine", f.machine.id)
	d, err := operator.New(f.store).AIHelperInstall(f.machine.id, h.publicURL, h.helpers, jobsTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := run(args); err != nil || got != "Run as root:\n"+d.Command+"The download link expires at "+d.ExpiresAt+".\n" {
		t.Errorf("incorrect command output: %v", err)
	}
	got, err := run(append(args, "--json"))
	var result operator.AIHelperInstall
	if err != nil || json.Unmarshal([]byte(got), &result) != nil || result != d {
		t.Errorf("incorrect JSON: %v", err)
	}
}
