package web

import (
	"net/http"
	"net/url"
)

// StepUp is the fresh-MFA form for a console action: where it posts back to,
// the original form fields without factors or credentials, and whether the
// last confirmation failed.
type StepUp struct {
	Action string
	Fields url.Values
	Failed bool
}

// RenderSigninStepUp answers a sign-in action that needs fresh MFA with the
// confirmation form inside the console, under the same 403 status as the
// account step-up form.
func (s *Server) RenderSigninStepUp(w http.ResponseWriter, r *http.Request, form StepUp) {
	s.renderStatus(w, r, http.StatusForbidden, "signin_step_up.html", page{
		TitleText: localized("signins.step_up.title"), Nav: "signins", ReturnTo: "/signins", StepUp: &form,
	})
}
