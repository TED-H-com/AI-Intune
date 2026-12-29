package web

import (
	"encoding/json"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type readinessPage struct {
	Items                []store.HostChecklist
	Manage               bool
	Fleet                model.FleetReadinessProfile
	Summary              []readinessGroup
	NeedsYou, Auto, Done int
	// Locale is the page's language; render sets it so the readiness panel
	// speaks the language of the page that includes it.
	Locale navigationLocaleView
	// FleetKey and Keys are the Idempotency-Keys of the fleet defaults form
	// and of each host's targets form. Each form also sends the revision it
	// was drawn at, so a second administrator's change is refused instead of
	// overwritten.
	FleetKey      string
	FleetRevision int64
	Keys          map[string]string
}

// readinessView draws a key for each host's targets form. Only an
// administrator sees those forms.
func readinessView(admin bool, items []store.HostChecklist) (*readinessPage, error) {
	v := &readinessPage{Items: items, Manage: admin, Keys: map[string]string{}}
	for _, item := range items {
		key, err := newFormKey(admin, "web-readiness-host")
		if err != nil {
			return nil, err
		}
		v.Keys[item.MachineID] = key
	}
	return v, nil
}

// readinessFleetRefusalTexts and readinessHostRefusalTexts name the refusals
// each readiness form adds to the shared settings ones.
var (
	readinessFleetRefusalTexts = map[string]localizedText{
		store.OperatorCodeReadinessInvalid: localized("readiness.refusal.fleet"),
	}
	readinessHostRefusalTexts = map[string]localizedText{
		store.OperatorCodeReadinessInvalid: localized("readiness.refusal.targets"),
		store.OperatorCodeMachineNotFound:  localized("readiness.refusal.machine"),
	}
)

func (s *Server) readinessRoutes(mux *http.ServeMux) []string {
	routes := []string{"GET /readiness", "POST /readiness", "GET /v1/operator/machines/{id}/readiness"}
	for _, route := range routes {
		mux.HandleFunc(route, s.hostReadiness)
	}
	return routes
}
func (s *Server) hostReadiness(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok || !p.Has(operatorauth.View) || r.Method == "POST" && !p.Has(operatorauth.Admin) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/readiness", localized("readiness.refusal.access"))
		return
	}
	id := r.PathValue("id")
	if id == "" {
		id = r.URL.Query().Get("machine")
	}
	if r.Method == "POST" {
		if !operatorWebForm(w, r, map[string]bool{"expected_clis": true}, "scope", "machine", "path", "sudoers_path", "backup_unit", "expected_clis", "expected_user_units", "auto_remediate", "idempotency_key", "expected_revision") {
			s.renderRequestRefusal(w, r, http.StatusBadRequest, "/readiness", localized("readiness.refusal.form"))
			return
		}
		audit := store.AuditEntry{At: time.Now().UTC()}
		operator.ApplyActor(&audit, operator.ActorFromRequest(r, operator.SourceKindWeb))
		key, revision := r.PostForm.Get("idempotency_key"), formRevision(r)
		var out store.RevisionedWriteResult
		var err error
		next := "/readiness"
		if r.PostForm.Get("scope") == "fleet" {
			profile := model.FleetReadinessProfile{Path: r.PostForm.Get("path"), SudoersPath: r.PostForm.Get("sudoers_path"), BackupUnit: r.PostForm.Get("backup_unit"), ExpectedCLIs: r.PostForm["expected_clis"], ExpectedUserUnits: strings.Fields(r.PostForm.Get("expected_user_units")), AutoRemediateUserUnits: r.PostForm.Get("auto_remediate") == "on"}
			out, err = s.store.WriteFleetReadinessProfile(r.Context(), store.FleetReadinessWrite{Profile: profile, ExpectedRevision: revision, IdempotencyKey: key, Audit: audit})
			if err != nil {
				s.renderSettingsWriteRefusal(w, r, err, next, localized("readiness.save.fleet_failed"), readinessFleetRefusalTexts)
				return
			}
		} else {
			id = r.PostForm.Get("machine")
			next = "/readiness?machine=" + url.QueryEscape(id)
			config := model.ReadinessConfig{Path: r.PostForm.Get("path"), SudoersPath: r.PostForm.Get("sudoers_path"), BackupUnit: r.PostForm.Get("backup_unit")}
			out, err = s.store.WriteHostReadinessConfig(r.Context(), store.HostReadinessWrite{MachineID: id, Config: config, ExpectedRevision: revision, IdempotencyKey: key, Audit: audit})
			if err != nil {
				s.renderSettingsWriteRefusal(w, r, err, next, localized("readiness.save.targets_failed"), readinessHostRefusalTexts)
				return
			}
		}
		if out.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	var items []store.HostChecklist
	if id != "" {
		item, err := s.operator.HostChecklist(id, time.Now().UTC())
		if err != nil {
			if r.PathValue("id") == "" {
				s.renderQueryRefusal(w, r, http.StatusNotFound, localized("action.refusal.machine_not_found"))
				return
			}
			http.NotFound(w, r)
			return
		}
		items = append(items, item)
	} else {
		ids, err := s.store.ReadinessMachineIDs()
		if err != nil {
			s.fail(w, r, "Unable to load readiness", err)
			return
		}
		for _, machineID := range ids {
			item, err := s.operator.HostChecklist(machineID, time.Now().UTC())
			if err != nil {
				s.fail(w, r, "Unable to load readiness", err)
				return
			}
			items = append(items, item)
		}
	}
	if r.PathValue("id") != "" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(items[0])
		return
	}
	admin := p.Has(operatorauth.Admin)
	view, err := readinessView(admin, items)
	if err != nil {
		s.fail(w, r, "Unable to load readiness", err)
		return
	}
	fleet, err := s.store.FleetReadinessSetting()
	if err != nil {
		s.fail(w, r, "Unable to load fleet defaults", err)
		return
	}
	view.Fleet, view.FleetRevision = fleet.Profile, fleet.Revision
	if view.FleetKey, err = newFormKey(admin, "web-readiness-fleet"); err != nil {
		s.fail(w, r, "Unable to load fleet defaults", err)
		return
	}
	view.group()
	s.render(w, r, "readiness.html", page{Title: "Host readiness", TitleText: localized("readiness.page.heading"), Nav: "readiness", Readiness: view})
}

type readinessHost struct{ ID, Name string }
type readinessGroup struct {
	Key, Name, Action, Bucket string
	Hosts                     []readinessHost
	// Item is the first host's checklist item, which names the group and its
	// next step in the page language.
	Item store.ReadinessItem
}

// readinessGroupView is one summary group with the page language.
type readinessGroupView struct {
	readinessGroup
	Locale navigationLocaleView
}

// Groups lists the summary groups in one bucket, in summary order.
func (v *readinessPage) Groups(bucket string) []readinessGroupView {
	var out []readinessGroupView
	for _, g := range v.Summary {
		if g.Bucket == bucket {
			out = append(out, readinessGroupView{g, v.Locale})
		}
	}
	return out
}

func (v *readinessPage) group() {
	groups := map[string]*readinessGroup{}
	for _, host := range v.Items {
		v.NeedsYou += host.NeedsYou
		v.Auto += host.Auto
		v.Done += host.Done
		for _, item := range host.Items {
			// A passing check needs no fix, so it is grouped apart from one
			// that still names what to do.
			key, action := item.Bucket+":"+item.Key, item.NextAction
			if item.Status == "pass" {
				key, action = key+":pass", ""
			}
			if strings.HasPrefix(item.Key, "signin:") {
				key += ":" + action
			}
			g := groups[key]
			if g == nil {
				g = &readinessGroup{Key: item.Key, Name: item.Name, Action: action, Bucket: item.Bucket, Item: item}
				groups[key] = g
			}
			g.Hosts = append(g.Hosts, readinessHost{host.MachineID, host.DisplayName})
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v.Summary = append(v.Summary, *groups[k])
	}
}
