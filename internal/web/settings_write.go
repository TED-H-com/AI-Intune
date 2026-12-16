package web

import (
	"log"
	"net/http"
	"strconv"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// settingsWriteRefusalTexts says what happened when a console form that
// carries an Idempotency-Key and the revision it was drawn at is refused.
// These forms change a setting in place, so the next step is to reload the
// page rather than to preview again.
var settingsWriteRefusalTexts = map[string]localizedText{
	store.OperatorCodeRevisionConflict:       localized("settings_write.refusal.changed"),
	store.OperatorCodePreconditionRequired:   localized("settings_write.refusal.incomplete"),
	store.OperatorCodeIdempotencyKeyRequired: localized("settings_write.refusal.incomplete"),
	store.OperatorCodeIdempotencyConflict:    localized("settings_write.refusal.key_reused"),
}

// formRevision reads the revision a console form was drawn at. A missing or
// malformed value reads as 0, which the Store refuses as a missing
// precondition.
func formRevision(r *http.Request) int64 {
	revision, err := strconv.ParseInt(r.PostForm.Get("expected_revision"), 10, 64)
	if err != nil {
		return 0
	}
	return revision
}

// renderSettingsWriteRefusal renders a refused settings write in the page
// language. texts names the refusals one form adds to the shared ones. The
// heading names the setting, so the page carries no English subject line.
func (s *Server) renderSettingsWriteRefusal(w http.ResponseWriter, r *http.Request, err error, back string, heading localizedText, texts map[string]localizedText) {
	status, code, _ := operator.HTTPError(err)
	if status == http.StatusInternalServerError {
		log.Printf("%s write failed: %v", back, err)
	}
	detail := operatorRefusal(err)
	if text, ok := texts[code]; ok {
		detail[len(detail)-1] = text
	} else if text, ok := settingsWriteRefusalTexts[code]; ok {
		detail[len(detail)-1] = text
	}
	s.renderRefusal(w, r, status, "", back, heading, detail...)
}

// newFormKey draws a fresh Idempotency-Key for one console form. Only an
// administrator sees the forms, so viewers get no keys.
func newFormKey(admin bool, prefix string) (string, error) {
	if !admin {
		return "", nil
	}
	return operator.NewIdempotencyKey(prefix)
}
