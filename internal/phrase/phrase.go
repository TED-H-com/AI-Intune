// Package phrase writes sentences from fixed English templates and reads them
// back into the same parts, so a page can show a stored sentence in another
// language without the writer keeping a second copy of its wording.
//
// A template may use four verbs: %s for text, %d for a whole number, %q for
// quoted text and %v for a length of time. A sentence is one or more parts
// written one after another; a Shape lists which parts may follow which.
package phrase

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Code names one template.
type Code string

// Part is one template and the values it was written with: a string for %s
// and %q, an int for %d and a time.Duration for %v.
type Part struct {
	Code Code
	Args []any
}

// P builds a Part.
func P(code Code, args ...any) Part { return Part{Code: code, Args: args} }

// Slot is one place in a sentence: exactly one of Codes, or none of them when
// Optional.
type Slot struct {
	Optional bool
	Codes    []Code
}

// Shape is the order of parts in one kind of sentence.
type Shape []Slot

// Durations writes a length of time and reads it back. Pattern matches every
// string Format writes; Parse returns the length that string stands for.
type Durations struct {
	Format  func(time.Duration) string
	Pattern string
	Parse   func(string) (time.Duration, bool)
}

// Book holds the templates and shapes of one package.
type Book struct {
	templates map[Code]string
	durations Durations
	shapes    []compiledShape
}

type compiledShape struct {
	re    *regexp.Regexp
	slots [][]compiledAlternative
}

type compiledAlternative struct {
	code  Code
	group int
	args  []compiledArg
}

type compiledArg struct {
	verb  byte
	group int
}

// NewBook checks every template and compiles the shapes. Every code that no
// shape names becomes a sentence of its own. It panics on a bad template or a
// shape that names an unknown code, which the owning package's tests catch.
func NewBook(templates map[Code]string, shapes []Shape, durations Durations) *Book {
	b := &Book{templates: templates, durations: durations}
	named := map[Code]bool{}
	for _, shape := range shapes {
		for _, slot := range shape {
			for _, code := range slot.Codes {
				if _, ok := templates[code]; !ok {
					panic(fmt.Sprintf("phrase: shape names unknown code %q", code))
				}
				named[code] = true
			}
		}
	}
	all := append([]Shape(nil), shapes...)
	codes := b.Codes()
	for _, code := range codes {
		if !named[code] {
			all = append(all, Shape{{Codes: []Code{code}}})
		}
	}
	// A sentence with more fixed wording is tried first, so "unknown: expiry
	// time cannot be read" is not read as "unknown: %s".
	sort.SliceStable(all, func(i, j int) bool { return b.literalLength(all[i]) > b.literalLength(all[j]) })
	for _, shape := range all {
		b.shapes = append(b.shapes, b.compile(shape))
	}
	return b
}

// Codes lists every template's code in order.
func (b *Book) Codes() []Code {
	codes := make([]Code, 0, len(b.templates))
	for code := range b.templates {
		codes = append(codes, code)
	}
	sort.Slice(codes, func(i, j int) bool { return codes[i] < codes[j] })
	return codes
}

// Template is the English template of code.
func (b *Book) Template(code Code) string { return b.templates[code] }

// Format writes parts one after another.
func (b *Book) Format(parts ...Part) string {
	var out strings.Builder
	for _, part := range parts {
		template, ok := b.templates[part.Code]
		if !ok {
			panic(fmt.Sprintf("phrase: unknown code %q", part.Code))
		}
		args := make([]any, len(part.Args))
		for i, arg := range part.Args {
			if d, ok := arg.(time.Duration); ok {
				args[i] = b.durations.Format(d)
				continue
			}
			args[i] = arg
		}
		fmt.Fprintf(&out, template, args...)
	}
	return out.String()
}

// Parse reads text back into the parts Format wrote it from. It reports false
// for text no shape matches, such as a sentence stored before the package
// wrote English.
func (b *Book) Parse(text string) ([]Part, bool) {
	for _, shape := range b.shapes {
		m := shape.re.FindStringSubmatchIndex(text)
		if m == nil {
			continue
		}
		parts, ok := shape.read(text, m, b.durations)
		if ok {
			return parts, true
		}
	}
	return nil, false
}

func (s compiledShape) read(text string, m []int, durations Durations) ([]Part, bool) {
	var parts []Part
	for _, slot := range s.slots {
		for _, alt := range slot {
			if m[2*alt.group] < 0 {
				continue
			}
			part := Part{Code: alt.code}
			for _, arg := range alt.args {
				raw := text[m[2*arg.group]:m[2*arg.group+1]]
				switch arg.verb {
				case 's':
					part.Args = append(part.Args, raw)
				case 'q':
					unquoted, err := strconv.Unquote(raw)
					if err != nil {
						return nil, false
					}
					part.Args = append(part.Args, unquoted)
				case 'd':
					n, err := strconv.Atoi(raw)
					if err != nil {
						return nil, false
					}
					part.Args = append(part.Args, n)
				case 'v':
					d, ok := durations.Parse(raw)
					if !ok {
						return nil, false
					}
					part.Args = append(part.Args, d)
				}
			}
			parts = append(parts, part)
			break
		}
	}
	return parts, true
}

func (b *Book) literalLength(shape Shape) int {
	n := 0
	for _, slot := range shape {
		for _, code := range slot.Codes {
			for _, piece := range splitTemplate(b.templates[code]) {
				n += len(piece.literal)
			}
		}
	}
	return n
}

func (b *Book) compile(shape Shape) compiledShape {
	var expr strings.Builder
	expr.WriteString("^")
	group := 0
	out := compiledShape{}
	for _, slot := range shape {
		expr.WriteString("(?:")
		var alts []compiledAlternative
		for i, code := range slot.Codes {
			if i > 0 {
				expr.WriteString("|")
			}
			group++
			alt := compiledAlternative{code: code, group: group}
			expr.WriteString("(")
			for _, piece := range splitTemplate(b.templates[code]) {
				expr.WriteString(regexp.QuoteMeta(piece.literal))
				if piece.verb == 0 {
					continue
				}
				group++
				alt.args = append(alt.args, compiledArg{verb: piece.verb, group: group})
				switch piece.verb {
				case 's':
					expr.WriteString("(.*?)")
				case 'q':
					expr.WriteString(`("(?:[^"\\]|\\.)*")`)
				case 'd':
					expr.WriteString(`(-?[0-9]+)`)
				case 'v':
					expr.WriteString("(" + b.durations.Pattern + ")")
				}
			}
			expr.WriteString(")")
			alts = append(alts, alt)
		}
		expr.WriteString(")")
		if slot.Optional {
			expr.WriteString("?")
		}
		out.slots = append(out.slots, alts)
	}
	expr.WriteString("$")
	out.re = regexp.MustCompile(expr.String())
	return out
}

type templatePiece struct {
	literal string
	verb    byte
}

// splitTemplate cuts a template into literal text, each followed by the verb
// after it; the last piece has no verb.
func splitTemplate(template string) []templatePiece {
	var pieces []templatePiece
	var literal strings.Builder
	for i := 0; i < len(template); i++ {
		c := template[i]
		if c != '%' {
			literal.WriteByte(c)
			continue
		}
		if i+1 >= len(template) {
			panic(fmt.Sprintf("phrase: template %q ends in %%", template))
		}
		i++
		switch verb := template[i]; verb {
		case '%':
			literal.WriteByte('%')
		case 's', 'd', 'q', 'v':
			pieces = append(pieces, templatePiece{literal: literal.String(), verb: verb})
			literal.Reset()
		default:
			panic(fmt.Sprintf("phrase: template %q uses %%%c; only %%s, %%d, %%q and %%v", template, verb))
		}
	}
	return append(pieces, templatePiece{literal: literal.String()})
}
