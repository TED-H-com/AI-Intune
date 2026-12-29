package web

import (
	"net/http"
	"strconv"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// loopsPage carries one Idempotency-Key per form: PolicyKey for the detection
// policy and Keys for each open episode. Each form also sends the revision it
// was drawn at, so a second administrator's change is refused instead of
// overwritten.
type loopsPage struct {
	Policy    store.LoopPolicy
	Items     []store.LoopEpisode
	Machine   string
	PolicyKey string
	Keys      map[int64]string
}

func (s *Server) loopRoutes(mux *http.ServeMux) []string {
	mux.HandleFunc("GET /attention/loops", s.loops)
	mux.HandleFunc("POST /attention/loops", s.loopAction)
	return []string{"GET /attention/loops", "POST /attention/loops"}
}

// loopsView draws the keys the forms on the loops panel need. Only an
// administrator sees those forms.
func loopsView(r *http.Request, policy store.LoopPolicy, items []store.LoopEpisode, machine string, withPolicy bool) (*loopsPage, error) {
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	admin := ok && p.Has(operatorauth.Admin)
	v := &loopsPage{Policy: policy, Items: items, Machine: machine, Keys: map[int64]string{}}
	var err error
	if withPolicy {
		if v.PolicyKey, err = newFormKey(admin, "web-loop-policy"); err != nil {
			return nil, err
		}
	}
	for _, item := range items {
		if item.ResolvedAt != nil {
			continue
		}
		if v.Keys[item.ID], err = newFormKey(admin, "web-loop-episode"); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (s *Server) loops(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	machine := r.URL.Query().Get("machine_id")
	items, err := s.store.LoopEpisodes(machine)
	if err != nil {
		s.fail(w, r, "Unable to load loops", err)
		return
	}
	policy, err := s.store.LoopPolicy()
	if err != nil {
		s.fail(w, r, "Unable to load loop policy", err)
		return
	}
	view, err := loopsView(r, policy, items, machine, true)
	if err != nil {
		s.fail(w, r, "Unable to load loops", err)
		return
	}
	s.render(w, r, "loops.html", page{Title: "Attention / Loops", Nav: "loops", Loops: view})
}

// loopRefusalTexts names the refusals only the loops forms can get.
var loopRefusalTexts = map[string]localizedText{
	store.OperatorCodeLoopInvalid:  localized("loops.refusal.bounds"),
	store.OperatorCodeLoopNotFound: localized("loops.refusal.not_found"),
}

func (s *Server) loopAction(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !humanWebAdmin(r) {
		s.renderRefusal(w, r, http.StatusForbidden, "", "/attention/loops", localized("flows.refusal.admin_required"), localized("flows.refusal.admin_session"))
		return
	}
	if !operatorWebForm(w, r, nil, "action", "id", "threshold", "window_seconds", "idempotency_key", "expected_revision") {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/attention/loops", localized("flows.loops.update_failed"), localized("loops.refusal.form"))
		return
	}
	req := store.LoopWriteRequest{
		Operation:        r.PostForm.Get("action"),
		ExpectedRevision: formRevision(r),
		IdempotencyKey:   r.PostForm.Get("idempotency_key"),
	}
	operator.ApplyActor(&req.Audit, operator.ActorFromRequest(r, operator.SourceKindWeb))
	switch req.Operation {
	case store.LoopWritePolicy:
		threshold, e1 := strconv.Atoi(r.PostForm.Get("threshold"))
		window, e2 := strconv.Atoi(r.PostForm.Get("window_seconds"))
		if e1 != nil || e2 != nil {
			s.renderRefusal(w, r, http.StatusBadRequest, "", "/attention/loops", localized("flows.loops.update_failed"), localized("loops.refusal.bounds"))
			return
		}
		req.Policy = store.LoopPolicy{Threshold: threshold, WindowSeconds: window}
	case store.LoopWriteAcknowledge, store.LoopWriteResolve:
		id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
		if err != nil || id < 1 {
			s.renderRefusal(w, r, http.StatusBadRequest, "", "/attention/loops", localized("flows.loops.update_failed"), localized("loops.refusal.not_found"))
			return
		}
		req.EpisodeID = id
	default:
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/attention/loops", localized("flows.loops.update_failed"), localized("loops.refusal.form"))
		return
	}
	out, err := s.store.LoopWrite(req)
	if err != nil {
		s.renderSettingsWriteRefusal(w, r, err, "/attention/loops", localized("flows.loops.update_failed"), loopRefusalTexts)
		return
	}
	if out.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, "/attention/loops", http.StatusSeeOther)
}
