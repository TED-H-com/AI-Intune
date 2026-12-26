// Package ops exposes the Linux installer for the public join script.
package ops

import _ "embed"

//go:embed install-agent.sh
var AgentInstaller string
