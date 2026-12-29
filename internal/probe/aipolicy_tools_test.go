package probe

import (
	"slices"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

func TestAIPolicyTools(t *testing.T) {
	names := make([]string, len(providers))
	for i, p := range providers {
		names[i] = p.Name
	}
	slices.Sort(names)
	if !slices.Equal(names, aipolicy.Tools()) {
		t.Fatal("policy tool vocabulary differs from probe providers")
	}
}
