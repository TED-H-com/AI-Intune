package operator

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type installLinks struct{ digest string }

func (l installLinks) Target(platform, arch string) (HelperTarget, bool) {
	file := "clawctl-policy-helper"
	if platform == "windows" {
		file += ".exe"
	}
	return HelperTarget{platform + "-" + arch, file, l.digest, 123}, l.digest != ""
}

func (l installLinks) Link(base string, target HelperTarget, now time.Time) (string, time.Time) {
	return base + "/v1/ai-policy/helper/" + target.Name + "?expires=1700003600&sig=test", now.Add(time.Hour)
}

func TestAIHelperInstall(t *testing.T) {
	st := newOperatorChangeStore(t)
	s := New(st)
	now := time.Unix(1700000000, 0).UTC()
	const base = "https://hub.example"
	const digest = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	links := installLinks{digest}
	for _, m := range []store.Machine{
		{MachineID: "node", OS: "linux", Arch: "amd64"},
		{MachineID: "unknown"},
		{MachineID: "unsupported", OS: "linux", Arch: "mips"},
		{MachineID: "bad'id", OS: "linux", Arch: "amd64"},
		{MachineID: "retired", OS: "linux", Arch: "amd64", RetiredAt: &now},
	} {
		m.CreatedAt, m.DisplayName = now, m.MachineID
		if err := st.UpsertMachine(m); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func(id, url string, l HelperLinks, status int, code string) string {
		t.Helper()
		got, err := s.AIHelperInstall(id, url, l, now)
		httpStatus, gotCode, detail := HTTPError(err)
		if err == nil || got != (AIHelperInstall{}) || httpStatus != status || gotCode != code {
			t.Fatalf("machine %q: got %d %s, want %d %s", id, httpStatus, gotCode, status, code)
		}
		return detail
	}
	refuse("node", base, links, 409, "signing_key_unavailable")
	priv := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	st.ConfigureAIPolicySigner(priv)
	key := aipolicy.FormatPublicKey(priv.Public().(ed25519.PublicKey))
	refuse("missing", base, links, 404, "MACHINE_NOT_FOUND")
	refuse("retired", base, links, 404, "MACHINE_NOT_FOUND")
	refuse("unknown", base, links, 409, "MACHINE_PLATFORM_UNKNOWN")
	refuse("unsupported", base, links, 409, "MACHINE_PLATFORM_UNSUPPORTED")
	refuse("bad'id", base, links, 409, "MACHINE_PLATFORM_UNSUPPORTED")
	if refuse("node", base, installLinks{}, 409, "HELPER_DOWNLOAD_UNAVAILABLE") != "This Hub has no policy helper for this platform." {
		t.Error("wrong unavailable helper message")
	}
	if refuse("node", "", links, 409, "HELPER_DOWNLOAD_UNAVAILABLE") != "Configure the operator public URL before downloading a keyed installer" {
		t.Error("wrong unset URL message")
	}
	for _, tc := range []struct{ platform, probe, file, shell, command string }{
		{"linux", "Ubuntu 24.04", "clawctl-policy-helper", "sh", `(
set -e
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
curl -fsS --connect-timeout 10 -o "$d/clawctl-policy-helper" 'https://hub.example/v1/ai-policy/helper/linux-arm64?expires=1700003600&sig=test'
printf '%s  %s\n' 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789' "$d/clawctl-policy-helper" | sha256sum -c -
chmod 0755 "$d/clawctl-policy-helper"
"$d/clawctl-policy-helper" install --machine 'node' --key '` + key + `'
)
`},
		{"darwin", "macOS 15", "clawctl-policy-helper", "sh", `(
set -e
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
curl -fsS --connect-timeout 10 -o "$d/clawctl-policy-helper" 'https://hub.example/v1/ai-policy/helper/darwin-arm64?expires=1700003600&sig=test'
printf '%s  %s\n' 'abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789' "$d/clawctl-policy-helper" | shasum -a 256 -c -
chmod 0755 "$d/clawctl-policy-helper"
sudo "$d/clawctl-policy-helper" install --machine 'node' --key '` + key + `'
)
`},
		{"windows", "Windows 11", "clawctl-policy-helper.exe", "powershell", `& {
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$d = Join-Path $env:TEMP ([guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $d | Out-Null
try {
$f = Join-Path $d 'clawctl-policy-helper.exe'
Invoke-WebRequest -UseBasicParsing -Uri 'https://hub.example/v1/ai-policy/helper/windows-arm64?expires=1700003600&sig=test' -OutFile $f -TimeoutSec 300 -MaximumRedirection 0
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $f).Hash -ne 'ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789') { throw 'Checksum mismatch' }
& $f install --machine 'node' --key '` + key + `'
} finally {
Remove-Item -LiteralPath $d -Recurse -Force
}
}
`},
	} {
		now = now.Add(time.Second)
		if err := st.RecordObservation("node", model.ObservationBatch{MeasuredAt: now, Identity: model.Identity{
			Hostname: "node", OS: tc.probe, Arch: "aarch64",
		}}, now); err != nil {
			t.Fatal(err)
		}
		got, err := s.AIHelperInstall("node", base, links, time.Unix(1700000000, 0))
		if err != nil || got.SchemaVersion != 1 || got.MachineID != "node" || got.Platform.OS != tc.platform ||
			got.Platform.Arch != "arm64" || got.Shell != tc.shell || got.FileName != tc.file || got.SizeBytes != 123 ||
			got.SHA256 != digest || got.ExpiresAt != "2023-11-14T23:13:20Z" || got.Command != tc.command ||
			got.URL != base+"/v1/ai-policy/helper/"+tc.platform+"-arm64?expires=1700003600&sig=test" {
			t.Errorf("%s descriptor: %+v, %v", tc.platform, got, err)
		}
	}
}

func TestAIHelperInstallShell(t *testing.T) {
	for _, tool := range []string{"sh", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	bin := t.TempDir()
	const script = `#!/bin/sh
printf '%s\n' "$@" > "$MARKER"
`
	for name, body := range map[string]string{
		"curl": `while [ "$#" -gt 0 ] && [ "$1" != -o ]; do shift; done
[ "$1" = -o ] || exit 1
cat > "$2" <<'SCRIPT'
` + script + "SCRIPT\n",
		"sudo": `exec "$@"`,
		"shasum": `[ "$*" = "-a 256 -c -" ] || exit 1
exec sha256sum -c -`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	st := newOperatorChangeStore(t)
	st.ConfigureAIPolicySigner(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
	list, err := st.AIRoles()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	for _, platform := range []string{"linux", "darwin"} {
		if err := st.UpsertMachine(store.Machine{MachineID: platform, DisplayName: platform, OS: platform, Arch: "amd64", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		for _, correct := range []bool{true, false} {
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
			if !correct {
				digest = strings.Repeat("0", 64)
			}
			d, err := New(st).AIHelperInstall(platform, "https://hub.example", installLinks{digest}, now)
			if err != nil {
				t.Fatal(err)
			}
			tmp, marker := t.TempDir(), filepath.Join(t.TempDir(), "marker")
			cmd := exec.Command("sh", "-s")
			cmd.Stdin = strings.NewReader(d.Command)
			cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "TMPDIR=" + tmp, "MARKER=" + marker}
			body, runErr := cmd.CombinedOutput()
			got, readErr := os.ReadFile(marker)
			if correct {
				if runErr != nil || readErr != nil || string(got) != "install\n--machine\n"+platform+"\n--key\n"+list.Signing.PublicKey+"\n" {
					t.Errorf("%s install: %v %s, marker %q", platform, runErr, body, got)
				}
			} else if runErr == nil || !os.IsNotExist(readErr) {
				t.Errorf("%s ran with a bad checksum", platform)
			}
			if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
				t.Errorf("%s cleanup: %v %v", platform, files, err)
			}
		}
	}
}
