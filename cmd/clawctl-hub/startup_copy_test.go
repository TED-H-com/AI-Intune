package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalTrialStartupErrorsNameTheNextCommand(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	listen := fmt.Sprintf("127.0.0.1:%d", port)
	loopbackURL := "http://" + listen
	stateDir := t.TempDir()
	if err := os.Chmod(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(t.TempDir(), "missing")
	sharedDir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundleDir := filepath.Join(stateDir, "agent-bootstrap", "dev")

	for _, tc := range []struct {
		name      string
		authMode  string
		dbPath    string
		publicURL string
		want      []string
		absent    []string
	}{
		{
			name:     "default Tailscale mode on loopback",
			authMode: "tailscale",
			dbPath:   filepath.Join(missingDir, "clawctl.sqlite"),
			want:     []string{"set CLAWCTL_AUTH_MODE=local: see docs/AUTOPILOT.md, Try it on one machine"},
		},
		{
			name:   "unset public URL",
			dbPath: filepath.Join(missingDir, "clawctl.sqlite"),
			want: []string{
				"CLAWCTL_PUBLIC_URL is not set",
				"CLAWCTL_PUBLIC_URL=" + loopbackURL + " with CLAWCTL_LISTEN=" + listen,
			},
		},
		{
			name:      "invalid public URL",
			dbPath:    filepath.Join(missingDir, "clawctl.sqlite"),
			publicURL: "https://operator:hunter2@hub.example.com/console",
			want: []string{
				"CLAWCTL_PUBLIC_URL must be an https:// origin, or http:// on a loopback address, with no path, query, or fragment",
				"CLAWCTL_PUBLIC_URL=" + loopbackURL + " with CLAWCTL_LISTEN=" + listen,
			},
			absent: []string{"hunter2", "hub.example.com"},
		},
		{
			name:      "missing data directory",
			dbPath:    filepath.Join(missingDir, "clawctl.sqlite"),
			publicURL: loopbackURL,
			want: []string{
				"data directory " + missingDir + " does not exist",
				"install -d -m 700 " + missingDir,
			},
		},
		{
			name:      "group-readable data directory",
			dbPath:    filepath.Join(sharedDir, "clawctl.sqlite"),
			publicURL: loopbackURL,
			want: []string{
				"data directory " + sharedDir + " is readable by group or other",
				"chmod 700 " + sharedDir,
			},
		},
		{
			name:      "missing agent bundles",
			dbPath:    filepath.Join(stateDir, "clawctl.sqlite"),
			publicURL: loopbackURL,
			want: []string{
				"agent bundles for Hub version dev are missing from " + bundleDir,
				"make agent-bundles VERSION=dev && bash ops/publish-agent-bundles.sh --version dev --source-dir build --state-dir " + stateDir,
			},
			absent: []string{"hub restarted", "expectations rules=0"},
		},
		{
			name:      "public URL agents refuse",
			dbPath:    filepath.Join(stateDir, "clawctl.sqlite"),
			publicURL: fmt.Sprintf("http://localhost:%d", port),
			want: []string{
				fmt.Sprintf("enrollment unavailable: Agents cannot enroll at CLAWCTL_PUBLIC_URL=http://localhost:%d. Set CLAWCTL_PUBLIC_URL=%s and CLAWCTL_LISTEN=%s", port, loopbackURL, listen),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authMode := tc.authMode
			if authMode == "" {
				authMode = "local"
			}
			t.Setenv("CLAWCTL_AUTH_MODE", authMode)
			t.Setenv("CLAWCTL_PUBLIC_URL", tc.publicURL)
			rawArgs, err := json.Marshal([]string{"--listen", listen})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnknownCommandProcessHelper$")
			cmd.Env = dispatchHelperEnv(tc.dbPath, string(rawArgs))
			output, runErr := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("Hub kept running instead of exiting: %v\n%s", ctx.Err(), output)
			}
			var exitErr *exec.ExitError
			if !errors.As(runErr, &exitErr) || exitErr.ExitCode() == 0 {
				t.Fatalf("exit err=%v, want a non-zero exit\n%s", runErr, output)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(output), want) {
					t.Fatalf("startup output lacks %q:\n%s", want, output)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(string(output), absent) {
					t.Fatalf("startup output repeats %q:\n%s", absent, output)
				}
			}
		})
	}
}
