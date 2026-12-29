package main

import (
	"crypto/sha256"
	"encoding/base64"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func TestAttentionReasonScriptCSP(t *testing.T) {
	st := boundaryStore(t)
	ui, err := web.New(st, "hub")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newHubHTTPHandler(&hub{store: st}, ui, &boundaryAuthorizer{allow: true}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := newBoundaryRequest(http.MethodGet, "/attention", nil)
	req.RemoteAddr = boundaryPrincipal(operatorauth.View).SourceAddr + ":4321"
	handler.ServeHTTP(w, req)
	_, rest, found := strings.Cut(w.Body.String(), `<script data-audit-reason>`)
	script, _, closed := strings.Cut(rest, "</script>")
	if w.Code != http.StatusOK || !found || !closed || script != web.ReasonScript {
		t.Fatalf("expected the inline reason script on Attention (status %d)", w.Code)
	}
	sum := sha256.Sum256([]byte(script))
	hash := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	_, sources, _ := strings.Cut(w.Header().Get("Content-Security-Policy"), "script-src ")
	sources, _, _ = strings.Cut(sources, ";")
	if hash != web.ReasonScriptHash() || !strings.Contains(sources, "'"+hash+"'") {
		t.Error("Attention script-src must allow the served reason script")
	}
}

func TestAttentionAgentToReport(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.SetExpectations(nil)
	if err := st.PublishExpectationsPolicy(now); err != nil {
		t.Fatal(err)
	}
	h := &hub{store: st}
	mux := http.NewServeMux()
	h.machineAndPublicRoutes(mux)
	device := enrollViaHTTP(t, mux, st, "sample-host-1")
	ui, err := web.New(st, "hub")
	if err != nil {
		t.Fatal(err)
	}
	ui.Routes(mux)
	tick := func(minutes int, free int64) {
		t.Helper()
		now = now.Add(time.Duration(minutes) * time.Minute)
		for path, body := range map[string]any{
			"/v1/observations:batch": model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now, Identity: model.Identity{Hostname: "sample-host-1", OS: "linux", Arch: "amd64"}},
			"/v1/checkins":           model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, AgentSeq: now.Unix(), AgentVersion: "test", BootID: "sample-boot", DiskTotalBytes: 100 << 30, DiskFreeBytes: free << 30},
		} {
			w := requestJobAPI(t, mux, "POST", path, device.token, body)
			if w.Code/100 != 2 {
				t.Fatalf("%s %d", path, w.Code)
			}
		}
		if err := st.ReconcileFleet(now); err != nil {
			t.Fatal(err)
		}
	}
	page := func(path string, v url.Values, want int) string {
		t.Helper()
		method := "GET"
		if v != nil {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://example.com")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, grantedOperatorRequest(r, true, true))
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s status %d", path, w.Code)
		}
		return w.Body.String()
	}
	report := func(quiet bool) {
		t.Helper()
		v, err := h.buildReport(now, now.Add(-24*time.Hour))
		if err != nil || !strings.Contains(v, "sample-host-1") || strings.Contains(v, "Acknowledged or deferred:") != quiet {
			t.Errorf("fold=%t %v %s", quiet, err, v)
		}
	}
	tick(0, 5)
	tick(5, 5)
	if !strings.Contains(page("/attention", nil, 200), `data-item="1"`) {
		t.Fatal("no active item")
	}
	body := page("/attention/decision-preview", url.Values{"item_ids": {"1"}, "choice": {"acknowledged:3600"}, "reason": {"review"}}, 200)
	form := url.Values{}
	for _, m := range regexp.MustCompile(`type="hidden" name="(reason|choice|until|decision|item_ids|idempotency_key|preview_digest)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		form.Add(m[1], html.UnescapeString(m[2]))
	}
	page("/attention/decisions", form, 303)
	report(true)
	now = now.Add(time.Hour)
	if !strings.Contains(page("/attention", nil, 200), `id="choose"`) {
		t.Fatal("deadline ignored")
	}
	report(false)
	tick(0, 50)
	tick(5, 50)
	body = page("/attention", nil, 200)
	if !strings.Contains(body, "Nothing needs action.") || !strings.Contains(body, `data-item="1"`) || strings.Contains(body, "Nothing cleared") {
		t.Fatal("not cleared")
	}
}
