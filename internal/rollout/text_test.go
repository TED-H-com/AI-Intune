package rollout

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

func TestSourcesAreEnglish(t *testing.T) { textguard.Check(t) }

func samplePart(code phrase.Code) phrase.Part {
	part := phrase.P(code)
	template := sentenceTemplates[code]
	for i := 0; i < len(template); i++ {
		if template[i] != '%' || i+1 >= len(template) {
			continue
		}
		i++
		switch template[i] {
		case 's':
			part.Args = append(part.Args, "sampleagent2")
		case 'q':
			part.Args = append(part.Args, `odd "state"`)
		case 'd':
			part.Args = append(part.Args, 3)
		}
	}
	return part
}

// Every reason the gate can write reads back into the parts it was written
// from. The console relies on this to show the reason in Chinese.
func TestEveryPromoteReasonReadsBack(t *testing.T) {
	inShape := map[phrase.Code]bool{}
	var reasons [][]phrase.Part
	for _, shape := range sentenceShapes {
		arrangements := [][]phrase.Part{nil}
		for _, slot := range shape {
			var next [][]phrase.Part
			for _, prefix := range arrangements {
				if slot.Optional {
					next = append(next, prefix)
				}
				for _, code := range slot.Codes {
					inShape[code] = true
					next = append(next, append(append([]phrase.Part(nil), prefix...), samplePart(code)))
				}
			}
			arrangements = next
		}
		reasons = append(reasons, arrangements...)
	}
	for code := range sentenceTemplates {
		if !inShape[code] {
			reasons = append(reasons, []phrase.Part{samplePart(code)})
		}
	}
	for _, parts := range reasons {
		text := Say(parts...)
		if strings.Contains(text, reasonSeparator) {
			t.Errorf("%q holds the reason separator %q", text, reasonSeparator)
		}
		got, ok := ParseSentence(text)
		if !ok || !reflect.DeepEqual(got, parts) {
			t.Errorf("%q read back as %#v, %v; want %#v", text, got, ok, parts)
		}
	}
}

// A locked summary reads back into its reasons, even when a reason quotes a
// Store fact that holds the separator itself.
func TestALockedSummaryReadsBackIntoItsReasons(t *testing.T) {
	loc := time.UTC
	finished := time.Date(2026, 9, 7, 10, 0, 0, 0, loc)
	facts := PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("a", 64), Canary: &CanaryRun{
		DeploymentID: "deployment-1", FinishedAt: finished, Stuck: 1,
		Targets: []CanaryTarget{{
			DisplayName: "samplehub1", JobID: "job-1", Judged: true, Ran: true, Succeeded: true,
			LastObservation: finished.Add(14 * time.Hour), WorkloadObserved: true, OpenClawPresent: true,
			RunningVersion: "2026.9.2", AppliedDigest: strings.Repeat("a", 64), IndependentGate: IndependentGatePassed,
			AppliedReason: JoinReasons([]string{
				Say(phrase.P(SayAppliedOutsideLineage, "job-0")),
				Say(phrase.P(SayAppliedUnfinished, "job-2", "running")),
			}),
		}},
	}}
	d := PromoteGate(facts, finished.Add(14*time.Hour), loc)
	summary := d.Summary()
	list, ok := strings.CutPrefix(summary, LockedSummaryPrefix)
	if !ok {
		t.Fatalf("summary %q does not start with %q", summary, LockedSummaryPrefix)
	}
	read := func(text string) bool { _, ok := ParseSentence(text); return ok }
	got, ok := ParseReasons(list, read)
	if !ok || JoinReasons(got) != list {
		t.Fatalf("ParseReasons(%q) = %q, %v", list, got, ok)
	}
	if _, ok := ParseReasons("promote 鎖著：canary 尚未滿一個完整工作天", read); ok {
		t.Fatal("a summary stored in Chinese read back as English reasons")
	}
}
