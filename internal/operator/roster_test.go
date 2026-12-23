package operator

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"
)

// The roster is the machine list without what was observed: the same
// machines, in the same order, each with the same registry fields.
func TestRosterIsTheMachineListWithoutWhatWasObserved(t *testing.T) {
	fleet := softwareFixture(t)
	service := New(fleet.store)
	list, err := service.ListMachines(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	roster, err := service.Roster()
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != len(fleet.ids) || len(roster) != len(list.Items) {
		t.Fatalf("machine list has %d machines and the roster %d; the fleet has %d", len(list.Items), len(roster), len(fleet.ids))
	}
	var active, retired int
	for i, want := range list.Items {
		got := roster[i]
		if got.State != nil || got.StateSince != nil || got.Reporting != nil ||
			got.LastCheckinReceivedAt != nil || got.LastObservationReceivedAt != nil {
			t.Errorf("roster entry %s carries what was observed: %+v", got.MachineID, got)
		}
		if want.RetiredAt == nil {
			active++
			if want.State == nil {
				t.Fatalf("machine list gives active machine %s no state", want.MachineID)
			}
		} else {
			retired++
		}
		want.State, want.StateSince, want.Reporting = nil, nil, nil
		want.LastCheckinReceivedAt, want.LastObservationReceivedAt = nil, nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("roster entry %d = %+v\nmachine list has %+v", i, got, want)
		}
	}
	if active != 4 || retired != 1 {
		t.Fatalf("fixture has %d active and %d retired machines, want 4 and 1", active, retired)
	}
}

// A registry that cannot be read is an error, not a fleet of no machines.
func TestRosterFailsWhenTheRegistryCannotBeRead(t *testing.T) {
	fleet := softwareFixture(t)
	service := New(fleet.store)
	if err := fleet.store.Close(); err != nil {
		t.Fatal(err)
	}
	if roster, err := service.Roster(); err == nil {
		t.Fatalf("the roster of a closed registry is %d machines and no error", len(roster))
	}
}

// The software, install and profile reports ask the registry which machines
// there are. None of them shows a machine's state, so none may pay for the
// per-machine reads behind it: the statements one report runs must not grow
// with the fleet.
func TestReportsThatAskOnlyWhoIsInTheFleetDoNotReadEachMachine(t *testing.T) {
	fleet := softwareFixture(t)
	service := New(fleet.store)
	var mu sync.Mutex
	statements := 0
	if err := fleet.store.TraceSQL(func(string, []any, time.Duration) {
		mu.Lock()
		statements++
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	reads := []struct {
		name string
		read func() error
	}{
		{"Roster", func() error { _, err := service.Roster(); return err }},
		{"SoftwareReport", func() error { _, err := service.SoftwareReport(time.Now().UTC()); return err }},
		{"InstallReport", func() error { _, err := service.InstallReport(time.Now().UTC()); return err }},
		{"ProfileReport", func() error { _, err := service.ProfileReport(time.Now().UTC()); return err }},
	}
	count := func() map[string]int {
		t.Helper()
		counts := map[string]int{}
		for _, r := range reads {
			mu.Lock()
			statements = 0
			mu.Unlock()
			if err := r.read(); err != nil {
				t.Fatalf("%s: %v", r.name, err)
			}
			mu.Lock()
			counts[r.name] = statements
			mu.Unlock()
		}
		return counts
	}
	small := count()
	for i := 0; i < 6; i++ {
		fleetHealthEnroll(t, fleet.store, fmt.Sprintf("added-%d", i), time.Now().UTC())
	}
	large := count()
	for _, r := range reads {
		if small[r.name] == 0 {
			t.Errorf("%s ran no statement; the trace is not attached", r.name)
		}
		if small[r.name] != large[r.name] {
			t.Errorf("%s ran %d statements with 4 active machines and %d with 10: it reads each machine",
				r.name, small[r.name], large[r.name])
		}
	}
}
