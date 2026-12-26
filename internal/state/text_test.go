package state

import (
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

func TestSourcesAreEnglish(t *testing.T) {
	// Only the read-only book has Chinese literals.
	legacy := []string{legacyDurationPattern}
	for unit := range legacyUnits {
		legacy = append(legacy, unit)
	}
	for _, template := range legacyTemplates {
		legacy = append(legacy, template)
	}
	textguard.Check(t, legacy...)
}

// Every sentence the judge can write reads back into the parts it was
// written from: each template alone, and every arrangement each shape
// allows. The console relies on this to show the reason in Chinese.
func TestEveryJudgeSentenceShapeReadsBack(t *testing.T) {
	checkJudgeShapes(t, sentences, sentenceShapes, ParseSentence)
}

func TestEveryLegacyJudgeSentenceShapeReadsBack(t *testing.T) {
	// Include the spellings also accepted by the current book.
	if got := len(legacyTemplates); got != 67 {
		t.Fatalf("legacy book has %d templates, want 67", got)
	}
	checkJudgeShapes(t, legacySentences, judgeShapes(false), legacySentences.Parse)
}

func checkJudgeShapes(t *testing.T, book *phrase.Book, shapes []phrase.Shape, read func(string) ([]phrase.Part, bool)) {
	t.Helper()
	sample := func(code phrase.Code) phrase.Part {
		part := phrase.P(code)
		template := book.Template(code)
		for i := 0; i < len(template); i++ {
			if template[i] != '%' || i+1 >= len(template) {
				continue
			}
			i++
			switch template[i] {
			case 's':
				part.Args = append(part.Args, "sample-host-1")
			case 'q':
				part.Args = append(part.Args, `odd "state"`)
			case 'd':
				part.Args = append(part.Args, 3)
			case 'v':
				part.Args = append(part.Args, 90*time.Minute)
			}
		}
		return part
	}
	check := func(parts []phrase.Part) {
		t.Helper()
		text := book.Format(parts...)
		got, ok := read(text)
		if !ok || !reflect.DeepEqual(got, parts) {
			t.Errorf("%q read back as %#v, %v; want %#v", text, got, ok, parts)
		}
		history := HistoryParts(parts)
		if got, ok := sentences.Parse(say(history...)); !ok || !reflect.DeepEqual(got, history) {
			t.Errorf("history for %q read back as %#v, want %#v", text, got, history)
		}
	}
	inShape := map[phrase.Code]bool{}
	for _, shape := range shapes {
		arrangements := [][]phrase.Part{nil}
		for _, slot := range shape {
			var next [][]phrase.Part
			for _, prefix := range arrangements {
				if slot.Optional {
					next = append(next, prefix)
				}
				for _, code := range slot.Codes {
					inShape[code] = true
					next = append(next, append(append([]phrase.Part(nil), prefix...), sample(code)))
				}
			}
			arrangements = next
		}
		for _, parts := range arrangements {
			check(parts)
		}
	}
	for _, code := range book.Codes() {
		if !inShape[code] {
			check([]phrase.Part{sample(code)})
		}
	}
}

func TestChineseJudgeSentenceReadsOnlyThroughTheStoredReader(t *testing.T) {
	const stored = "節點剛回報，但 OpenClaw process 不存在"
	if _, ok := Sentences().Parse(stored); ok {
		t.Fatal("the current book accepted legacy wording")
	}
	if parts, ok := ParseSentence(stored); !ok || !reflect.DeepEqual(parts, []phrase.Part{phrase.P(sayOpenClawStopped)}) {
		t.Errorf("stored sentence read as %#v", parts)
	}
	for _, text := range []string{"失聯", ""} {
		if parts, ok := ParseSentence(text); ok {
			t.Errorf("ParseSentence(%q) = %#v, want no parts", text, parts)
		}
	}
}
