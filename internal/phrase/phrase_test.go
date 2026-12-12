package phrase

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/textguard"
)

func TestSourcesAreEnglish(t *testing.T) { textguard.Check(t) }

var minutes = Durations{
	Format:  func(d time.Duration) string { return strconv.Itoa(int(d.Minutes())) + "m" },
	Pattern: `[0-9]+m`,
	Parse: func(s string) (time.Duration, bool) {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "m"))
		return time.Duration(n) * time.Minute, err == nil
	},
}

func TestBookWritesAndReadsBack(t *testing.T) {
	book := NewBook(map[Code]string{
		"down":    "Down for %v (last seen %s)",
		"linger":  "; linger is off",
		"state":   "%s reported state %q at 100%%",
		"unknown": "%s is unknown: %s",
		"noexp":   "%s is unknown: no expiry",
		"count":   "%d lines",
	}, []Shape{{{Codes: []Code{"down"}}, {Optional: true, Codes: []Code{"linger"}}}}, minutes)

	for _, parts := range [][]Part{
		{P("down", 5*time.Minute, "12:00")},
		{P("down", 5*time.Minute, "12:00"), P("linger")},
		{P("state", "claude", `odd "one"`)},
		{P("unknown", "grok", "file missing")},
		{P("noexp", "grok")},
		{P("count", -3)},
	} {
		text := book.Format(parts...)
		got, ok := book.Parse(text)
		if !ok || !reflect.DeepEqual(got, parts) {
			t.Errorf("%q read back as %#v, %v; want %#v", text, got, ok, parts)
		}
	}
	if got := book.Format(P("state", "claude", "x")); got != `claude reported state "x" at 100%` {
		t.Errorf("Format = %q", got)
	}
	for _, text := range []string{"; linger is off", "Down for 5 minutes (last seen 12:00)", "something else"} {
		if parts, ok := book.Parse(text); ok {
			t.Errorf("Parse(%q) = %#v, want no parts", text, parts)
		}
	}
}

func TestBookRefusesUnknownVerbsAndCodes(t *testing.T) {
	for name, build := range map[string]func(){
		"verb":       func() { NewBook(map[Code]string{"a": "%x"}, nil, minutes) },
		"trailing %": func() { NewBook(map[Code]string{"a": "100%"}, nil, minutes) },
		"shape code": func() { NewBook(map[Code]string{"a": "a"}, []Shape{{{Codes: []Code{"b"}}}}, minutes) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("NewBook accepted it")
				}
			}()
			build()
		})
	}
}
