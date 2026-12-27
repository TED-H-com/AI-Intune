package web

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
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
	if strings.Contains(page, "machine IDs use this identity") || strings.Contains(page, "machine identities.") || !strings.Contains(page, "Set aside") || !strings.Contains(page, "Accepted") || strings.Contains(get(t, s, actions), "/identity-preview") {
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
	if !strings.Contains(getInLanguage(t, s, properties, "en"), "This device reports 2 machine identities.") {
		t.Fatal("banner must count only active identities")
	}
}

func TestIdentityConflictCopy(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	conflictObservation(t, st, id)
	for _, tc := range []struct{ lang, reason, finding, count, fallback string }{
		{"en", "Identity conflict: this device reports more than one machine identity", "This device reports more than one machine identity", "This device reports 2 machine identities.", "This device reports more than one machine identity."},
		{"zh-Hant", "身分衝突：這台裝置回報了一個以上的機器身分", "這台裝置回報了一個以上的機器身分", "這台裝置回報了 2 個機器身分。", "這台裝置回報了一個以上的機器身分"},
	} {
		body := getInLanguage(t, s, "/machines/"+id, tc.lang)
		for _, want := range []string{tc.reason, tc.finding, tc.count} {
			if !strings.Contains(body, want) {
				t.Errorf("%s device missing %q", tc.lang, want)
			}
		}
		if got := mustText(t, navigationLocale(tc.lang), "dashboard.reason.identity_conflict"); got != tc.fallback {
			t.Errorf("%s conflict fallback = %q", tc.lang, got)
		}
	}
}

func TestIdentityHistory(t *testing.T) {
	const (
		oldReason    = "Identity conflict: more than one device uses the same device ID; both rows are kept"
		oldReasonZH  = "身分衝突：同一個裝置 ID 被一台以上的機器使用，兩列都保留"
		oldFinding   = "More than one device uses the same identity"
		oldFindingZH = "多台機器使用同一個身分"
	)
	live := state.Derive(state.Facts{Conflict: true})
	for _, tc := range []struct{ stored, en, zh string }{
		{live.Reason, "Identity conflict: this device reports more than one machine identity", "身分衝突：這台裝置回報了一個以上的機器身分"},
		{live.Findings[0].Message, "This device reports more than one machine identity", "這台裝置回報了一個以上的機器身分"},
		{oldReason, oldReason, oldReasonZH},
		{"身分衝突：同一個 machine_id 被一台以上的機器使用，兩列都保留", oldReason, oldReasonZH},
		{oldFinding, oldFinding, oldFindingZH},
		{oldFindingZH, oldFinding, oldFindingZH},
	} {
		t.Run(tc.stored, func(t *testing.T) {
			s, st := newServer(t)
			id := onlineMachine(t, st, "sample-host-1")
			if err := st.RecordStateTransition(id, state.IdentityConflict, tc.stored, time.Now().UTC().Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			for lang, want := range map[string]string{"en": tc.en, "zh-Hant": tc.zh} {
				for _, suffix := range []string{"", "/timeline"} {
					if !strings.Contains(getInLanguage(t, s, "/machines/"+id+suffix, lang), want) {
						t.Errorf("%s device%s missing %q", lang, suffix, want)
					}
				}
			}
		})
	}
}

// The state record is written at the Hub's next assessment. Until then the
// recorded state is not the device's state and is not called ongoing.
func TestStateHistoryOngoingIsTheCurrentState(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	if err := st.RecordStateTransition(id, state.Unreachable, "no check-in", time.Now().UTC().Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if page := getInLanguage(t, s, "/machines/"+id, "en"); strings.Contains(page, "Ongoing") || !strings.Contains(page, ">Unreachable</td>") {
		t.Error("a recorded state the device has left is called ongoing")
	}
	detail, err := st.Detail(id, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordStateTransition(id, detail.State, detail.Reason, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if page := getInLanguage(t, s, "/machines/"+id, "en"); !strings.Contains(page, ">Ongoing</td>") {
		t.Error("the device's current state is not called ongoing")
	}
}

func TestIdentityConsoleReceiptAndHistory(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	conflictObservation(t, st, id)
	at := time.Now().UTC().Add(-time.Second)
	report := batch(at)
	report.Identity.MachineIDHint = "bbbbbbbbbbbb"
	if err := st.RecordObservation(id, report, at); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec("INSERT INTO hub_accounts(account_id,username,password_hash,created_at) VALUES('sample-id','sample-operator','',?)", time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	p := diskWebPrincipal(true, true, "sample-id")
	p.TailnetUserLogin = "sample-operator"
	base := "/machines/" + id
	review := url.Values{"reason": {"Device rebuilt"}, "kept_hint": {"bbbbbbbbbbbb"}}
	preview := settingsWriteRequest(t, s, "POST", base+"/identity-preview", review, p, "zh-Hant")
	if preview.Code != http.StatusOK {
		t.Fatalf("preview HTTP %d", preview.Code)
	}
	form := diskWebHidden(t, preview.Body.String(), "kept_hint", "reason", "idempotency_key", "preview_digest")
	form.Set("confirm", "sample-host-1")
	if applied := settingsWriteRequest(t, s, "POST", base+"/identity", form, p, "zh-Hant"); applied.Code != http.StatusSeeOther {
		t.Fatalf("apply HTTP %d", applied.Code)
	}
	for lang, label := range map[string]string{"en": "Accept device identity", "zh-Hant": "接受裝置身分"} {
		receipt := getInLanguage(t, s, base+"?section=properties", lang)
		if !strings.Contains(receipt, p.TailnetUserLogin) || !strings.Contains(receipt, review.Get("kept_hint")) || strings.Contains(receipt, p.StableSubject()) {
			t.Errorf("%s identity receipt missing account name or kept identity", lang)
		}
		for _, path := range []string{base + "/timeline", "/audit?machine_id=" + id} {
			page := getInLanguage(t, s, path, lang)
			for _, want := range []string{label, p.TailnetUserLogin, review.Get("kept_hint"), review.Get("reason")} {
				if !strings.Contains(page, want) {
					t.Errorf("%s %s missing %s", lang, path, want)
				}
			}
			evidence := []string{"Identities reported: bbbbbbbbbbbb ", " UTC (2 reports, kept); aaaaaaaaaaaa ", " UTC (1 report)"}
			if lang == "zh-Hant" {
				evidence = []string{"回報的身分：bbbbbbbbbbbb ", " UTC（回報 2 次，已保留）；aaaaaaaaaaaa ", " UTC（回報 1 次）"}
			}
			for _, want := range evidence {
				if !strings.Contains(page, want) {
					t.Errorf("%s %s missing %q", lang, path, want)
				}
			}
			if strings.HasPrefix(path, "/audit") && !strings.Contains(page, p.StableSubject()) {
				t.Errorf("%s missing stable audit principal", lang)
			}
		}
	}
}
