package aipolicy

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	namePattern       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	serverNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func validText(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 200 || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if forbiddenRune(r) {
			return false
		}
	}
	return ScanSecrets([]byte(s)).Count == 0
}

// forbiddenRune reports the characters no text or command string may hold:
// controls (Cc), format characters (Cf: bidi controls, zero-width
// characters, U+FEFF), private use (Co), the line and paragraph separators,
// and the replacement character.
func forbiddenRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) ||
		r == '\u2028' || r == '\u2029' || r == utf8.RuneError
}

func validName(s string) bool {
	return namePattern.MatchString(s)
}

func validServerName(s string) bool {
	return serverNamePattern.MatchString(s)
}

func validURL(s string) bool {
	if len(s) > 512 || !(strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")) {
		return false
	}
	// Printable ASCII only: a URL never needs a space, a control or a
	// character that can reorder how it is displayed.
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return ScanSecrets([]byte(s)).Count == 0
}

func validCommand(c []string) bool {
	if len(c) == 0 || len(c) > 32 {
		return false
	}
	for _, s := range c {
		if len(s) == 0 || len(s) > 512 || !utf8.ValidString(s) ||
			strings.IndexFunc(s, forbiddenRune) >= 0 || ScanSecrets([]byte(s)).Count != 0 {
			return false
		}
	}
	return true
}
