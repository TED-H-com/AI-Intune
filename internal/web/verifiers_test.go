package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// verifierForm reads the review page's own hidden fields, so the test submits
// what the operator's browser would submit.
func verifierForm(t *testing.T, body string, names ...string) url.Values {
	t.Helper()
	form := url.Values{}
	for _, name := range names {
		form.Set(name, hiddenFormValue(t, body, name))
	}
	return form
}

func viewerNames(t *testing.T) operatorauth.CapabilityNames {
	t.Helper()
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	return operatorauth.CapabilityNames{View: names.View}
}

var preCopyRE = regexp.MustCompile(`(?s)<pre class="copy">(.*?)</pre>`)

func TestVerifierListWithNoVerifiers(t *testing.T) {
	s, _ := newServer(t)
	body := get(t, s, "/tenant/verifiers")
	for _, want := range []string{"No verifiers are registered.", "Register a fleet peer device below", `action="/tenant/verifiers/preview"`, `href="#register-verifier"`} {
		if !strings.Contains(body, want) {
			t.Errorf("empty registry page missing %q", want)
		}
	}
	if strings.Contains(body, "<table>") {
		t.Error("empty registry renders a table")
	}
	// Without --hub-host the Hub refuses every Hub probe, so the form offers none.
	if strings.Contains(body, `value="hub_prober"`) {
		t.Error("register form offers a Hub probe on a Hub without --hub-host")
	}
	s.hubHost = "hub-host"
	if body := get(t, s, "/tenant/verifiers"); !strings.Contains(body, `value="hub_prober"`) {
		t.Error("register form does not offer a Hub probe on a Hub with --hub-host")
	}
}

func TestVerifierListShowsActiveAndRevoked(t *testing.T) {
	s, st := newServer(t)
	peer := onlineMachine(t, st, "peer-one")
	active, _, err := st.RegisterVerifier(store.VerifierKindFleetPeerAgent, "peer-one-check", peer, "")
	if err != nil {
		t.Fatal(err)
	}
	gone, _, err := st.RegisterVerifier(store.VerifierKindExternalJobRunner, "ci-runner", "ci-east", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeVerifier(gone.VerifierID, gone.Revision, time.Now()); err != nil {
		t.Fatal(err)
	}
	body := get(t, s, "/tenant/verifiers")
	for _, want := range []string{
		`href="/tenant/verifiers/` + active.VerifierID + `">peer-one-check</a>`,
		`href="/tenant/verifiers/` + gone.VerifierID + `">ci-runner</a>`,
		`<a class="mono" href="/machines/` + peer + `">`, `<span class="mono">ci-east</span>`,
		"Fleet peer device", "External job runner", `<span class="dot grey" aria-hidden="true"></span>Revoked`,
		`<div class="metric-value">1</div>`, "never",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("registry page missing %q", want)
		}
	}
	if strings.Index(body, "peer-one-check") > strings.Index(body, ">ci-runner<") {
		t.Error("revoked verifier listed before the active one")
	}

	zh := getInLanguage(t, s, "/tenant/verifiers", "zh-Hant")
	for _, want := range []string{"驗證者", "機群同儕裝置", "已撤銷"} {
		if !strings.Contains(zh, want) {
			t.Errorf("Traditional Chinese registry page missing %q", want)
		}
	}
}

func TestVerifierPagesShowViewerNoForms(t *testing.T) {
	s, st := newServer(t)
	v, _, err := st.RegisterVerifier(store.VerifierKindExternalJobRunner, "ci-runner", "ci-east", "")
	if err != nil {
		t.Fatal(err)
	}
	viewer := viewerNames(t)
	list := renderWithCapabilities(t, s, "/tenant/verifiers", viewer)
	detail := renderWithCapabilities(t, s, "/tenant/verifiers/"+v.VerifierID, viewer)
	for name, body := range map[string]string{"list": list, "detail": detail} {
		for _, form := range []string{`action="/tenant/verifiers/preview"`, "revocation-preview", "#register-verifier"} {
			if strings.Contains(body, form) {
				t.Errorf("%s shows a viewer %s", name, form)
			}
		}
	}
	if !strings.Contains(list, "ci-runner") || !strings.Contains(detail, "ci-east") {
		t.Error("viewer cannot read the registry")
	}
}

func TestVerifierDetail(t *testing.T) {
	s, st := newServer(t)
	peer := onlineMachine(t, st, "peer-one")
	v, _, err := st.RegisterVerifier(store.VerifierKindFleetPeerAgent, "peer-one-check", peer, "")
	if err != nil {
		t.Fatal(err)
	}
	body := get(t, s, "/tenant/verifiers/"+v.VerifierID)
	for _, want := range []string{
		"Verifier peer-one-check", `<dd class="mono">` + v.VerifierID + `</dd>`, "Fleet peer device",
		"0 reports on 0 jobs", "Stable promotion</dt><dd>Counts", `action="/tenant/verifiers/` + v.VerifierID + `/revocation-preview"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page missing %q", want)
		}
	}
	if err := st.RevokeVerifier(v.VerifierID, v.Revision, time.Now()); err != nil {
		t.Fatal(err)
	}
	revoked := get(t, s, "/tenant/verifiers/"+v.VerifierID)
	if strings.Contains(revoked, "revocation-preview") || !strings.Contains(revoked, "Revoked at") {
		t.Error("revoked verifier page still offers revocation or omits when it was revoked")
	}

	missing := doGet(t, s, "/tenant/verifiers/no-such-verifier")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "This verifier is not in the registry.") {
		t.Fatalf("unknown verifier = %d\n%s", missing.Code, missing.Body.String())
	}
}

// TestVerifierRegisterShowsTheBearerOnce walks preview, apply and a replayed
// apply. The bearer must work, appear on the first response only, and never
// reach the audit log.
func TestVerifierRegisterShowsTheBearerOnce(t *testing.T) {
	s, st := newServer(t)
	peer := onlineMachine(t, st, "peer-one")
	preview := postForm(t, s, "/tenant/verifiers/preview", url.Values{
		"kind": {store.VerifierKindFleetPeerAgent}, "display_name": {"  peer-one-check "},
		"failure_domain": {peer}, "reason": {"stable gate for canary"},
	})
	if preview.Code != http.StatusOK || preview.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview = %d cache=%q\n%s", preview.Code, preview.Header().Get("Cache-Control"), preview.Body.String())
	}
	review := preview.Body.String()
	for _, want := range []string{"Confirm registering verifier peer-one-check", "Count only for jobs that ran on a machine other than " + peer, "Stable promotion</dt><dd>Counts"} {
		if !strings.Contains(review, want) {
			t.Errorf("review page missing %q", want)
		}
	}
	if list, _ := st.ListVerifiers(); len(list) != 0 {
		t.Fatal("preview registered a verifier")
	}
	form := verifierForm(t, review, "kind", "display_name", "failure_domain", "reason", "preview_digest", "idempotency_key")

	first := postForm(t, s, "/tenant/verifiers", form)
	if first.Code != http.StatusOK || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("apply = %d cache=%q\n%s", first.Code, first.Header().Get("Cache-Control"), first.Body.String())
	}
	match := preCopyRE.FindStringSubmatch(first.Body.String())
	if match == nil {
		t.Fatalf("fresh registration shows no bearer\n%s", first.Body.String())
	}
	bearer := match[1]
	got, err := st.AuthenticateVerifier(bearer)
	if err != nil || got.DisplayName != "peer-one-check" {
		t.Fatalf("shown bearer does not authenticate: %v %+v", err, got)
	}
	if !strings.Contains(first.Body.String(), "POST /v1/verifications") {
		t.Error("credential page does not say where the bearer is used")
	}

	replay := postForm(t, s, "/tenant/verifiers", form)
	if replay.Code != http.StatusOK || strings.Contains(replay.Body.String(), bearer) || preCopyRE.MatchString(replay.Body.String()) {
		t.Fatalf("replay = %d and must not show the bearer\n%s", replay.Code, replay.Body.String())
	}
	for _, want := range []string{"You already submitted this registration.", "revoke this verifier and register a new one", `href="/tenant/verifiers/` + got.VerifierID + `"`} {
		if !strings.Contains(replay.Body.String(), want) {
			t.Errorf("replay page missing %q", want)
		}
	}
	if list, _ := st.ListVerifiers(); len(list) != 1 {
		t.Fatalf("replay registered a second verifier: %d", len(list))
	}

	entries, err := st.Audit("", 0)
	if err != nil {
		t.Fatal(err)
	}
	registered := 0
	for _, entry := range entries {
		if strings.Contains(fmt.Sprintf("%+v", entry), bearer) {
			t.Fatal("the bearer reached the audit log")
		}
		if entry.Action == store.AuditVerifierRegister && entry.SourceKind == "web" {
			registered++
		}
	}
	if registered == 0 {
		t.Error("registration left no web audit row")
	}
	if body := get(t, s, "/tenant/verifiers/"+got.VerifierID); strings.Contains(body, bearer) {
		t.Fatal("detail page shows the bearer")
	}
}

func TestVerifierRegisterRefusals(t *testing.T) {
	s, st := newServer(t)
	peer := onlineMachine(t, st, "peer-one")
	if _, _, err := st.RegisterVerifier(store.VerifierKindFleetPeerAgent, "taken", peer, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		form   url.Values
		status int
		want   string
	}{
		{"no reason", url.Values{"kind": {store.VerifierKindFleetPeerAgent}, "display_name": {"a"}, "failure_domain": {peer}},
			http.StatusBadRequest, "Enter a reason of up to 500 characters"},
		{"unknown device", url.Values{"kind": {store.VerifierKindFleetPeerAgent}, "display_name": {"a"}, "failure_domain": {"no-such-device"}, "reason": {"r"}},
			http.StatusBadRequest, "This failure domain does not fit the kind."},
		{"name taken", url.Values{"kind": {store.VerifierKindFleetPeerAgent}, "display_name": {"taken"}, "failure_domain": {peer}, "reason": {"r"}},
			http.StatusConflict, "already uses this name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postForm(t, s, "/tenant/verifiers/preview", tc.form)
			if !strings.Contains(rec.Body.String(), "Registration not previewed") || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("status=%d body=\n%s", rec.Code, rec.Body.String())
			}
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d", rec.Code, tc.status)
			}
		})
	}
	stale := postForm(t, s, "/tenant/verifiers", url.Values{
		"kind": {store.VerifierKindExternalJobRunner}, "display_name": {"ci"}, "failure_domain": {"ci-east"},
		"reason": {"r"}, "preview_digest": {"sha256:" + strings.Repeat("0", 64)}, "idempotency_key": {"web-verifier-register-test"},
	})
	if !strings.Contains(stale.Body.String(), "Verifier not registered") || preCopyRE.MatchString(stale.Body.String()) {
		t.Fatalf("stale apply = %d\n%s", stale.Code, stale.Body.String())
	}
}

func TestVerifierRevokeFlow(t *testing.T) {
	s, st := newServer(t)
	v, secret, err := st.RegisterVerifier(store.VerifierKindExternalJobRunner, "ci-runner", "ci-east", "")
	if err != nil {
		t.Fatal(err)
	}
	base := "/tenant/verifiers/" + v.VerifierID
	if rec := postForm(t, s, base+"/revocation-preview", url.Values{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("preview without a reason = %d", rec.Code)
	}
	preview := postForm(t, s, base+"/revocation-preview", url.Values{"reason": {"runner retired"}})
	if preview.Code != http.StatusOK {
		t.Fatalf("revocation preview = %d\n%s", preview.Code, preview.Body.String())
	}
	review := preview.Body.String()
	for _, want := range []string{"Confirm revoking verifier ci-runner", "0 reports stay on their jobs.", "No job relies on this verifier alone.", "ci-runner stays taken.", `name="confirm_display_name"`, `class="danger"`} {
		if !strings.Contains(review, want) {
			t.Errorf("revocation review missing %q", want)
		}
	}
	if got, _ := st.GetVerifier(v.VerifierID); got.RevokedAt != nil {
		t.Fatal("preview revoked the verifier")
	}
	form := verifierForm(t, review, "expected_revision", "preview_digest", "idempotency_key", "reason")

	wrong := url.Values{}
	for k, v := range form {
		wrong[k] = v
	}
	wrong.Set("idempotency_key", form.Get("idempotency_key")+"-wrong-name")
	wrong.Set("confirm_display_name", "ci-runer")
	if rec := postForm(t, s, base+"/revocations", wrong); !strings.Contains(rec.Body.String(), "The name you typed does not match.") {
		t.Fatalf("mistyped name = %d\n%s", rec.Code, rec.Body.String())
	}
	if got, _ := st.GetVerifier(v.VerifierID); got.RevokedAt != nil {
		t.Fatal("a mistyped name revoked the verifier")
	}

	form.Set("confirm_display_name", "ci-runner")
	done := postForm(t, s, base+"/revocations", form)
	for _, want := range []string{"Verifier ci-runner is revoked", "Reason: runner retired", "0 reports stay on their jobs.", `href="` + base + `"`, "Back to the verifier"} {
		if !strings.Contains(done.Body.String(), want) {
			t.Errorf("revocation result missing %q\n%s", want, done.Body.String())
		}
	}
	got, err := st.GetVerifier(v.VerifierID)
	if err != nil || got.RevokedAt == nil {
		t.Fatalf("verifier not revoked: %v %+v", err, got)
	}
	if _, err := st.AuthenticateVerifier(secret); err == nil {
		t.Fatal("the revoked bearer still authenticates")
	}

	replay := postForm(t, s, base+"/revocations", form)
	if replay.Code != http.StatusOK || !strings.Contains(replay.Body.String(), "Verifier ci-runner was already revoked by this confirmation") {
		t.Fatalf("replayed revocation = %d\n%s", replay.Code, replay.Body.String())
	}
	again := postForm(t, s, base+"/revocation-preview", url.Values{"reason": {"again"}})
	if !strings.Contains(again.Body.String(), "This verifier is already revoked.") {
		t.Fatalf("preview of a revoked verifier = %d\n%s", again.Code, again.Body.String())
	}
}

type verifierFlowPage struct {
	name string
	rec  *httptest.ResponseRecorder
}

// verifierFlowPages walks every verifier page in one language through the
// real handlers: list, detail, register review, the bearer page and its
// replay, revocation review and result.
func verifierFlowPages(t *testing.T, s *Server, st *store.Store, acceptLanguage, name, reason string) []verifierFlowPage {
	t.Helper()
	peer := onlineMachine(t, st, name+"-peer")
	review := postFormInLanguage(t, s, "/tenant/verifiers/preview", url.Values{
		"kind": {store.VerifierKindFleetPeerAgent}, "display_name": {name}, "failure_domain": {peer}, "reason": {reason},
	}, acceptLanguage)
	form := verifierForm(t, review.Body.String(), "kind", "display_name", "failure_domain", "reason", "preview_digest", "idempotency_key")
	credential := postFormInLanguage(t, s, "/tenant/verifiers", form, acceptLanguage)
	replay := postFormInLanguage(t, s, "/tenant/verifiers", form, acceptLanguage)
	var id string
	list, err := st.ListVerifiers()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list {
		if v.DisplayName == name {
			id = v.VerifierID
		}
	}
	base := "/tenant/verifiers/" + id
	pages := []verifierFlowPage{
		{"list", getWithLanguage(t, s, "/tenant/verifiers", nil, acceptLanguage)},
		{"detail", getWithLanguage(t, s, base, nil, acceptLanguage)},
		{"register-review", review}, {"credential", credential}, {"credential-replay", replay},
	}
	revokeReview := postFormInLanguage(t, s, base+"/revocation-preview", url.Values{"reason": {reason}}, acceptLanguage)
	revokeForm := verifierForm(t, revokeReview.Body.String(), "expected_revision", "preview_digest", "idempotency_key", "reason")
	revokeForm.Set("confirm_display_name", name)
	pages = append(pages, verifierFlowPage{"revoke-review", revokeReview},
		verifierFlowPage{"revoked", postFormInLanguage(t, s, base+"/revocations", revokeForm, acceptLanguage)},
		verifierFlowPage{"revoked-detail", getWithLanguage(t, s, base, nil, acceptLanguage)})
	for _, page := range pages {
		if page.rec.Code != http.StatusOK || !strings.Contains(page.rec.Body.String(), "</html>") {
			t.Fatalf("%s %s = %d\n%s", acceptLanguage, page.name, page.rec.Code, page.rec.Body.String())
		}
	}
	return pages
}

func TestVerifierPagesFollowTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	for _, locale := range []struct{ tag, name, reason string }{
		{"en", "peer-check-en", "stable gate"},
		{"zh-Hant", "peer-check-zh", "提供 stable 升級門檻"},
	} {
		for _, page := range verifierFlowPages(t, s, st, locale.tag, locale.name, locale.reason) {
			assertOneLanguage(t, "verifier "+page.name, page.rec.Body.String(), locale.tag)
			assertRenderedInterfaceCopy(t, locale.tag+" verifier "+page.name, page.rec.Body.String())
		}
	}
}
