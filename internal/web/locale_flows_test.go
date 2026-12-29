package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

// TestMachineFlowPagesRenderInTheRequestLanguage walks the machine flow pages
// in each locale: the review pages for rename, notes, assigned user,
// lifecycle, Tailnet ignore and verifier assignment, the registry cleanup,
// Tailnet and waiting-to-join lists, and the refusal pages Devices, Compliance
// and Apps return. Refusal pages used to declare Traditional Chinese whatever
// the request asked for. Each page must say which language it is in, keep its
// status code, and show nothing from the other language.
func TestMachineFlowPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range machineFlowLanguagePages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				if page.response.Code != page.status || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d, want %d:\n%s", page.name, page.response.Code, page.status, tail(body, 400))
				}
				for label, got := range map[string]string{
					// Result().Header is what was sent with the status line; a
					// header set after WriteHeader never reaches the browser.
					"Content-Language": page.response.Result().Header.Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
					}
				}
				assertOneLanguage(t, page.name, body, test.tag)
				text := html.UnescapeString(body)
				for _, want := range page.says {
					if want := mustText(t, locale, want.ID, want.Args...); !strings.Contains(text, want) {
						t.Errorf("%s does not say %q", page.name, want)
					}
				}
			}
		})
	}
}

type machineFlowLanguagePage struct {
	name     string
	status   int
	response *httptest.ResponseRecorder
	says     []localizedText
}

func machineFlowLanguagePages(t *testing.T, acceptLanguage string) []machineFlowLanguagePage {
	t.Helper()
	s, st := newServer(t)
	id := onlineMachine(t, st, "flow-host")
	stamp := time.Now().UTC().Add(-25 * time.Hour).Format(time.RFC3339)
	if _, err := st.DB().Exec(`INSERT INTO machine_registry(machine_id,display_name,created_at) VALUES('flow-candidate','flow-host',?)`, stamp); err != nil {
		t.Fatal(err)
	}
	jobID, verifier, _ := assignmentFixture(t, st)
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return postFormInLanguage(t, s, path, form, acceptLanguage)
	}
	admin := func(path string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		s.Routes(mux)
		rec := httptest.NewRecorder()
		req := verifiedWebRequest(httptest.NewRequest(http.MethodGet, path, nil), "example.com/cap/clawctl-admin")
		req.Header.Set("Accept-Language", acceptLanguage)
		mux.ServeHTTP(rec, req)
		return rec
	}
	machine, err := st.GetMachine(id)
	if err != nil {
		t.Fatal(err)
	}

	pages := []machineFlowLanguagePage{
		{"rename review", http.StatusOK, post("/machines/"+id+"/display-name-preview", url.Values{
			"display_name": {"flow-host-2"}, "reason": {"relabel"},
		}), []localizedText{localized("flows.rename.heading", machine.DisplayName), localized("flows.rename.impact")}},
		{"notes review", http.StatusOK, post("/machines/"+id+"/notes-preview", url.Values{
			"notes": {"GPU runner"}, "reason": {"purpose"},
		}), []localizedText{localized("flows.notes.heading", machine.DisplayName), localized("flows.notes.impact")}},
		{"lifecycle review", http.StatusOK, post("/machines/"+id+"/lifecycle-preview", url.Values{
			"desired_state": {string(store.MachineLifecycleRetired)}, "expected_revision": {"0"}, "reason": {"replace hardware"},
		}), []localizedText{localized("flows.lifecycle_preview.retire_note"), localized("flows.lifecycle_preview.confirm")}},
		{"verifier assignment review", http.StatusOK, post("/jobs/"+jobID+"/verifier-assignment-preview", url.Values{
			"verifier_id": {verifier.VerifierID}, "reason": {"second opinion"},
		}), []localizedText{localized("flows.verifier_assignment.heading"), localized("flows.verifier_assignment.done.report")}},
		{"registry cleanup", http.StatusOK, admin("/machines/lifecycle"),
			[]localizedText{localized("flows.registry_cleanup.summary"), localized("flows.registry_cleanup.branch.duplicate")}},
		{"waiting to join", http.StatusOK, admin("/machines/join"),
			[]localizedText{localized("flows.join.summary"), localized("flows.join.empty")}},
		{"device refusal", http.StatusNotFound, post("/machines/missing-machine/channel", url.Values{
			"channel": {"stable"}, "confirm": {"missing-machine"}, "expected_revision": {"0"}, "idempotency_key": {"flow-missing-" + acceptLanguage},
		}), []localizedText{localized("flows.channel.failed"), localized("action.refusal.machine_not_found")}},
		{"compliance refusal", http.StatusBadRequest, post("/machines/compliance/policy-preview", url.Values{
			"policy_id": {"empty-floor"}, "reason": {"try it"},
		}), []localizedText{localized("flows.compliance.policy_preview_failed"), localized("flows.back.compliance")}},
		{"apps refusal", http.StatusBadRequest, post("/apps/artifact-fetches/preview", url.Values{}),
			[]localizedText{localized("flows.apps.fetch_preview_failed"), localized("flows.back.apps")}},
	}

	s.SetTailnetStatus(assignedUserWebStatus())
	pages = append(pages, machineFlowLanguagePage{"assigned user review", http.StatusOK,
		post("/machines/"+id+"/assigned-user-preview", url.Values{"user_id": {"42"}, "expected_revision": {"0"}}),
		[]localizedText{localized("flows.assigned_user.heading"), localized("flows.assigned_user.change", localized("devices.assigned_user.none"), "user@example.com")}})

	s.SetTailnetStatus(tailnet.Status{
		Available: true,
		Peers:     []tailnet.Peer{{StableID: "node-phone", Hostname: "phone", IP: "100.64.0.2", OS: "iOS"}},
	})
	pages = append(pages,
		machineFlowLanguagePage{"Tailnet", http.StatusOK, admin("/settings/tailnet"),
			[]localizedText{localized("flows.tailnet_page.summary"), localized("flows.tailnet_page.preview_ignore")}},
		machineFlowLanguagePage{"Tailnet ignore review", http.StatusOK, post("/settings/tailnet/peer-ignore-preview", url.Values{
			"peer_id": {"node-phone"}, "action": {"ignore"}, "days": {"30"}, "reason": {"personal device"},
		}), []localizedText{localized("flows.tailnet_review.heading"), localized("flows.tailnet_review.not_ignored")}},
	)
	return pages
}

// TestMachineFlowPlainErrorsFollowTheRequestLanguage covers the plain-text
// errors on the machine flows: the body is in the request language and the
// status code stays the same.
func TestMachineFlowPlainErrorsFollowTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en", "en"},
		{"zh-Hant", "zh-Hant"},
	} {
		rec := getWithLanguage(t, s, "/machines/lifecycle?cursor=bad", nil, test.acceptLanguage)
		want := mustText(t, navigationLocale(test.tag), "flows.registry_cleanup.query_invalid")
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Content-Language") != test.tag ||
			!refusalMatches(rec, "/machines/lifecycle?cursor=bad", want) {
			t.Errorf("%s: status=%d Content-Language=%q body=%q, want %q", test.tag, rec.Code,
				rec.Header().Get("Content-Language"), rec.Body.String(), want)
		}
	}
}
