// Package join embeds the public, secret-free bootstrap scripts.
package join

import (
	_ "embed"
	"strings"

	"github.com/TED-H-com/AI-Intune/ops"
)

//go:embed join.sh
var template string

// Use the same installer for local checks before a bundle is authorized.
var Script = strings.Replace(template, "@@CLAWCTL_INSTALL_AGENT@@", ops.AgentInstaller, 1)

//go:embed join.ps1
var PowerShell string
