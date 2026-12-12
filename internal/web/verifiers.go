package web

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// verifiersBack is the verifier registry list. Every verifier page and every
// refusal on it returns here or to one verifier's detail page.
const verifiersBack = "/tenant/verifiers"

// verifierRoutes serves the verifier registry: the credentials that report job
// evidence from outside the job's own machine. Every read and write goes
// through the operator service the API and CLI use; the web adds no store
// logic and no audit rows of its own.
func (s *Server) verifierRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /tenant/verifiers", s.verifiers},
		{"GET /tenant/verifiers/{id}", s.verifier},
		{"POST /tenant/verifiers/preview", s.previewVerifier},
		{"POST /tenant/verifiers", s.registerVerifier},
		{"POST /tenant/verifiers/{id}/revocation-preview", s.previewVerifierRevocation},
		{"POST /tenant/verifiers/{id}/revocations", s.revokeVerifier},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

// verifierKindTexts names each kind and says what its failure domain must be.
var verifierKindTexts = map[string]struct{ label, hint string }{
	store.VerifierKindFleetPeerAgent:    {"verifiers.kind.fleet_peer_agent", "verifiers.kind.fleet_peer_agent.hint"},
	store.VerifierKindHubProber:         {"verifiers.kind.hub_prober", "verifiers.kind.hub_prober.hint"},
	store.VerifierKindExternalJobRunner: {"verifiers.kind.external_job_runner", "verifiers.kind.external_job_runner.hint"},
}

func verifierKind(kind string) localizedText {
	if text, ok := verifierKindTexts[kind]; ok {
		return localized(text.label)
	}
	return localized("verifiers.kind.unknown", kind)
}

// verifierDomainIsMachine reports whether a failure domain names a registry
// row, so the page can link it to that device.
func verifierDomainIsMachine(kind, domain string) bool {
	switch kind {
	case store.VerifierKindFleetPeerAgent:
		return true
	case store.VerifierKindHubProber:
		return domain != store.VerifierUnenrolledHubDomain
	default:
		return false
	}
}

func verifierTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05 MST") }

// verifierRow is one registry row as the list and detail pages show it.
type verifierRow struct {
	operator.VerifierItem
	KindText        localizedText
	Revoked         bool
	DomainIsMachine bool
	Created         string
	RevokedText     string
	LastReport      localizedText
}

func newVerifierRow(item operator.VerifierItem) verifierRow {
	row := verifierRow{
		VerifierItem: item, KindText: verifierKind(item.Kind),
		Revoked:         item.State == store.VerifierStateRevoked,
		DomainIsMachine: verifierDomainIsMachine(item.Kind, item.FailureDomain),
		Created:         verifierTime(item.CreatedAt),
		LastReport:      localized("time.never"),
	}
	if item.RevokedAt != nil {
		row.RevokedText = verifierTime(*item.RevokedAt)
	}
	if item.LastSeenAt != nil {
		row.LastReport = relativeTime(*item.LastSeenAt)
	}
	return row
}

type verifierKindOption struct {
	Kind        string
	Label, Hint localizedText
}

// verifierListView is the registry page. Register is nil unless the operator
// may register a verifier.
type verifierListView struct {
	Active, Revoked int
	Rows            []verifierRow
	Register        *verifierRegisterForm
}

type verifierRegisterForm struct {
	Kinds []verifierKindOption
	// Machines suggests failure domains for the kinds that need a device ID.
	Machines []operator.MachineSummary
}

type verifierDetailView struct {
	verifierRow
	JobsWithEvidence     int64
	GrantsDeploymentGate bool
}

type verifierRegisterReview struct {
	store.OperatorVerifierPreviewResult
	KindText       localizedText
	Reason         string
	IdempotencyKey string
}

type verifierRevokeReview struct {
	operator.VerifierRevocationPreviewResult
	KindText       localizedText
	Created        string
	Reason         string
	IdempotencyKey string
}

// verifierCredentialView is the page that shows a new verifier's bearer. Only
// a fresh registration fills Credential; a replay shows recovery steps.
type verifierCredentialView struct {
	VerifierID, DisplayName, FailureDomain string
	KindText                               localizedText
	Created                                string
	Credential                             string
	SecretAvailable                        bool
	Endpoint                               string
}

// verifierReportEndpoint is the verifier-plane route that accepts the bearer.
const verifierReportEndpoint = "POST /v1/verifications"

func (s *Server) verifiers(w http.ResponseWriter, r *http.Request) {
	result, err := s.operator.Verifiers()
	if err != nil {
		s.fail(w, "讀取驗證者名冊失敗", err)
		return
	}
	view := &verifierListView{Active: result.Active, Revoked: result.Revoked}
	for _, item := range result.Verifiers {
		view.Rows = append(view.Rows, newVerifierRow(item))
	}
	if accessFromRequest(r).CanAdmin {
		machines, err := s.operator.ListMachinesPage(operator.MachineListRequest{
			Lifecycle: operator.MachineLifecycleActive, Limit: operator.MaxMachineReadLimit,
		}, time.Now().UTC())
		if err != nil {
			s.fail(w, "讀取機器名冊失敗", err)
			return
		}
		view.Register = &verifierRegisterForm{Machines: machines.Items}
		for _, kind := range []string{store.VerifierKindFleetPeerAgent, store.VerifierKindHubProber, store.VerifierKindExternalJobRunner} {
			// Without --hub-host the Hub cannot name its own failure domain, so
			// it refuses every Hub probe; the form does not offer one.
			if kind == store.VerifierKindHubProber && strings.TrimSpace(s.hubHost) == "" {
				continue
			}
			text := verifierKindTexts[kind]
			view.Register.Kinds = append(view.Register.Kinds, verifierKindOption{
				Kind: kind, Label: localized(text.label), Hint: localized(text.hint),
			})
		}
	}
	s.render(w, r, "verifiers.html", page{
		TitleText: localized("verifiers.heading"), Nav: "tenant-verifiers",
		Now: time.Now().Local().Format("2006-01-02 15:04"), Verifiers: view,
	})
}

func (s *Server) verifier(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	detail, err := s.operator.VerifierDetail(id)
	if err != nil {
		s.verifierRefusal(w, r, "detail", id, verifiersBack, localized("verifiers.detail.unavailable"), err)
		return
	}
	s.render(w, r, "verifier.html", page{
		TitleText: localized("verifiers.detail.heading", detail.Item.DisplayName), Nav: "tenant-verifiers",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		Verifier: &verifierDetailView{
			verifierRow:      newVerifierRow(detail.Item),
			JobsWithEvidence: detail.JobsWithEvidence, GrantsDeploymentGate: detail.GrantsDeploymentGate,
		},
	})
}

// previewVerifier changes nothing. It freezes the reviewed intent's digest and
// mints the one request key the confirmation must reuse, so a refresh or a
// second submit replays instead of minting a second credential.
func (s *Server) previewVerifier(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	name := strings.TrimSpace(r.FormValue("display_name"))
	failed := localized("verifiers.register.preview_failed")
	reason, err := boundedtext.Reason(r.FormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, name, verifiersBack, failed, localized("action.refusal.reason"))
		return
	}
	preview, err := s.operator.PreviewVerifier(operator.VerifierPreviewRequest{
		Kind: r.FormValue("kind"), DisplayName: name,
		FailureDomain: strings.TrimSpace(r.FormValue("failure_domain")), HubHost: s.hubHost,
	})
	if err != nil {
		s.verifierRefusal(w, r, "register preview", name, verifiersBack, failed, err)
		return
	}
	// The review page states this policy as fact; a different policy must not
	// render under the same words.
	if preview.PreviewDigest == "" || preview.SeparationRule != store.OperatorVerifierSeparationRule ||
		preview.CredentialDelivery != store.OperatorVerifierCredentialOneTime || !preview.RevocationKeepsRow {
		log.Printf("operator verifier register preview returned an unexpected policy")
		s.renderRefusal(w, r, http.StatusInternalServerError, name, verifiersBack, failed, localized("action.refusal.internal"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-verifier-register")
	if err != nil {
		log.Printf("operator verifier register preview failed to generate idempotency key: %v", err)
		s.renderRefusal(w, r, http.StatusInternalServerError, name, verifiersBack, failed, localized("action.refusal.internal"))
		return
	}
	s.render(w, r, "verifier_register_review.html", page{
		TitleText: localized("verifiers.register_review.heading", preview.DisplayName), Nav: "tenant-verifiers",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		VerifierRegisterReview: &verifierRegisterReview{
			OperatorVerifierPreviewResult: preview, KindText: verifierKind(preview.Kind),
			Reason: reason, IdempotencyKey: key,
		},
	})
}

// registerVerifier creates the verifier and shows its bearer this one time.
// The Hub keeps only the bearer's hash, the response is not cached, and a
// resubmit replays the receipt without the bearer.
func (s *Server) registerVerifier(w http.ResponseWriter, r *http.Request) {
	// Production's operator boundary sets this globally; keep the
	// secret-bearing handler safe when embedded or tested without it.
	w.Header().Set("Cache-Control", "no-store")
	name := r.FormValue("display_name")
	failed := localized("verifiers.register.failed")
	result, err := s.operator.RegisterVerifier(operator.VerifierCreateRequest{
		Kind: r.FormValue("kind"), DisplayName: name, FailureDomain: r.FormValue("failure_domain"),
		HubHost: s.hubHost, PreviewDigest: r.FormValue("preview_digest"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.verifierRefusal(w, r, "register", name, verifiersBack, failed, err)
		return
	}
	if err := validateVerifierCreateRenderResult(result); err != nil {
		// Never log the result: a malformed fresh result may hold the bearer.
		// The flags are enough to diagnose a service-contract bug.
		log.Printf("operator verifier register returned inconsistent result: %v (replayed=%t secret_available=%t recovery_required=%t)",
			err, result.Replayed, result.SecretAvailable, result.RecoveryRequired)
		s.renderRefusal(w, r, http.StatusInternalServerError, result.DisplayName, verifiersBack,
			localized("verifiers.credential.not_shown"), localized("verifiers.credential.not_shown.detail"))
		return
	}
	s.render(w, r, "verifier_credential.html", page{
		TitleText: localized("verifiers.credential.heading", result.DisplayName), Nav: "tenant-verifiers",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		VerifierCredential: &verifierCredentialView{
			VerifierID: result.VerifierID, DisplayName: result.DisplayName, FailureDomain: result.FailureDomain,
			KindText: verifierKind(result.Kind), Created: verifierTime(result.CreatedAt),
			Credential: result.Credential, SecretAvailable: result.SecretAvailable,
			Endpoint: verifierReportEndpoint,
		},
	})
}

// validateVerifierCreateRenderResult holds the service to its two success
// shapes: a fresh result with exactly one bearer, or a replay with none and
// the revoke-and-register recovery.
func validateVerifierCreateRenderResult(result operator.VerifierCreateResult) error {
	if result.VerifierID == "" || result.DisplayName == "" || result.CreatedAt.IsZero() {
		return errors.New("missing verifier identity")
	}
	if result.Replayed {
		if result.Credential != "" || result.SecretAvailable || !result.RecoveryRequired ||
			result.RecoveryAction != store.OperatorVerifierRecoveryRevokeAndRegister {
			return errors.New("replay did not redact the credential or prescribe recovery")
		}
		return nil
	}
	if result.Credential == "" || !result.SecretAvailable || result.RecoveryRequired || result.RecoveryAction != "" {
		return errors.New("fresh result did not contain exactly one credential")
	}
	return nil
}

func (s *Server) previewVerifierRevocation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := verifiersBack + "/" + id
	failed := localized("verifiers.revoke.preview_failed")
	reason, err := boundedtext.Reason(r.FormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, back, failed, localized("action.refusal.reason"))
		return
	}
	preview, err := s.operator.PreviewVerifierRevocation(operator.VerifierRevocationPreviewRequest{VerifierID: id})
	if err != nil {
		s.verifierRefusal(w, r, "revocation preview", id, back, failed, err)
		return
	}
	if preview.VerifierID != id || preview.PreviewDigest == "" || !preview.RegistryRowRetained ||
		!preview.EvidenceRetained || preview.DisplayNameReusable {
		log.Printf("operator verifier revocation preview returned an unexpected result verifier=%s", id)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, back, failed, localized("action.refusal.internal"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-verifier-revoke")
	if err != nil {
		log.Printf("operator verifier revocation preview failed to generate idempotency key verifier=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, back, failed, localized("action.refusal.internal"))
		return
	}
	s.render(w, r, "verifier_revoke_review.html", page{
		TitleText: localized("verifiers.revoke_review.heading", preview.DisplayName), Nav: "tenant-verifiers",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		VerifierRevokeReview: &verifierRevokeReview{
			VerifierRevocationPreviewResult: preview, KindText: verifierKind(preview.Kind),
			Created: verifierTime(preview.CreatedAt), Reason: reason, IdempotencyKey: key,
		},
	})
}

// revokeVerifier stops the reviewed verifier's bearer. The registry row and
// every report it already sent stay; the operator service owns the atomic
// update, receipt, idempotency entry and audit row.
func (s *Server) revokeVerifier(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := verifiersBack + "/" + id
	var expected *int64
	if revision, err := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64); err == nil {
		expected = &revision
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	result, err := s.operator.RevokeVerifier(operator.VerifierRevocationRequest{
		VerifierID: id, ExpectedRevision: expected,
		ConfirmDisplayName: r.FormValue("confirm_display_name"),
		PreviewDigest:      r.FormValue("preview_digest"), Reason: reason,
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.verifierRefusal(w, r, "revocation", id, back, localized("verifiers.revoke.failed"), err)
		return
	}
	headline := localized("verifiers.revoked.done", result.DisplayName)
	if result.Replayed {
		headline = localized("verifiers.revoked.replayed", result.DisplayName)
	}
	detail := []localizedText{
		localized("verifiers.revoked.reason", reason),
		localized("verifiers.revoked.at", verifierTime(result.RevokedAt)),
		localized("verifiers.reports_kept", result.EvidenceRows),
	}
	if result.JobsLosingOnlyProducer > 0 {
		detail = append(detail, localized("verifiers.revoked.jobs", result.JobsLosingOnlyProducer))
	}
	s.renderAction(w, r, http.StatusOK, actionResult{
		Subject: result.DisplayName, Back: back, Changed: true,
		Status: &actionStatus{Headline: headline, Detail: detail},
	})
}

// verifierRefusal renders an operator service refusal. Only an unexpected
// failure is logged, and never with a request body.
func (s *Server) verifierRefusal(w http.ResponseWriter, r *http.Request, step, subject, back string,
	headline localizedText, err error,
) {
	status, _, _ := operator.HTTPError(err)
	if status == http.StatusInternalServerError {
		log.Printf("operator verifier %s failed subject=%q: %v", step, subject, err)
	}
	s.renderRefusal(w, r, status, subject, back, headline, operatorRefusal(err)...)
}
