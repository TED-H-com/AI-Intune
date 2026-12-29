package web

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type diskSetupPage struct {
	Machine   string
	Inventory store.MachineDisks
	Manage    bool
	Owner     string
	Error     string
	// Keys holds one idempotency key per pending job's cancel form, so a
	// double click replays the first cancel instead of refusing the second.
	Keys map[string]string
	// Locale is the page's language; render sets it so the panel speaks the
	// language of the machine page that includes it.
	Locale navigationLocaleView
}

// diskSetupReview is the page between choosing a disk and approving it: it
// shows the disk as the machine last reported it and carries the digest
// that binds the approval to exactly that disk and setup.
type diskSetupReview struct {
	Machine        string
	Preview        store.DiskSetupPreview
	IdempotencyKey string
}

// diskSetupRefusalTexts say what happened for refusals only disk setup
// gives, in words that point at the next step.
var diskSetupRefusalTexts = map[string]localizedText{
	store.OperatorCodeDiskNotReady:           localized("flows.disk_setup.refusal.not_ready"),
	store.OperatorCodeDiskSetupInvalid:       localized("flows.disk_setup.refusal.invalid"),
	store.OperatorCodeDiskSetupActive:        localized("flows.disk_setup.refusal.active"),
	store.OperatorCodeDiskSetupNotFound:      localized("flows.disk_setup.refusal.not_found"),
	store.OperatorCodeDiskSetupNotPending:    localized("flows.disk_setup.refusal.not_pending"),
	store.OperatorCodePreconditionFailed:     localized("flows.disk_setup.refusal.changed"),
	store.OperatorCodePreconditionRequired:   localized("flows.certificates.refusal.reload"),
	store.OperatorCodeIdempotencyConflict:    localized("flows.certificates.refusal.form_used"),
	store.OperatorCodeIdempotencyKeyRequired: localized("flows.certificates.refusal.reload"),
}

// diskSetupStoreSentence lists the refusals whose Store sentence says more
// than the catalog text: which field is wrong, or what the job became.
var diskSetupStoreSentence = map[string]bool{
	store.OperatorCodeDiskNotReady:        true,
	store.OperatorCodeDiskSetupInvalid:    true,
	store.OperatorCodeDiskSetupNotPending: true,
	store.OperatorCodePreconditionFailed:  true,
}

var diskSetupStateIDs = map[string]string{
	"pending":   "machine.disks.state.pending",
	"delivered": "machine.disks.state.delivered",
	"done":      "machine.disks.state.done",
	"refused":   "machine.disks.state.refused",
	"failed":    "machine.disks.state.failed",
	"expired":   "machine.disks.state.expired",
}

func diskSetupStateID(state string) string {
	if id, ok := diskSetupStateIDs[state]; ok {
		return id
	}
	return "machine.disks.state.unknown"
}

func (s *Server) diskSetupRoutes(mux *http.ServeMux) []string {
	routes := []string{"POST /machines/{id}/disks/approve", "POST /machines/{id}/disks/cancel", "GET /v1/operator/machines/{id}/disks"}
	for _, route := range routes {
		mux.HandleFunc(route, s.diskSetup)
	}
	return routes
}

// diskSetup serves the disk inventory read and the two disk setup writes.
// An approve without confirm=yes is the review step: it changes nothing and
// shows the disk as last reported, with the digest and key the approval
// must carry.
func (s *Server) diskSetup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := "/machines/" + url.PathEscape(id) + "#disks"
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok || !p.Has(operatorauth.View) || r.Method == "POST" && !humanWebAdmin(r) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, back, localized("flows.disk_setup.refusal.access"))
		return
	}
	if r.Method == "POST" && p.AuthMethod == operatorauth.AuthMethodLocalAccountSession && !p.ActionMFAAuthorized && !operatorauth.MFAWithin(p.MFAVerifiedAt, time.Now(), operatorauth.DangerousMFAWindow) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, back, localized("flows.disk_setup.refusal.mfa"))
		return
	}
	inventory, err := s.store.MachineDisks(id)
	if err != nil {
		if r.Method == http.MethodPost {
			s.renderRefusal(w, r, http.StatusNotFound, "", "/machines", localized("action.refusal.machine_not_found"))
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if r.Method == "GET" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(inventory)
		return
	}
	if !operatorWebForm(w, r, nil, "device", "mount_point", "fstype", "label", "owner", "job_id", "confirm", "preview_digest", "idempotency_key") {
		s.renderRequestRefusal(w, r, http.StatusBadRequest, back, localized("flows.disk_setup.refusal.form"))
		return
	}
	audit := store.AuditEntry{At: time.Now().UTC()}
	operator.ApplyActor(&audit, operator.ActorFromRequest(r, operator.SourceKindWeb))
	request := store.DiskSetupRequest{Device: r.PostForm.Get("device"), MountPoint: r.PostForm.Get("mount_point"),
		FSType: r.PostForm.Get("fstype"), Label: r.PostForm.Get("label"), Owner: r.PostForm.Get("owner")}
	var receipt store.DiskSetupReceipt
	switch {
	case r.URL.Path == "/machines/"+id+"/disks/cancel":
		receipt, err = s.store.DiskSetupCancel(id, store.DiskSetupCancellation{JobID: r.PostForm.Get("job_id"),
			PreviewDigest: r.PostForm.Get("preview_digest"), IdempotencyKey: r.PostForm.Get("idempotency_key"), Audit: audit})
	case r.PostForm.Get("confirm") != "yes":
		preview, err := s.store.PreviewDiskSetup(id, request)
		if err != nil {
			s.diskSetupRefusal(w, r, back, err)
			return
		}
		key, err := operator.NewIdempotencyKey("web-disk-setup")
		if err != nil {
			s.fail(w, r, "Review disk setup", err)
			return
		}
		s.render(w, r, "disk_setup_review.html", page{
			ReturnTo: "/machines/" + url.PathEscape(id),
			Title:    "Review disk setup " + preview.Job.Device, TitleText: localized("flows.disk_setup.review.page", preview.Job.Device),
			Nav: "machines-detail", Now: time.Now().Local().Format("2006-01-02 15:04"),
			DiskSetupReview: &diskSetupReview{Machine: id, Preview: preview, IdempotencyKey: key},
		})
		return
	default:
		receipt, err = s.store.DiskSetupApprove(id, store.DiskSetupApproval{DiskSetupRequest: request,
			PreviewDigest: r.PostForm.Get("preview_digest"), IdempotencyKey: r.PostForm.Get("idempotency_key"), Audit: audit})
	}
	if err != nil {
		s.diskSetupRefusal(w, r, back, err)
		return
	}
	if receipt.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func (s *Server) diskSetupRefusal(w http.ResponseWriter, r *http.Request, back string, err error) {
	status, code, _ := operator.HTTPError(err)
	if status == http.StatusInternalServerError {
		log.Printf("disk setup %s failed: %v", r.URL.Path, err)
	}
	if rejection, ok := err.(*store.OperatorRequestError); ok && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	detail := operatorRefusal(err)
	if text, ok := diskSetupRefusalTexts[code]; ok {
		// The Store's own sentence names the field or the new job state;
		// English pages show it, other languages show the catalog text.
		if rejection, ok := err.(*store.OperatorRequestError); ok && rejection.Detail != "" && diskSetupStoreSentence[code] {
			detail[len(detail)-1] = englishSourceText{rejection.Detail, text}
		} else {
			detail[len(detail)-1] = text
		}
	} else if status < http.StatusInternalServerError {
		detail[len(detail)-1] = localized("flows.disk_setup.failed.detail")
	}
	s.renderRefusal(w, r, status, r.PathValue("id"), back, localized("flows.disk_setup.failed"), detail...)
}
