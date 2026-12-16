package main

import "testing"

func TestMachineStateNamesTheReasonWhenNotOnline(t *testing.T) {
	for _, tc := range []struct{ state, reason, want string }{
		{"Online", "all checks pass", "state=Online"},
		{"Degraded", "", "state=Degraded"},
		{"Degraded", "disk / is 97% full\nsecond line", "state=Degraded (disk / is 97% full)"},
		{"Unreachable", "  no check-in for 4m  ", "state=Unreachable (no check-in for 4m)"},
	} {
		if got := machineState(tc.state, tc.reason); got != tc.want {
			t.Errorf("machineState(%q, %q) = %q, want %q", tc.state, tc.reason, got, tc.want)
		}
	}
}
