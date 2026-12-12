package tailnet

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

// A Hub without the tailscale command is not using Tailscale, so its
// console says tailnet discovery is off instead of reporting an error. Every
// other failure is still an unavailable source.
func TestMissingTailscaleCommandTurnsDiscoveryOff(t *testing.T) {
	missing := &exec.Error{Name: "tailscale", Err: exec.ErrNotFound}
	s := queryWith(context.Background(), fixed("", missing))
	if s.Available || !s.NotInstalled || s.Unavailable == "" {
		t.Fatalf("missing command: %+v", s)
	}
	if r := Reconcile(s, nil, nil, nil); r.Available || !r.NotInstalled || r.Unavailable != s.Unavailable {
		t.Fatalf("reconciled missing command: %+v", r)
	}
	for name, run := range map[string]func(context.Context) ([]byte, error){
		"tailscale failed": fixed("", &exec.ExitError{Stderr: []byte("failed to connect to local tailscaled")}),
		"other error":      fixed("", errors.New("permission denied")),
		"logged out":       fixed(`{"Error":"not logged in"}`, nil),
	} {
		if s := queryWith(context.Background(), run); s.Available || s.NotInstalled {
			t.Errorf("%s: %+v", name, s)
		}
	}
}
