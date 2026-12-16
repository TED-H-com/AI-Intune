package operatorauth

import "testing"

func TestSourceHostDropsThePort(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1:40001":          "192.0.2.1",
		"[2001:db8::1]:40001":      "2001:db8::1",
		"[::ffff:192.0.2.1]:40001": "192.0.2.1",
		"192.0.2.1":                "192.0.2.1",
		"not an address":           "not an address",
	} {
		if got := SourceHost(in); got != want {
			t.Errorf("SourceHost(%q) = %q, want %q", in, got, want)
		}
	}
}
