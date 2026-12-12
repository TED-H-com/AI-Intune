package model

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

// The earlier device-sync excerpt stays Chinese on purpose: Agents released
// before the English one still send it, and the Hub must keep accepting it.
func TestSourcesAreEnglish(t *testing.T) {
	textguard.Check(t, "同步要求已接受；工作單終態後排入一輪完整觀測。")
}
