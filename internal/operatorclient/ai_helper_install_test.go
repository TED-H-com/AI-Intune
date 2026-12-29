package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestAIHelperInstallClient(t *testing.T) {
	const key = "ed25519:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	var response operator.AIHelperInstall
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/v1/operator/ai-policy/helper-install?machine=node" {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	c := operatorClientForServer(t, server)
	good := operator.AIHelperInstall{
		SchemaVersion: 1, MachineID: "node", Platform: catalog.Platform{OS: "linux", Arch: "amd64"},
		FileName: "clawctl-policy-helper", SizeBytes: 1234, SHA256: strings.Repeat("a", 64), Shell: "sh",
		URL:       c.base.String() + "/v1/ai-policy/helper/linux-amd64?expires=1700003600&sig=" + strings.Repeat("A", 43),
		ExpiresAt: "2023-11-14T23:13:20Z",
	}
	good.Command = good.CommandForKey(key)
	for _, platform := range []string{"linux", "windows", "darwin"} {
		response = good
		response.Platform.OS = platform
		response.URL = strings.Replace(good.URL, "linux-amd64", platform+"-amd64", 1)
		if platform == "windows" {
			response.Shell, response.FileName = "powershell", "clawctl-policy-helper.exe"
		}
		response.Command = response.CommandForKey(key)
		if got, err := c.AIHelperInstall(t.Context(), "node"); err != nil || got != response {
			t.Fatalf("%s: valid descriptor refused: %v", platform, err)
		}
	}
	// The link carries the Hub's public URL, not the client's API address.
	for _, origin := range []string{"https://hub.example", "http://100.64.0.9:9000", "https://[fd7a:115c::1]:8443"} {
		response = good
		response.URL = strings.Replace(good.URL, c.base.String(), origin, 1)
		response.Command = response.CommandForKey(key)
		if got, err := c.AIHelperInstall(t.Context(), "node"); err != nil || got != response {
			t.Fatalf("%s: valid descriptor refused: %v", origin, err)
		}
	}
	for name, mutate := range map[string]func(*operator.AIHelperInstall){
		"schema":        func(d *operator.AIHelperInstall) { d.SchemaVersion++ },
		"machine":       func(d *operator.AIHelperInstall) { d.MachineID = "other" },
		"os":            func(d *operator.AIHelperInstall) { d.Platform.OS = "freebsd" },
		"arch":          func(d *operator.AIHelperInstall) { d.Platform.Arch = "mips" },
		"shell":         func(d *operator.AIHelperInstall) { d.Shell = "powershell" },
		"file name":     func(d *operator.AIHelperInstall) { d.FileName += ".exe" },
		"size":          func(d *operator.AIHelperInstall) { d.SizeBytes = 0 },
		"digest case":   func(d *operator.AIHelperInstall) { d.SHA256 = strings.ToUpper(d.SHA256) },
		"digest length": func(d *operator.AIHelperInstall) { d.SHA256 = d.SHA256[1:] },
		"expiry":        func(d *operator.AIHelperInstall) { d.ExpiresAt = "bad" },
		"signature":     func(d *operator.AIHelperInstall) { d.URL += "!" },
		"scheme": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "ftp://hub.example", 1)
		},
		"scheme case": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "HTTPS://hub.example", 1)
		},
		"user info": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "https://user@hub.example", 1)
		},
		"quote in host": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "https://hub'.example", 1)
		},
		"dollar in host": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "https://hub$.example", 1)
		},
		"no host": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "https://", 1)
		},
		"path prefix": func(d *operator.AIHelperInstall) {
			d.URL = strings.Replace(d.URL, c.base.String(), "https://hub.example/hub", 1)
		},
		"target":        func(d *operator.AIHelperInstall) { d.URL = strings.Replace(d.URL, "linux-amd64", "linux-arm64", 1) },
		"command URL":   func(d *operator.AIHelperInstall) { d.Command = strings.Replace(d.Command, d.URL, "other", 1) },
		"command ID":    func(d *operator.AIHelperInstall) { d.Command = strings.Replace(d.Command, "'node'", "'other'", 1) },
		"key":           func(d *operator.AIHelperInstall) { d.Command = d.CommandForKey("ed25519:bad") },
		"missing key":   func(d *operator.AIHelperInstall) { d.Command = strings.Replace(d.Command, "--key", "--other", 1) },
		"extra command": func(d *operator.AIHelperInstall) { d.Command += "echo unexpected\n" },
	} {
		response = good
		mutate(&response)
		// Keep the command consistent with mutated metadata so each field
		// must pass validation independently of the command check.
		if response.Command == good.Command {
			response.Command = response.CommandForKey(key)
		}
		if _, err := c.AIHelperInstall(t.Context(), "node"); err == nil {
			t.Errorf("accepted invalid %s", name)
		}
	}
}
