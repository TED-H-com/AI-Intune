package aipolicy

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	errUnsupportedSyntax = errors.New("unsupported_syntax")
	errParse             = errors.New("parse_failed")

	tomlInteger  = regexp.MustCompile(`^[+-]?[0-9]+(_[0-9]+)*$`)
	tomlFloat    = regexp.MustCompile(`^[+-]?([0-9](_?[0-9])*(\.[0-9](_?[0-9])*)?([eE][+-]?[0-9](_?[0-9])*)?|inf|nan)$`)
	tomlDateTime = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2}([Tt].*)?|[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?)$`)
	tomlBaseInt  = regexp.MustCompile(`^0(x[0-9A-Fa-f](_?[0-9A-Fa-f])*|o[0-7](_?[0-7])*|b[01](_?[01])*)$`)
)

// A table reached through a header or dotted key can have more children.
// Inline tables are complete values, so they are never added to children.
type tomlTable struct {
	values   map[string]any
	children map[string]*tomlTable
	header   bool
	dotted   bool
}

func newTable() *tomlTable {
	return &tomlTable{values: make(map[string]any), children: make(map[string]*tomlTable)}
}

func (t *tomlTable) descend(keys []string, dotted bool) (*tomlTable, error) {
	for _, key := range keys {
		child := t.children[key]
		if child == nil {
			if _, exists := t.values[key]; exists {
				return nil, errUnsupportedSyntax
			}
			child = newTable()
			t.children[key] = child
			t.values[key] = child.values
		}
		if dotted {
			if child.header {
				return nil, errUnsupportedSyntax
			}
			child.dotted = true
		}
		t = child
	}
	return t, nil
}

type tomlReader struct {
	rest string
}

func parseTOMLSubset(b []byte) (map[string]any, error) {
	if !utf8.Valid(b) {
		return nil, errParse
	}
	p := tomlReader{rest: strings.ReplaceAll(string(b), "\r\n", "\n")}
	for _, r := range p.rest {
		if (r < ' ' && r != '\n' && r != '\t') || r == '\x7f' {
			return nil, errParse
		}
	}
	root := newTable()
	current := root
	for p.lines(); p.rest != ""; p.lines() {
		if p.take("[") {
			if p.take("[") {
				return nil, errUnsupportedSyntax
			}
			keys, err := p.key()
			if err != nil {
				return nil, err
			}
			if !p.take("]") {
				return nil, errParse
			}
			current, err = root.descend(keys, false)
			if err != nil || current.header || current.dotted {
				return nil, errUnsupportedSyntax
			}
			current.header = true
		} else if err := p.assignment(current); err != nil {
			return nil, err
		}
		p.space()
		if p.rest != "" && p.rest[0] != '\n' && p.rest[0] != '#' {
			return nil, errParse
		}
	}
	return root.values, nil
}

func (p *tomlReader) take(prefix string) bool {
	var ok bool
	p.rest, ok = strings.CutPrefix(p.rest, prefix)
	return ok
}

func (p *tomlReader) space() {
	p.rest = strings.TrimLeft(p.rest, " \t")
}

// lines skips whitespace and comments between statements or array items.
func (p *tomlReader) lines() {
	for {
		p.rest = strings.TrimLeft(p.rest, " \t\n")
		if !p.take("#") {
			return
		}
		_, p.rest, _ = strings.Cut(p.rest, "\n")
	}
}

func (p *tomlReader) key() ([]string, error) {
	var keys []string
	for {
		p.space()
		if p.rest == "" {
			return nil, errParse
		}
		if p.rest[0] == '"' || p.rest[0] == '\'' {
			key, err := p.quoted()
			if err != nil {
				return nil, err
			}
			keys = append(keys, key)
		} else {
			n := 0
			for n < len(p.rest) && bareKeyChar(p.rest[n]) {
				n++
			}
			if n == 0 {
				return nil, errParse
			}
			keys = append(keys, p.rest[:n])
			p.rest = p.rest[n:]
		}
		p.space()
		if !p.take(".") {
			return keys, nil
		}
	}
}

func bareKeyChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func (p *tomlReader) assignment(t *tomlTable) error {
	keys, err := p.key()
	if err != nil {
		return err
	}
	if !p.take("=") {
		return errParse
	}
	parent, err := t.descend(keys[:len(keys)-1], true)
	if err != nil {
		return err
	}
	key := keys[len(keys)-1]
	if _, exists := parent.values[key]; exists {
		return errUnsupportedSyntax
	}
	p.space()
	value, err := p.value()
	if err != nil {
		return err
	}
	parent.values[key] = value
	return nil
}

func (p *tomlReader) value() (any, error) {
	if p.rest == "" {
		return nil, errParse
	}
	switch p.rest[0] {
	case '"', '\'':
		return p.quoted()
	case '[':
		return p.array()
	case '{':
		return p.inlineTable()
	}
	n := strings.IndexAny(p.rest, " \t\n,]}#")
	if n == -1 {
		n = len(p.rest)
	}
	word := p.rest[:n]
	p.rest = p.rest[n:]
	switch {
	case word == "true", word == "false":
		return word == "true", nil
	case tomlInteger.MatchString(word):
		i, err := strconv.ParseInt(strings.ReplaceAll(word, "_", ""), 10, 64)
		if err != nil {
			return nil, errParse
		}
		return i, nil
	case tomlFloat.MatchString(word), tomlBaseInt.MatchString(word), tomlDateTime.MatchString(word):
		return nil, errUnsupportedSyntax
	default:
		return nil, errParse
	}
}

func (p *tomlReader) quoted() (string, error) {
	quote := p.rest[0]
	if strings.HasPrefix(p.rest, `"""`) || strings.HasPrefix(p.rest, "'''") {
		return "", errUnsupportedSyntax
	}
	p.rest = p.rest[1:]
	var s strings.Builder
	for p.rest != "" {
		c := p.rest[0]
		p.rest = p.rest[1:]
		switch {
		case c == quote:
			return s.String(), nil
		case c == '\n':
			return "", errParse
		case quote == '"' && c == '\\':
			r, err := p.escape()
			if err != nil {
				return "", err
			}
			s.WriteRune(r)
		default:
			s.WriteByte(c)
		}
	}
	return "", errParse
}

func (p *tomlReader) escape() (rune, error) {
	if p.rest == "" {
		return 0, errParse
	}
	c := p.rest[0]
	p.rest = p.rest[1:]
	switch c {
	case '"', '\\':
		return rune(c), nil
	case 'n':
		return '\n', nil
	case 'r':
		return '\r', nil
	case 't':
		return '\t', nil
	case 'u', 'U':
		n := 4
		if c == 'U' {
			n = 8
		}
		if len(p.rest) < n {
			return 0, errParse
		}
		v, err := strconv.ParseUint(p.rest[:n], 16, 32)
		if err != nil || v > utf8.MaxRune || !utf8.ValidRune(rune(v)) {
			return 0, errParse
		}
		p.rest = p.rest[n:]
		return rune(v), nil
	default:
		return 0, errParse
	}
}

func (p *tomlReader) array() ([]any, error) {
	p.rest = p.rest[1:]
	p.lines()
	values := []any{}
	var kind byte
	for !p.take("]") {
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		var itemKind byte
		switch value.(type) {
		case string:
			itemKind = '"'
		case map[string]any:
			itemKind = '{'
		default:
			return nil, errUnsupportedSyntax
		}
		if kind != 0 && kind != itemKind {
			return nil, errUnsupportedSyntax
		}
		kind = itemKind
		values = append(values, value)
		p.lines()
		if !p.take(",") {
			if !p.take("]") {
				return nil, errParse
			}
			break
		}
		p.lines()
	}
	return values, nil
}

func (p *tomlReader) inlineTable() (map[string]any, error) {
	p.rest = p.rest[1:]
	t := newTable()
	p.space()
	if p.take("}") {
		return t.values, nil
	}
	for {
		if err := p.assignment(t); err != nil {
			return nil, err
		}
		p.space()
		if p.take("}") {
			return t.values, nil
		}
		if !p.take(",") {
			return nil, errParse
		}
	}
}
