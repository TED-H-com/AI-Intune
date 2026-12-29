package aipolicy

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestScanSecrets(t *testing.T) {
	repeat := func(n int) string { return strings.Repeat("A", n) }
	tokenCases := []string{"sk-ant-" + repeat(20), "sk-proj-" + repeat(20), "sk-" + repeat(32),
		"github_pat_" + repeat(30), "glpat-" + repeat(20), "AIza" + repeat(35)}
	for _, suffix := range "pousr" {
		tokenCases = append(tokenCases, "gh"+string(suffix)+"_"+repeat(30))
	}
	for _, suffix := range "abposr" {
		tokenCases = append(tokenCases, "xox"+string(suffix)+"-"+repeat(10))
	}
	categories := []string{"private_key", "token_prefix", "bearer", "jwt", "aws_key"}
	groups := [][]string{
		{"-----BEGIN PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----"},
		tokenCases,
		{"BeArEr " + repeat(20), "bearer\t" + repeat(20)},
		{"eyJ" + repeat(10) + "." + repeat(10) + "." + repeat(10)},
		{"AKIA" + repeat(16), "ASIA" + repeat(16)},
	}
	var all []string
	for i, group := range groups {
		for j, s := range group {
			got := ScanSecrets([]byte(s))
			if got.Count != 1 || !slices.Equal(got.Categories, []string{categories[i]}) {
				t.Errorf("wrong result for category %s alternative %d", categories[i], j)
			}
			all = append(all, s)
		}
	}
	slices.Reverse(all)
	got := ScanSecrets([]byte(strings.Join(all, "\n")))
	if RulesetVersion != "ai-file-rules/1" || got.Count != len(all) || !slices.Equal(got.Categories, categories) {
		t.Fatal("ruleset version, summed count or category order differs")
	}
	misses := []string{"sk-" + repeat(31), "ghp_" + repeat(29), "AKIA" + repeat(15), "bearer " + repeat(19),
		"eyJ" + repeat(10) + "." + repeat(10), "AKIA" + repeat(17), "xghp_" + repeat(30)}
	got = ScanSecrets([]byte(strings.Join(misses, "\n")))
	if got.Count != 0 || len(got.Categories) != 0 {
		t.Fatal("near misses should not match")
	}
}

func TestTokens(t *testing.T) {
	key1, key2 := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	data := []byte("data")
	for _, tc := range []struct {
		name, pattern string
		token         func([]byte, []byte) string
	}{
		{"content", `^tok:[0-9a-f]{32}$`, ContentToken},
		{"check", `^ct:[0-9a-f]{24}$`, CheckToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := tc.token(key1, data)
			if !regexp.MustCompile(tc.pattern).MatchString(value) || value != tc.token(key1, data) ||
				value == tc.token(key2, data) || value == tc.token(key1, nil) {
				t.Fatal("token format, stability or binding differs")
			}
			for _, n := range []int{0, 31, 33} {
				func() {
					defer func() {
						if recover() == nil {
							t.Fatal("invalid key length did not panic")
						}
					}()
					tc.token(make([]byte, n), data)
				}()
			}
		})
	}
}
