package agenthub

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operatorendpoint"
)

func TestParseTailscaleAndTunnel(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"http://100.64.0.1:8787", "http://100.64.0.1:8787"},
		{"http://100.64.0.1:8787/", "http://100.64.0.1:8787"},
		{"http://100.127.255.254:1", "http://100.127.255.254:1"},
		{"http://[fd7a:115c:a1e0::1]:8787", "http://[fd7a:115c:a1e0::1]:8787"},
		{"http://127.0.0.1:8787", "http://127.0.0.1:8787"},
		{"http://127.0.0.1:8787/", "http://127.0.0.1:8787"},
		{"http://127.0.0.1", "http://127.0.0.1"},
		{"http://127.0.0.1:80", "http://127.0.0.1:80"},
		{"http://[::1]:8787", "http://[::1]:8787"},
		{"http://[::1]", "http://[::1]"},
		{"https://agents.example.com", "https://agents.example.com"},
		{"https://agents.example.com/", "https://agents.example.com"},
		{"https://Agents.Example.com", "https://agents.example.com"},
		{"https://agents.example.com:8443", "https://agents.example.com:8443"},
		{"https://agents.example.com:443", "https://agents.example.com:443"},
	}
	for _, tc := range cases {
		got, err := Parse(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("Parse(%q) = %q %v, want %q", tc.raw, got, err, tc.want)
		}
	}
	rejected := []string{
		"",
		" http://100.64.0.1:8787",
		"http://100.64.0.1",
		"http://localhost:8787",
		"http://127.0.0.2:8787",
		"http://127.0.0.1:0",
		"http://127.0.0.1:08787",
		"http://127.0.0.1:",
		"http://127.0.0.1:8787/v1",
		"http://127.0.0.1:8787//",
		"http://user@127.0.0.1:8787",
		"http://[::1]:65536",
		"http://[0:0:0:0:0:0:0:1]:8787",
		"http://[::ffff:127.0.0.1]:8787",
		"http://10.0.0.1:8787",
		"http://100.100.100.100:8787",
		"http://100.115.92.1:8787",
		"http://100.115.93.10:8787",
		"http://100.64.0.1:8787/v1",
		"http://100.64.0.1:8787//",
		"https://localhost",
		"https://localhost:8443",
		"https://example",
		"https://192.0.2.1",
		"https://192.0.2.1:443",
		"https://user:pass@agents.example.com",
		"https://agents.example.com/enroll",
		"https://agents.example.com?x=1",
		"https://agents.example.com#frag",
		"https://agents.example.com//",
		"HTTPS://agents.example.com",
	}
	for _, raw := range rejected {
		if _, err := Parse(raw); err == nil {
			t.Errorf("Parse(%q) accepted", raw)
		}
	}
}

func TestInstallerHubURLMatchesParse(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..")
	scripts := []string{
		filepath.Join(root, "ops", "install-agent.sh"),
		filepath.Join(root, "ops", "install-agent-macos.sh"),
	}
	if _, err := exec.LookPath("pwsh"); err == nil {
		scripts = append(scripts, filepath.Join(root, "ops", "install-agent-windows.ps1"))
	} else {
		t.Log("pwsh is not installed; install-agent-windows.ps1 not checked")
	}
	accepted := []string{
		"http://100.64.0.1:8787",
		"http://100.64.0.1:8787/",
		"http://100.127.255.254:1",
		"http://100.115.91.1:8787",
		"http://100.115.94.1:8787",
		"http://127.0.0.1:8787",
		"http://127.0.0.1:8787/",
		"http://127.0.0.1",
		"http://[::1]:8787",
		"https://agents.example.com",
		"https://agents.example.com/",
		"https://Agents.Example.com",
		"https://agents.example.com:8443",
		"https://agents.example.com:443",
	}
	rejected := []string{
		"http://localhost:8787",
		"http://127.0.0.2:8787",
		"http://127.0.0.1:08787",
		"http://127.0.0.1:8787//",
		"http://[::1]:0",
		"http://10.0.0.1:8787",
		"http://100.100.100.100:8787",
		"http://100.115.92.1:8787",
		"http://100.115.93.255:8787",
		"http://100.64.0.1",
		"http://100.064.0.1:8787",
		"http://100.64.0.1:08787",
		"https://localhost",
		"https://example",
		"https://192.0.2.1:443",
		"https://user:pass@agents.example.com",
		"https://agents.example.com/enroll",
		"https://agents.example.com?x=1",
		"http://[fd7a:115c:a1e0::1]:8787",
	}
	for _, script := range scripts {
		for _, raw := range accepted {
			want, err := Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			got, err := runHubCheck(script, raw)
			if err != nil {
				t.Errorf("%s accept %q: %v", script, raw, err)
				continue
			}
			if got != want {
				t.Errorf("%s %q canonical %q, Parse %q", filepath.Base(script), raw, got, want)
			}
		}
		for _, raw := range rejected {
			if _, err := runHubCheck(script, raw); err == nil {
				t.Errorf("%s accepted %q", filepath.Base(script), raw)
			}
		}
	}
}

// Every public URL the Hub accepts either reaches agents unchanged or is refused
// with a replacement value that agents accept.
func TestCheckPublicURLMatchesParse(t *testing.T) {
	for _, raw := range []string{
		"https://hub.example.com", "https://hub.example.com:8443", "http://127.0.0.1:8787",
		"http://[::1]:8787", "http://127.0.0.1", "http://localhost:8787", "http://localhost",
		"http://127.0.0.2:8080", "https://203.0.113.1", "https://[2001:db8::1]", "https://hub",
		"https://localhost:8443",
	} {
		t.Run(raw, func(t *testing.T) {
			public, err := operatorendpoint.ParsePublicURL(raw)
			if err != nil {
				t.Fatalf("Hub refuses %q: %v", raw, err)
			}
			base := public.BaseURL()
			_, parseErr := Parse(base)
			checkErr := CheckPublicURL(base)
			if (parseErr == nil) != (checkErr == nil) {
				t.Fatalf("Parse err=%v, CheckPublicURL err=%v", parseErr, checkErr)
			}
			if checkErr == nil {
				return
			}
			message := checkErr.Error()
			if !strings.Contains(message, "CLAWCTL_PUBLIC_URL="+base+".") {
				t.Fatalf("refusal does not name the configured URL: %s", message)
			}
			if public.Scheme() == "http" {
				suggested := regexp.MustCompile(`Set CLAWCTL_PUBLIC_URL=(\S+) and CLAWCTL_LISTEN=(\S+),`).FindStringSubmatch(message)
				if suggested == nil {
					t.Fatalf("refusal names no replacement: %s", message)
				}
				if CheckPublicURL(suggested[1]) != nil {
					t.Fatalf("suggested %s is refused too", suggested[1])
				}
				if _, err := operatorendpoint.ParseCloudListen(suggested[2]); err != nil {
					t.Fatalf("suggested listen %s is invalid: %v", suggested[2], err)
				}
			} else if !strings.Contains(message, "https://hub.example.com") {
				t.Fatalf("refusal names no HTTPS example: %s", message)
			}
		})
	}
}

func runHubCheck(script, hub string) (string, error) {
	cmd := exec.Command("bash", script, "--hub", hub)
	if strings.HasSuffix(script, ".ps1") {
		cmd = exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-File", script, "--hub", hub)
	}
	cmd.Env = append(os.Environ(), "CLAWCTL_INSTALL_AGENT_CHECK_HUB=1")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
