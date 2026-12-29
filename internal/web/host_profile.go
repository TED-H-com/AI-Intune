package web

import (
	"encoding/json"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"net/http"
	"strconv"
	"time"
)

type hostProfileField struct {
	Name, LabelID, Value string
	Boolean              bool
}
type hostProfilePage struct {
	Fleet  store.FleetHostProfile
	Fields []hostProfileField
	Manage bool
	Saved  bool
	// Key is the form's Idempotency-Key; the form also sends
	// Fleet.Revision, so a second administrator's change is refused
	// instead of overwritten.
	Key string
}

func hostProfileFields(p model.HostProfile) []hostProfileField {
	boolField := func(n string, v *bool) hostProfileField {
		f := hostProfileField{Name: n, LabelID: hostProfileFieldIDs[n], Boolean: true}
		if v != nil {
			f.Value = strconv.FormatBool(*v)
		}
		return f
	}
	power, journal := "", ""
	if p.PowerProfile != nil {
		power = *p.PowerProfile
	}
	if p.JournaldMaxMB != nil {
		journal = strconv.Itoa(*p.JournaldMaxMB)
	}
	return []hostProfileField{
		boolField("lid_ignore", p.LidIgnore), boolField("disable_sleep", p.DisableSleep),
		{Name: "power_profile", LabelID: "host_profile.field.power_profile", Value: power}, boolField("wifi_power_save_off", p.WifiPowerSaveOff),
		{Name: "journald_max_mb", LabelID: "host_profile.field.journald_max_mb", Value: journal}, boolField("unattended_upgrades", p.UnattendedUpgrades),
		boolField("scoped_sudoers", p.ScopedSudoers), boolField("linger", p.Linger), boolField("root_disk_clean_timer", p.RootDiskCleanTimer)}
}

// hostProfileFieldIDs names each item a host setup report can carry: the
// managed settings and the profile check itself.
var hostProfileFieldIDs = map[string]string{
	"lid_ignore": "host_profile.field.lid_ignore", "disable_sleep": "host_profile.field.disable_sleep",
	"power_profile": "host_profile.field.power_profile", "wifi_power_save_off": "host_profile.field.wifi_power_save_off",
	"journald_max_mb": "host_profile.field.journald_max_mb", "unattended_upgrades": "host_profile.field.unattended_upgrades",
	"scoped_sudoers": "host_profile.field.scoped_sudoers", "linger": "host_profile.field.linger",
	"root_disk_clean_timer": "host_profile.field.root_disk_clean_timer", "profile": "host_profile.field.profile",
}

// hostProfileLabel names a report item; an unknown item is the profile check.
func hostProfileLabel(name string) displayText {
	if id, ok := hostProfileFieldIDs[name]; ok {
		return localized(id)
	}
	return localized("host_profile.field.profile")
}

var hostProfileMachineTypeIDs = map[string]string{
	"laptop": "host_profile.type.laptop", "desktop": "host_profile.type.desktop",
	"server": "host_profile.type.server", "unknown": "host_profile.unknown",
}

var hostProfileSourceIDs = map[string]string{
	"file": "host_profile.source.file", "skipped": "host_profile.source.skipped",
	"default:laptop": "host_profile.source.default_laptop", "default:desktop": "host_profile.source.default_desktop",
	"default:server": "host_profile.source.default_server",
}

// hostProfileStateIDs names the setup state the Store derives per machine.
var hostProfileStateIDs = map[string]string{
	"Waiting": "host_profile.state.waiting", "Up to date": "host_profile.state.up_to_date", "Failed": "host_profile.state.failed",
}

var hostProfileItemIDs = map[string]string{
	"ok": "host_profile.item.ok", "changed": "host_profile.item.changed", "failed": "host_profile.item.failed",
	"unsupported": "host_profile.item.unsupported", "unmanaged": "host_profile.item.unmanaged", "skipped": "host_profile.item.skipped",
}

// hostProfileMachineType names a reported machine type; none reads Unknown.
func hostProfileMachineType(code string) displayText {
	if code == "" {
		return localized("host_profile.unknown")
	}
	return codeText(hostProfileMachineTypeIDs, code)
}

// hostProfileSource names where a machine's profile came from; none reads Unknown.
func hostProfileSource(code string) displayText {
	if code == "" {
		return localized("host_profile.unknown")
	}
	return codeText(hostProfileSourceIDs, code)
}

// hostProfileItem is one report item: its setting, status and any detail
// the agent wrote, which stays as the agent wrote it.
func hostProfileItem(name string, item model.HostApplyItem) localizedText {
	status := codeText(hostProfileItemIDs, item.Status)
	if item.Detail != "" {
		return localized("host_profile.item_detail", hostProfileLabel(name), status, item.Detail)
	}
	return localized("host_profile.item_status", hostProfileLabel(name), status)
}

func init() {
	funcs["hostProfileLabel"] = hostProfileLabel
	funcs["hostProfileMachineType"] = hostProfileMachineType
	funcs["hostProfileSource"] = hostProfileSource
	funcs["hostProfileState"] = func(code string) displayText { return codeText(hostProfileStateIDs, code) }
	funcs["hostProfileItem"] = hostProfileItem
}

// hostProfilePowerModes are the power modes a profile can set.
var hostProfilePowerModes = map[string]bool{"performance": true, "balanced": true, "power-saver": true}

func (s *Server) hostProfileRoutes(mux *http.ServeMux) []string {
	routes := []string{"GET /machines/host-profile", "POST /machines/host-profile", "GET /v1/operator/host-profile"}
	for _, route := range routes {
		mux.HandleFunc(route, s.hostProfile)
	}
	return routes
}
func (s *Server) hostProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok || !p.Has(operatorauth.View) || r.Method == "POST" && !p.Has(operatorauth.Admin) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/machines/host-profile", localized("host_profile.refusal.access"))
		return
	}
	if r.Method == "POST" {
		fields := hostProfileFields(model.HostProfile{})
		allowed := []string{}
		for _, f := range fields {
			allowed = append(allowed, f.Name)
		}
		allowed = append(allowed, "idempotency_key", "expected_revision")
		if !operatorWebForm(w, r, nil, allowed...) {
			s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/host-profile", localized("host_profile.save_failed"), localized("host_profile.refusal.form"))
			return
		}
		values := map[string]any{}
		for _, f := range fields {
			v := r.PostForm.Get(f.Name)
			if v == "" {
				continue
			}
			if f.Boolean {
				if v != "true" && v != "false" {
					s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/host-profile", localized("host_profile.save_failed"), localized("host_profile.refusal.choice"))
					return
				}
				values[f.Name] = v == "true"
			} else if f.Name == "journald_max_mb" {
				n, e := strconv.Atoi(v)
				if e != nil {
					s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/host-profile", localized("host_profile.save_failed"), localized("host_profile.refusal.journal"))
					return
				}
				values[f.Name] = n
			} else {
				values[f.Name] = v
			}
		}
		raw, _ := json.Marshal(values)
		profile, err := model.ParseHostProfile(raw)
		if err != nil {
			// The form offers only known settings, so a profile the model
			// refuses has a power mode or a journal size out of range.
			refusal := localized("host_profile.refusal.journal")
			if power, ok := values["power_profile"].(string); ok && !hostProfilePowerModes[power] {
				refusal = localized("host_profile.refusal.power")
			}
			s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/host-profile", localized("host_profile.save_failed"), refusal)
			return
		}
		audit := store.AuditEntry{At: time.Now().UTC()}
		operator.ApplyActor(&audit, operator.ActorFromRequest(r, operator.SourceKindWeb))
		out, err := s.store.WriteHostProfile(r.Context(), store.HostProfileWrite{Profile: profile, ExpectedRevision: formRevision(r), IdempotencyKey: r.PostForm.Get("idempotency_key"), Audit: audit})
		if err != nil {
			s.renderSettingsWriteRefusal(w, r, err, "/machines/host-profile", localized("host_profile.save_failed"), nil)
			return
		}
		if out.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
		}
		http.Redirect(w, r, "/machines/host-profile?saved=1", http.StatusSeeOther)
		return
	}
	fleet, err := s.store.FleetHostProfile(time.Now().UTC())
	if err != nil {
		s.fail(w, r, "Unable to load host setup", err)
		return
	}
	if r.URL.Path == "/v1/operator/host-profile" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fleet)
		return
	}
	key, err := newFormKey(p.Has(operatorauth.Admin), "web-host-profile")
	if err != nil {
		s.fail(w, r, "Unable to load host setup", err)
		return
	}
	s.render(w, r, "host_profile.html", page{Title: "Host setup profile", TitleText: localized("host_profile.heading"), Nav: "machines-configuration", HostProfile: &hostProfilePage{Fleet: fleet, Fields: hostProfileFields(fleet.Profile), Manage: p.Has(operatorauth.Admin), Saved: r.URL.Query().Get("saved") == "1", Key: key}})
}
