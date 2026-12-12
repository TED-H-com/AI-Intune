package state

import (
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

func TestSourcesAreEnglish(t *testing.T) { textguard.Check(t) }

// Every sentence the judge can write reads back into the parts it was
// written from: each template alone, and every arrangement each shape
// allows. The console relies on this to show the reason in Chinese.
func TestEveryJudgeSentenceShapeReadsBack(t *testing.T) {
	sample := func(code phrase.Code) phrase.Part {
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
			case 'v':
				part.Args = append(part.Args, 90*time.Minute)
			}
		}
		return part
	}
	check := func(parts []phrase.Part) {
		t.Helper()
		text := say(parts...)
		got, ok := ParseSentence(text)
		if !ok || !reflect.DeepEqual(got, parts) {
			t.Errorf("%q read back as %#v, %v; want %#v", text, got, ok, parts)
		}
	}
	inShape := map[phrase.Code]bool{}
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
					next = append(next, append(append([]phrase.Part(nil), prefix...), sample(code)))
				}
			}
			arrangements = next
		}
		for _, parts := range arrangements {
			check(parts)
		}
	}
	for code := range sentenceTemplates {
		if !inShape[code] {
			check([]phrase.Part{sample(code)})
		}
	}
}

// A sentence stored before the judge wrote English does not read back; the
// console shows it as it was written.
func TestAChineseSentenceDoesNotReadBack(t *testing.T) {
	for _, text := range []string{"節點剛回報，但 OpenClaw process 不存在", "失聯", ""} {
		if parts, ok := ParseSentence(text); ok {
			t.Errorf("ParseSentence(%q) = %#v, want no parts", text, parts)
		}
	}
}
