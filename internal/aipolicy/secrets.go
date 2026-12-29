package aipolicy

import "regexp"

const RulesetVersion = "ai-file-rules/1"

type SecretResult struct {
	Categories []string `json:"categories"`
	Count      int      `json:"count"`
}

var secretRules = []struct {
	category string
	pattern  *regexp.Regexp
}{
	{"private_key", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{"token_prefix", regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_-]{20,}|sk-proj-[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9]{32,}|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|xox[abposr]-[A-Za-z0-9-]{10,}|glpat-[A-Za-z0-9_-]{20,}|AIza[0-9A-Za-z_-]{35})`)},
	{"bearer", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{20,}`)},
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"aws_key", regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`)},
}

// ScanSecrets returns only the categories and summed match count.
func ScanSecrets(b []byte) SecretResult {
	result := SecretResult{Categories: []string{}}
	for _, rule := range secretRules {
		if n := len(rule.pattern.FindAllIndex(b, -1)); n != 0 {
			result.Categories = append(result.Categories, rule.category)
			result.Count += n
		}
	}
	return result
}
