package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func findingsJSON(t *testing.T, raw string) findingPage {
	t.Helper()
	var page findingPage
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestHostDiskDegradedPassesOnlyTheMachinesOwnDiskWarning(t *testing.T) {
	const gb = int64(1) << 30
	volume := func(freeGB, totalGB int64) func() (int64, int64) {
		return func() (int64, int64) { return freeGB * gb, totalGB * gb }
	}
	diskWarning := `{"kind":"disk","severity":2,"advisory":false,"message":{"text":"Disk 85% used"}}`
	quietWorkload := `{"kind":"workload","severity":1,"advisory":true,"message":{"text":"No OpenClaw seen yet"}}`
	for _, tc := range []struct {
		name     string
		state    string
		findings string
		volume   func() (int64, int64)
		want     bool
	}{
		{"disk warning, volume 85% used", "Degraded", `{"items":[` + diskWarning + `]}`, volume(15, 100), true},
		{"disk warning, volume one point under", "Degraded", `{"items":[` + diskWarning + `]}`, volume(16, 100), true},
		{"advisory finding beside the warning", "Degraded", `{"items":[` + quietWorkload + `,` + diskWarning + `]}`, volume(15, 100), true},
		{"volume well under the line", "Degraded", `{"items":[` + diskWarning + `]}`, volume(30, 100), false},
		{"volume unreadable", "Degraded", `{"items":[` + diskWarning + `]}`, volume(0, 0), false},
		{"Online is not this case", "Online", `{"items":[` + diskWarning + `]}`, volume(15, 100), false},
		{"Unreachable", "Unreachable", `{"items":[` + diskWarning + `]}`, volume(15, 100), false},
		{"disk critical", "Degraded", `{"items":[{"kind":"disk","severity":3,"message":{"text":"Disk 95% used, only 7 GB left"}}]}`, volume(5, 100), false},
		{"another degrading finding", "Degraded", `{"items":[` + diskWarning + `,{"kind":"agent","severity":2,"message":{"text":"No observation yet"}}]}`, volume(15, 100), false},
		{"no disk finding", "Degraded", `{"items":[` + quietWorkload + `]}`, volume(15, 100), false},
		{"page cut short", "Degraded", `{"truncated":true,"items":[` + diskWarning + `]}`, volume(15, 100), false},
		{"invalid finding", "Degraded", `{"invalid":1,"items":[` + diskWarning + `]}`, volume(15, 100), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			note, ok := hostDiskDegraded(tc.state, findingsJSON(t, tc.findings), tc.volume)
			if ok != tc.want {
				t.Fatalf("hostDiskDegraded = %v (%q), want %v", ok, note, tc.want)
			}
			if ok && (!strings.Contains(note, "Disk 85% used") || !strings.Contains(note, "% used here, against the 85% warning line")) {
				t.Fatalf("note does not name the warning and this volume: %q", note)
			}
		})
	}
}
