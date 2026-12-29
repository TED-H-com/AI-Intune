package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func deviceTestLabel(name, id string) string {
	if name == "Solo" {
		return name
	}
	return name + ` · <span class="mono">` + id[:8] + `</span>`
}

func devicesWithFindings(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	devices := make(map[string]string)
	for _, name := range []string{"Fir", "Fir", "Solo"} {
		id := onlineMachine(t, st, name)
		devices[id] = name
		now := st.Now().UTC()
		expired := now.Add(-time.Hour)
		b := batch(now)
		b.Credentials = []model.Credential{{Provider: "claude", Status: model.CredExpired, ExpiresAt: &expired, FileMTime: &expired}}
		b.AuthHealth = []model.AuthHealth{{CLI: "claude", Slot: 1, Status: "logged_out"}}
		b.CLITools = append(b.CLITools, model.CLITool{Name: "gemini"})
		if err := st.RecordObservation(id, b, now); err != nil {
			t.Fatal(err)
		}
	}
	return devices
}

func TestDashboardDeviceNames(t *testing.T) {
	s, st := newServer(t)
	devices := devicesWithFindings(t, st)
	for _, lang := range []string{"en", "zh-TW"} {
		body := getInLanguage(t, s, "/", lang)
		head, rest, _ := strings.Cut(body, `id="machines"`)
		registry, rest, _ := strings.Cut(rest, `id="findings"`)
		findings, _, _ := strings.Cut(rest, "</ul>")
		for id, name := range devices {
			label := deviceTestLabel(name, id)
			link := `<a href="/machines/` + id + `">`
			_, row, _ := strings.Cut(registry, link)
			row, _, _ = strings.Cut(row, "</a>")
			if !strings.HasSuffix(row, "</span>"+label) {
				t.Errorf("%s registry link missing %s", lang, label)
			}
			if !strings.Contains(findings, link+label+"</a>") {
				t.Errorf("%s findings link missing %s", lang, label)
			}
			if !strings.Contains(head, label) || !strings.Contains(body, "<th>"+label+"</th>") {
				t.Errorf("%s headline or tools header missing %s", lang, label)
			}
		}
		if strings.Contains(body, `Solo · <span class="mono">`) {
			t.Errorf("%s repeated mentions of one registration got a suffix", lang)
		}
	}
}

func TestChecksDeviceNames(t *testing.T) {
	s, st := newServer(t)
	devices := make(map[string]string)
	for _, name := range []string{"Twin", "Twin", "Solo", "Pair"} {
		devices[enroll(t, st, name, st.Now())] = name
	}
	// A monitor-only device appears in results but not in the Target menu.
	monitor := enroll(t, st, "Pair", st.Now())
	if _, err := st.DB().Exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", monitor); err != nil {
		t.Fatal(err)
	}
	w := diskWebRequest(t, s, "GET", "/checks", nil, scheduleWebPrincipal(), false)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, `<option value="`+monitor+`"`) || !strings.Contains(body, deviceTestLabel("Pair", monitor)) {
		t.Error("monitor-only device should be labeled only in results")
	}
	for id, name := range devices {
		if !strings.Contains(body, `<a href="/machines/`+id+`#checks">`+deviceTestLabel(name, id)+"</a>") {
			t.Errorf("wrong checks heading for %s", id)
		}
		want := name
		if name != "Solo" {
			want += " · " + id[:8]
		}
		_, option, _ := strings.Cut(body, `<option value="`+id+`"`)
		_, option, _ = strings.Cut(option, ">")
		got, _, _ := strings.Cut(option, "</option>")
		if got != want {
			t.Errorf("target %s = %q, want %q", id, got, want)
		}
	}
}

func TestEnrollmentReportDeviceNames(t *testing.T) {
	s, st := newServer(t)
	arrived := onlineMachine(t, st, "Twin")
	pending := make(map[string]string)
	for _, name := range []string{"Twin", "Solo"} {
		id, _, err := st.CreateEnrollTokenFor(name, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		pending[id] = name
	}
	body := get(t, s, "/reports/enrollment")
	owed, register, _ := strings.Cut(body, `id="register"`)
	link := func(name, id string) string {
		return `<a href="/machines/` + id + `">` + deviceTestLabel(name, id) + "</a>"
	}
	if !strings.Contains(register, link("Twin", arrived)) || strings.Contains(owed, arrived) {
		t.Error("the arrived twin should appear only in the full register with its short ID")
	}
	for id, name := range pending {
		if !strings.Contains(owed, link(name, id)) || !strings.Contains(register, link(name, id)) {
			t.Errorf("owed and register should both show %s", link(name, id))
		}
	}
}

func TestDashboardNameSources(t *testing.T) {
	en := navigationLocaleView{locale: navigationLocaleEnglish}
	a, b := "aaaaaaaa11111111", "bbbbbbbb22222222"
	shortIDs := func(line localizedText) []string {
		t.Helper()
		parts, err := en.DashboardParts(line)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, part := range parts {
			if part.ShortID != "" {
				ids = append(ids, part.ShortID)
			}
		}
		return ids
	}

	// Two healthy registrations that share a name appear only in the registry.
	p := page{DeviceNames: make(deviceNames)}
	p.MachineTable.Rows = []store.MachineRow{{MachineID: a, DisplayName: "Twin"}, {MachineID: b, DisplayName: "Twin"}}
	p.collectDashboardNames()
	if got := p.DeviceNames.Device("Twin", a); got.ShortID != "aaaaaaaa" {
		t.Errorf("registry twin = %+v", got)
	}

	// A sentence counts the registration it names even when the page lists only its namesake.
	names := make(deviceNames)
	line := localized("dashboard.hub_in_fleet", names.mention("Twin", a))
	names.add("Twin", b)
	if got := shortIDs(line); len(got) != 1 || got[0] != "aaaaaaaa" {
		t.Errorf("hub sentence short IDs = %q", got)
	}

	// A stuck deployment names each stuck twin with its short ID.
	names = make(deviceNames)
	rows := names.deploymentHeadlineRows([]store.DeploymentView{{
		DeploymentID: "dddddddd00000000", Channel: "stable", State: store.DeploymentRunning, Stuck: 2,
		Targets: []store.DeploymentTarget{
			{MachineID: a, DisplayName: "Twin", StuckKind: "no_event", JobState: deploy.Running},
			{MachineID: b, DisplayName: "Twin", StuckKind: "no_event", JobState: deploy.Running},
		},
	}})
	if got := shortIDs(rows[0].Text); len(got) != 2 || got[0] != "aaaaaaaa" || got[1] != "bbbbbbbb" {
		t.Errorf("deployment line short IDs = %q", got)
	}
}

func TestMachineListAndSoftwareDeviceNames(t *testing.T) {
	s, st := newServer(t)
	devices := devicesWithFindings(t, st)
	for _, lang := range []string{"en", "zh-Hant"} {
		machines := getInLanguage(t, s, "/machines", lang)
		_, findings, _ := strings.Cut(machines, `id="findings"`)
		findings, _, _ = strings.Cut(findings, "</ul>")
		report := getInLanguage(t, s, "/reports/software", lang)
		for id, name := range devices {
			label := deviceTestLabel(name, id)
			link := `<a href="/machines/` + id + `">` + label + "</a>"
			if !strings.Contains(findings, link) {
				t.Errorf("%s findings missing %s", lang, label)
			}
			for path, body := range map[string]string{"/machines": machines, "/reports/software": report} {
				if !strings.Contains(body, "<th>"+label+"</th>") {
					t.Errorf("%s %s matrix missing %s", lang, path, label)
				}
			}
			for _, tool := range []string{"gemini", "openclaw"} {
				_, rows, _ := strings.Cut(report, `id="tool-`+tool+`"`)
				rows, _, _ = strings.Cut(rows, "</table>")
				if !strings.Contains(rows, link) {
					t.Errorf("%s %s rows missing %s", lang, tool, label)
				}
			}
		}
	}
}
