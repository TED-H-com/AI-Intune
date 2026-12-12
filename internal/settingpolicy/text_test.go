package settingpolicy

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

// TestSourcesAreEnglish guards the sentences this package hands to the API,
// the CLI and the daily report; the console words them through its catalog.
func TestSourcesAreEnglish(t *testing.T) { textguard.Check(t) }
