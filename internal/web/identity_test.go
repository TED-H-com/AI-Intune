package web

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestIdentityAcceptanceWeb(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	base := "/machines/" + id
	actions := base + "?section=actions"
	if strings.Contains(get(t, s, actions), "/identity-preview") {
		t.Fatal("identity action without conflict")
	}
	conflictObservation(t, st, id)
	viewer := diskWebRequest(t, s, "GET", actions, nil, diskWebPrincipal(false, false, ""), false)
	if viewer.Code != 200 || strings.Contains(viewer.Body.String(), "action-identity") {
		t.Fatal("identity action visible to viewer")
	}
	if page := getInLanguage(t, s, actions, "en"); !strings.Contains(page, base+"/identity-preview") || !strings.Contains(page, "Accept identity") {
		t.Fatal("missing identity action in conflict")
	}
	dir := os.Getenv("CLAWCTL_INTERFACE_PREVIEW_DIR")
	if dir != "" {
		exportInterfaceFixture(t, dir, "identity-viewer", viewer)
		exportInterfaceFixture(t, dir, "identity-actions", getWithLanguage(t, s, actions, nil, "en"))
	}
	if !strings.Contains(getInLanguage(t, s, base, "en"), "?section=actions#action-identity") {
		t.Fatal("conflict missing next step")
	}
	alternative := postFormInLanguage(t, s, base+"/identity-preview", url.Values{"reason": {"Device rebuilt"}, "kept_hint": {"aaaaaaaaaaaa"}}, "en")
	if alternative.Code != 200 || hiddenFormValue(t, alternative.Body.String(), "kept_hint") != "aaaaaaaaaaaa" {
		t.Fatal("could not review another identity")
	}
	review := url.Values{"reason": {"Device rebuilt"}}
	for _, language := range []string{"zh-Hant", "en"} {
		rec := postFormInLanguage(t, s, base+"/identity-preview", review, language)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("preview HTTP %d", rec.Code)
		}
		page := rec.Body.String()
		assertOneLanguage(t, "identity preview", page, language)
		assertRenderedInterfaceCopy(t, "identity preview", page)
		if dir != "" {
			exportInterfaceFixture(t, dir, "identity-"+language, rec)
		}
		if !strings.Contains(page, "aaaaaaaaaaaa") || !strings.Contains(page, "bbbbbbbbbbbb") {
			t.Fatal("preview omitted identity")
		}
		if language != "en" {
			continue
		}
		form := url.Values{"confirm": {"sample-host-1"}}
		for _, name := range []string{"kept_hint", "reason", "idempotency_key", "preview_digest"} {
			form.Set(name, hiddenFormValue(t, page, name))
		}
		if form.Get("kept_hint") != "bbbbbbbbbbbb" {
			t.Fatal("default is not latest report")
		}
		applied := postForm(t, s, base+"/identity", form)
		if applied.Code != http.StatusSeeOther || applied.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("apply HTTP %d", applied.Code)
		}
	}
	properties := base + "?section=properties"
	page := getInLanguage(t, s, properties, "en")
	if strings.Contains(page, "machine IDs use this identity") || !strings.Contains(page, "Set aside") || !strings.Contains(page, "Accepted") || strings.Contains(get(t, s, actions), "/identity-preview") {
		t.Fatal("resolved identity display incorrect")
	}
	for language, label := range map[string]string{"en": "Accept device identity", "zh-Hant": "接受裝置身分"} {
		history := getInLanguage(t, s, "/audit?denials=all", language)
		if !strings.Contains(history, `<span title="identity-accept">`+label+"</span>") {
			t.Fatalf("missing audit action in %s", language)
		}
		if dir != "" {
			exportInterfaceFixture(t, dir, "identity-resolved-"+language, getWithLanguage(t, s, properties, nil, language))
		}
	}
	now := time.Now().UTC()
	b := batch(now)
	b.Identity.MachineIDHint = "cccccccccccc"
	if err := st.RecordObservation(id, b, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(getInLanguage(t, s, properties, "en"), "2 machine IDs use this identity.") {
		t.Fatal("banner must count only active identities")
	}
}
