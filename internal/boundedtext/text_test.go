package boundedtext

import "testing"

func TestOneLineReplacesEveryLineBreakingOrInvisibleCharacter(t *testing.T) {
	for input, want := range map[string]string{
		"plain text":                     "plain text",
		"a\nb\rc\td":                     "a\uFFFDb\uFFFDc\uFFFDd",
		"a\u2028b\u2029c\u0085d":         "a\uFFFDb\uFFFDc\uFFFDd",
		"name\u202eexe.txt\x1b[2J\a":     "name\uFFFDexe.txt\uFFFD[2J\uFFFD",
		"bad\xffbyte":                    "bad\uFFFDbyte",
		"Traditional \u4e2d\u6587 stays": "Traditional \u4e2d\u6587 stays",
	} {
		if got := OneLine(input); got != want {
			t.Errorf("OneLine(%q) = %q, want %q", input, got, want)
		}
	}
}
