package web

import (
	"github.com/TED-H-com/AI-Intune/internal/certificates"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"log"
	"net/http"
	"strconv"
	"strings"
)

type certificatesPage struct {
	Items  []certificates.Status
	Edit   certificates.Monitor
	Manage bool
	// Keys holds one Idempotency-Key per monitor row form and EditKey the
	// key for the add or edit form, so a repeated submit replays the first
	// answer instead of changing the monitor twice.
	Keys    map[string]string
	EditKey string
}

// certificateRefusalTexts say what happened for refusals only certificate
// monitors give, in words that point at the next step on this page.
var certificateRefusalTexts = map[string]localizedText{
	store.OperatorCodeCertificateInvalid:     localized("flows.certificates.refusal.invalid"),
	store.OperatorCodeCertificateNotFound:    localized("flows.certificates.refusal.not_found"),
	store.OperatorCodeCertificateLimit:       localized("flows.certificates.refusal.limit"),
	store.OperatorCodePreconditionRequired:   localized("flows.certificates.refusal.changed"),
	"REVISION_CONFLICT":                      localized("flows.certificates.refusal.changed"),
	store.OperatorCodeIdempotencyConflict:    localized("flows.certificates.refusal.form_used"),
	store.OperatorCodeIdempotencyKeyRequired: localized("flows.certificates.refusal.reload"),
}

func (s *Server) certificateRoutes(mux *http.ServeMux) []string {
	routes := []string{"GET /tenant/certificates", "POST /tenant/certificates"}
	for _, route := range routes {
		mux.HandleFunc(route, s.certificates)
	}
	return routes
}
func (s *Server) certificates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	manage := ok && p.Has(operatorauth.Admin)
	if r.Method == http.MethodPost {
		refuse := func(status int, detail ...displayText) {
			s.renderRefusal(w, r, status, "", "/tenant/certificates", localized("flows.certificates.save_failed"), detail...)
		}
		if !manage || !p.Has(operatorauth.View) {
			refuse(http.StatusForbidden, localized("certificates.refusal.access"))
			return
		}
		if !operatorWebForm(w, r, nil, "operation", "id", "revision", "endpoint", "expected", "owner", "notes", "days", "idempotency_key") {
			refuse(http.StatusBadRequest, localized("certificates.refusal.form"))
			return
		}
		revision, _ := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
		write := store.CertificateWriteRequest{ID: r.PostForm.Get("id"), Revision: revision, IdempotencyKey: r.PostForm.Get("idempotency_key")}
		switch r.PostForm.Get("operation") {
		case "delete", "probe":
			write.Operation = r.PostForm.Get("operation")
		case "save":
			write.Operation = "update"
			if write.ID == "" {
				write.Operation = "create"
			}
			c := certificates.Config{Endpoint: strings.TrimSpace(r.PostForm.Get("endpoint")), Expected: strings.Fields(strings.ReplaceAll(r.PostForm.Get("expected"), ",", " ")), Owner: r.PostForm.Get("owner"), Notes: r.PostForm.Get("notes")}
			for _, v := range strings.Fields(strings.ReplaceAll(r.PostForm.Get("days"), ",", " ")) {
				n, e := strconv.Atoi(v)
				if e != nil {
					refuse(http.StatusBadRequest, localized("certificates.refusal.days"))
					return
				}
				c.Days = append(c.Days, n)
			}
			write.Config = c
		default:
			refuse(http.StatusBadRequest, localized("certificates.refusal.action"))
			return
		}
		out, err := s.operator.CertificateWrite(write, operator.ActorFromRequest(r, operator.SourceKindWeb))
		if err != nil {
			status, code, _ := operator.HTTPError(err)
			if status == http.StatusInternalServerError {
				log.Printf("certificate monitor %s failed: %v", write.Operation, err)
			}
			detail := operatorRefusal(err)
			if text, ok := certificateRefusalTexts[code]; ok {
				detail[len(detail)-1] = text
			} else if status < http.StatusInternalServerError {
				detail[len(detail)-1] = localized("flows.certificates.save_failed.detail")
			}
			refuse(status, detail...)
			return
		}
		if out.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
		}
		http.Redirect(w, r, "/tenant/certificates", http.StatusSeeOther)
		return
	}
	if !ok || !p.Has(operatorauth.View) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/tenant/certificates", localized("certificates.refusal.access"))
		return
	}
	items, err := s.operator.CertificateRead()
	if err != nil {
		s.fail(w, r, "Unable to load certificates", err)
		return
	}
	v := &certificatesPage{Manage: manage, Items: []certificates.Status{}, Keys: map[string]string{}}
	v.Edit.Days = []int{30, 14, 7}
	for _, m := range items {
		v.Items = append(v.Items, m)
		if m.ID == r.URL.Query().Get("edit") {
			v.Edit = m.Monitor
		}
	}
	if manage {
		for _, m := range items {
			if v.Keys[m.ID], err = operator.NewIdempotencyKey("web-certificate"); err != nil {
				s.fail(w, r, "Unable to load certificates", err)
				return
			}
		}
		if v.EditKey, err = operator.NewIdempotencyKey("web-certificate"); err != nil {
			s.fail(w, r, "Unable to load certificates", err)
			return
		}
	}
	certificates.Sort(v.Items)
	s.render(w, r, "certificates.html", page{Title: "Certificates", TitleText: localized("certificates.heading"), Nav: "tenant-certificates", Certificates: v})
}
