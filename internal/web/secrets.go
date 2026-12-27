package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/secrets"
)

// SetSecretProvider installs the configured registry for status and admin tests.
func (s *Server) SetSecretProvider(provider secrets.SecretProvider) { s.secretProvider = provider }

type secretStatus struct {
	Name   string `json:"name"`
	Ref    string `json:"ref"`
	Status string `json:"status"`
}

// Keep this check shared by HTML and JSON so future operator-admin scopes
// can be added at one boundary. Today's operator Admin capability is supported.
func canReadSecrets(r *http.Request) bool { return accessFromRequest(r).CanAdmin }
func (s *Server) secretsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !canReadSecrets(r) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/secrets", localized("secrets.refusal.access"))
		return
	}
	rows := []secretStatus{}
	if s.secretProvider != nil {
		refs, err := s.secretProvider.List(r.Context(), "")
		if err != nil {
			localizedHTTPError(w, r, http.StatusInternalServerError, localized("secrets.refusal.unavailable"))
			return
		}
		for _, ref := range refs {
			status := "present"
			_, err := s.secretProvider.Get(r.Context(), ref.Ref)
			if err != nil {
				status = "error"
				if errors.Is(err, secrets.ErrMissing) {
					status = "missing"
				}
			}
			rows = append(rows, secretStatus{Name: ref.Name, Ref: ref.Ref, Status: status})
		}
	}
	if r.URL.Path == "/v1/operator/secrets" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rows)
		return
	}
	status := secrets.BackendStatus{}
	if p, ok := s.secretProvider.(interface{ BWSStatus() secrets.BackendStatus }); ok {
		status = p.BWSStatus()
	}
	s.render(w, r, "secrets.html", page{Title: "Secrets", TitleText: localized("secrets.heading"), Nav: "secrets", Secrets: rows, BWSState: bwsStateLabel(status)})
}

// bwsErrorLabels names each closed-vocabulary error class that the Bitwarden
// Secrets Manager backend reports.
var bwsErrorLabels = map[string]string{
	"token_unavailable": "secrets.bws.error.token_unavailable",
	"timeout":           "secrets.bws.error.timeout",
	"command_failed":    "secrets.bws.error.command_failed",
	"invalid_json":      "secrets.bws.error.invalid_json",
	"ambiguous_key":     "secrets.bws.error.ambiguous_key",
	"ambiguous_project": "secrets.bws.error.ambiguous_project",
	"cache_io":          "secrets.bws.error.cache_io",
}

// bwsStateLabel states the Bitwarden Secrets Manager backend on the secrets
// page. An error class the console does not know reads as unrecognized, so
// the page never shows a raw class.
func bwsStateLabel(status secrets.BackendStatus) localizedText {
	var issue localizedText
	if id, known := bwsErrorLabels[status.LastErrorClass]; known {
		issue = localized(id)
	} else if status.LastErrorClass != "" {
		issue = localized("secrets.bws.error.unrecognized")
	}
	switch {
	case !status.Configured:
		return localized("secrets.bws.not_configured")
	case status.Reachable && issue.ID == "":
		return localized("secrets.bws.connected")
	case status.Reachable:
		return localized("secrets.bws.connected_issue", issue)
	case issue.ID != "":
		return localized("secrets.bws.unreachable_issue", issue)
	default:
		return localized("secrets.bws.not_checked")
	}
}

// secretStatusIDs names each status a secret reference can report.
var secretStatusIDs = map[string]string{
	"present": "secrets.status.present",
	"missing": "secrets.status.missing",
	"error":   "secrets.status.error",
}

func secretStatusText(status string) displayText { return codeText(secretStatusIDs, status) }

func init() { funcs["secretStatusText"] = secretStatusText }

// secretTest accepts only references already present in the configured inventory.
func (s *Server) secretTest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !canReadSecrets(r) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/secrets", localized("secrets.refusal.access"))
		return
	}
	if r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/secrets", localized("secrets.refusal.origin"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if r.ParseForm() != nil {
		s.renderRequestRefusal(w, r, http.StatusBadRequest, "/secrets", localized("secrets.refusal.form"))
		return
	}
	if s.secretProvider == nil {
		s.renderRequestRefusal(w, r, http.StatusNotFound, "/secrets", localized("secrets.refusal.not_found"))
		return
	}
	refs, e := s.secretProvider.List(r.Context(), "")
	if e != nil {
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("secrets.refusal.unavailable"))
		return
	}
	for _, ref := range refs {
		if ref.Ref != r.FormValue("ref") {
			continue
		}
		status, err := s.operator.TestSecret(r.Context(), ref, s.secretProvider, operator.ActorFromRequest(r, operator.SourceKindWeb))
		if err != nil {
			localizedHTTPError(w, r, http.StatusInternalServerError, localized("secrets.refusal.test_unavailable"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(secretStatus{ref.Name, ref.Ref, status})
		return
	}
	s.renderRequestRefusal(w, r, http.StatusNotFound, "/secrets", localized("secrets.refusal.not_found"))
}
