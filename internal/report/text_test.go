package report

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

func TestSourcesAreEnglish(t *testing.T) { textguard.Check(t) }
