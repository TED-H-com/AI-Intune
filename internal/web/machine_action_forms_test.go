package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Submit the fields from the selected form, including the revision, digest
// and request key supplied by the device or review page.
func deviceFormValues(t *testing.T, body, path string) url.Values {
	t.Helper()
	_, after, found := strings.Cut(body, `action="`+path+`"`)
	form, _, closed := strings.Cut(after, "</form>")
	if !found || !closed || !strings.Contains(form, `type="submit"`) {
		t.Fatalf("missing form for %s", path)
	}
	values := url.Values{}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
		values.Set(m[1], html.UnescapeString(m[2]))
	}
	return values
}

func TestMonitorOnlyActionFormsPreviewConfirmAndAudit(t *testing.T) {
	for _, tc := range []struct {
		kind                    operator.MachineActionKind
		preview, apply, confirm string
		audit                   store.AuditAction
	}{
		{"rename", "display-name-preview", "display-name", "confirm_display_name", store.AuditMachineRename},
		{"notes", "notes-preview", "notes", "confirm_display_name", store.AuditMachineNotes},
		{"revoke_enrollment_token", "revoke-token/preview", "revoke-token", "", store.AuditRevokeToken},
		{"retire", "lifecycle-preview", "retire", "confirm", store.AuditMachineLifecycle},
		{"restore", "lifecycle-preview", "unretire", "confirm", store.AuditMachineLifecycle},
		{"revoke_credential", "credential-revocation-preview", "credential-revocations", "confirm_display_name", store.AuditAgentCredentialRevoke},
		{"identity_accept", "identity-preview", "identity", "confirm", store.AuditIdentityAccept},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			s, st := newServer(t)
			const name = "sample-host-1"
			var id string
			if tc.kind == operator.MachineActionRevokeEnrollToken {
				var err error
				id, _, err = st.CreateEnrollTokenFor(name, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				id = onlineMachine(t, st, name)
			}
			if _, err := st.DB().Exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", id); err != nil {
				t.Fatal(err)
			}
			if tc.kind == operator.MachineActionIdentityAccept {
				conflictObservation(t, st, id)
			}
			if tc.kind == operator.MachineActionRestore {
				if err := st.RetireMachine(id, st.Now()); err != nil {
					t.Fatal(err)
				}
			}
			base := "/machines/" + id
			page := getInLanguage(t, s, base+"?section=actions", "en")
			if !listsAction(actionsPanel(page), tc.kind) || !strings.Contains(page, `aria-current="location">Actions</a>`) {
				t.Error("missing action row or selected Actions section")
			}
			if strings.Contains(page, `id="action-assigned-user"`) {
				t.Error("monitor-only device shows assigned-user controls")
			}
			input := deviceFormValues(t, page, base+"/"+tc.preview)
			input.Set("reason", "review sample device")
			switch tc.kind {
			case operator.MachineActionRename:
				input.Set("display_name", "sample-host-2")
			case operator.MachineActionNotes:
				input.Set("notes", "sample inventory")
			}
			review := postForm(t, s, base+"/"+tc.preview, input)
			if review.Code != http.StatusOK {
				t.Fatalf("preview status %d", review.Code)
			}
			confirm := deviceFormValues(t, review.Body.String(), base+"/"+tc.apply)
			if tc.confirm != "" {
				confirm.Set(tc.confirm, name)
			}
			if entries, err := st.Audit(id, 10); err != nil || len(entries) != 0 {
				t.Fatalf("before confirmation got %d audit rows, error %v", len(entries), err)
			}
			want := http.StatusSeeOther
			if tc.kind == operator.MachineActionRevokeEnrollToken {
				want = http.StatusOK
			}
			if applied := postForm(t, s, base+"/"+tc.apply, confirm); applied.Code != want {
				t.Fatalf("confirmation status %d, want %d", applied.Code, want)
			}
			entries, err := st.Audit(id, 10)
			if err != nil || len(entries) != 1 || entries[0].Action != tc.audit || !entries[0].OK || entries[0].SourceKind != operator.SourceKindWeb {
				t.Fatalf("expected one successful web %s audit, got %d rows, error %v", tc.audit, len(entries), err)
			}
		})
	}
}
