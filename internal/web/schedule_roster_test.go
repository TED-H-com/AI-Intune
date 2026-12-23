package web

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// The schedule pages need to know which machines there are, what they are
// called and whether they are retired. None of that is how a machine is doing,
// so none of these pages may pay for the per-machine reads of the fleet
// overview on top of what the page itself shows. A retired machine keeps its
// name where it is already a target and is not offered as a new one.
func TestSchedulePagesAskTheRegistryWhoIsInTheFleet(t *testing.T) {
	s, st := newServer(t)
	enabled := true
	runs := func(name string) string {
		t.Helper()
		id := onlineMachine(t, st, name)
		now := time.Now().UTC()
		if err := st.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
			t.Fatal(err)
		}
		return id
	}
	target, retired := runs("Probe machine"), runs("Retired machine")
	p := scheduleWebPrincipal()
	form := scheduleTestForm(target)
	form.Add("targets", retired)
	preview := diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
	if preview.Code != http.StatusOK {
		t.Fatal(preview.Code, preview.Body.String())
	}
	applied := diskWebRequest(t, s, "POST", schedulesBack+"/apply", diskWebHidden(t, preview.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm"), p, false)
	if applied.Code != http.StatusSeeOther {
		t.Fatal(applied.Code, applied.Body.String())
	}
	if err := st.RetireMachine(retired, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	statements := 0
	if err := st.TraceSQL(func(string, []any, time.Duration) {
		mu.Lock()
		statements++
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	counted := func(read func()) int {
		mu.Lock()
		statements = 0
		mu.Unlock()
		read()
		mu.Lock()
		defer mu.Unlock()
		return statements
	}
	page := func(path string, shows, hides []string) func() {
		return func() {
			t.Helper()
			w := diskWebRequest(t, s, "GET", path, nil, p, false)
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d: %s", path, w.Code, w.Body.String())
			}
			for _, text := range shows {
				if !strings.Contains(w.Body.String(), text) {
					t.Errorf("GET %s does not show %q", path, text)
				}
			}
			for _, text := range hides {
				if strings.Contains(w.Body.String(), text) {
					t.Errorf("GET %s shows %q", path, text)
				}
			}
		}
	}
	service := operator.New(st)
	reads := []struct {
		name string
		read func()
	}{
		{"the fleet overview", func() {
			if _, err := service.ListMachines(time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}},
		{"the schedule list", page(schedulesBack, []string{"Probe machine", "Retired machine"}, nil)},
		{"the schedule form", page(schedulesBack+"/new",
			[]string{`name="targets" value="` + target + `"`}, []string{`name="targets" value="` + retired + `"`})},
		{"the checks page", page("/checks",
			[]string{`<option value="` + target + `"`}, []string{`<option value="` + retired + `"`})},
	}
	measure := func() []int {
		out := make([]int, len(reads))
		for i, r := range reads {
			out[i] = counted(r.read)
		}
		return out
	}
	const added = 6
	before := measure()
	for i := 0; i < added; i++ {
		runs(fmt.Sprintf("Added machine %d", i))
	}
	after := measure()
	perMachine := make([]int, len(reads))
	for i, r := range reads {
		if before[i] == 0 {
			t.Fatalf("%s ran no statement; the trace is not attached", r.name)
		}
		perMachine[i] = (after[i] - before[i]) / added
		t.Logf("%s: %d statements, %d with %d more machines (%d a machine)", r.name, before[i], after[i], added, perMachine[i])
	}
	overview := perMachine[0]
	if overview < 2 {
		t.Fatalf("the fleet overview costs %d statements a machine; this test compares against it", overview)
	}
	// The list shows each schedule's targets by name.
	if perMachine[1] != 0 {
		t.Errorf("the schedule list runs %d more statements for each machine in the fleet", perMachine[1])
	}
	// The form asks, for each machine, whether it may run scripts.
	if perMachine[2] >= overview {
		t.Errorf("the schedule form runs %d statements a machine; the fleet overview costs %d", perMachine[2], overview)
	}
	// The checks page lists machines with their state: one overview, and no more.
	if perMachine[3] >= 2*overview {
		t.Errorf("the checks page runs %d statements a machine; two fleet overviews cost %d", perMachine[3], 2*overview)
	}
}
