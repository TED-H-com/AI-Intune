package operator

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type HelperTarget = struct {
	Name, FileName, SHA256 string
	Size                   int64
}

type HelperLinks interface {
	Target(platform, arch string) (HelperTarget, bool)
	Link(base string, target HelperTarget, now time.Time) (string, time.Time)
}

type AIHelperInstall struct {
	SchemaVersion int              `json:"schema_version"`
	MachineID     string           `json:"machine_id"`
	Platform      catalog.Platform `json:"platform"`
	FileName      string           `json:"file_name"`
	SHA256        string           `json:"sha256"`
	SizeBytes     int64            `json:"size_bytes"`
	URL           string           `json:"url"`
	ExpiresAt     string           `json:"expires_at"`
	Shell         string           `json:"shell"`
	Command       string           `json:"command"`
}

func (s *Service) AIHelperInstall(machine, base string, links HelperLinks, now time.Time) (AIHelperInstall, error) {
	var out AIHelperInstall
	if !aipolicy.ValidMachineID(machine) {
		return out, &store.OperatorRequestError{Code: store.OperatorCodeMachinePlatformUnsupported, Detail: "The policy helper cannot use this machine ID."}
	}
	m, err := s.store.GetMachine(machine)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !m.InDenominator()) {
		return out, store.ProfileAssignmentRejection(store.OperatorCodeMachineNotFound)
	}
	if err != nil {
		return out, err
	}
	m.OS, m.Arch, err = s.store.MachinePlatformIdentity(machine)
	if err != nil {
		return out, err
	}
	platform, err := catalogPlatformFromMachine(m)
	if err != nil {
		var resolution *catalog.ResolutionError
		if errors.As(err, &resolution) && resolution.Code == catalog.CodeUnsupportedPlatform {
			return out, &store.OperatorRequestError{Code: store.OperatorCodeMachinePlatformUnsupported, Detail: "The policy helper does not support this platform."}
		}
		return out, store.ProfileAssignmentRejection(store.OperatorCodeMachinePlatformUnknown)
	}
	list, err := s.AIRoles()
	if err != nil {
		return out, err
	}
	if list.Signing.State != "configured" {
		return out, &store.OperatorRequestError{Code: "signing_key_unavailable", Detail: "Configure the AI policy signing key."}
	}
	var target HelperTarget
	var ok bool
	if links != nil {
		target, ok = links.Target(platform.OS, platform.Arch)
	}
	if !ok {
		return out, &store.OperatorRequestError{Code: store.OperatorCodeHelperDownloadUnavailable, Detail: "This Hub has no policy helper for this platform."}
	}
	if base == "" {
		return out, &store.OperatorRequestError{Code: store.OperatorCodeHelperDownloadUnavailable, Detail: "Configure the operator public URL before downloading a keyed installer"}
	}
	link, expires := links.Link(base, target, now)
	out = AIHelperInstall{
		SchemaVersion: 1, MachineID: machine, Platform: platform, FileName: target.FileName,
		SHA256: target.SHA256, SizeBytes: target.Size, URL: link, ExpiresAt: expires.UTC().Format(time.RFC3339), Shell: "sh",
	}
	if platform.OS == "windows" {
		out.Shell = "powershell"
	}
	out.Command = out.CommandForKey(list.Signing.PublicKey)
	return out, nil
}

// CommandForKey renders the complete statement so the CLI can verify it
// against the descriptor before printing a command to run as administrator.
func (d AIHelperInstall) CommandForKey(publicKey string) string {
	if d.Platform.OS == "windows" {
		return fmt.Sprintf(`& {
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$d = Join-Path $env:TEMP ([guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $d | Out-Null
try {
$f = Join-Path $d 'clawctl-policy-helper.exe'
Invoke-WebRequest -UseBasicParsing -Uri '%s' -OutFile $f -TimeoutSec 300 -MaximumRedirection 0
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $f).Hash -ne '%s') { throw 'Checksum mismatch' }
& $f install --machine '%s' --key '%s'
} finally {
Remove-Item -LiteralPath $d -Recurse -Force
}
}
`, d.URL, strings.ToUpper(d.SHA256), d.MachineID, publicKey)
	}
	check, sudo := "sha256sum -c -", ""
	if d.Platform.OS == "darwin" {
		check, sudo = "shasum -a 256 -c -", "sudo "
	}
	return fmt.Sprintf(`(
set -e
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
curl -fsS --connect-timeout 10 -o "$d/clawctl-policy-helper" '%s'
printf '%%s  %%s\n' '%s' "$d/clawctl-policy-helper" | %s
chmod 0755 "$d/clawctl-policy-helper"
%s"$d/clawctl-policy-helper" install --machine '%s' --key '%s'
)
`, d.URL, d.SHA256, check, sudo, d.MachineID, publicKey)
}
