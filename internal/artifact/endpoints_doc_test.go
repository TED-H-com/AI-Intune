package artifact

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var networkDocRow = regexp.MustCompile("^\\| `([a-z0-9-]+)` \\| `([a-z0-9.-]+)` \\|")

// TestNetworkRequirementsDocListsEveryFetchHost keeps the firewall table in
// docs/NETWORK-REQUIREMENTS.md equal to FetchEndpoints: a host the Hub can
// reach but the page leaves out gets blocked by a firewall built from it, and
// a row the Hub no longer needs opens a hole for nothing.
func TestNetworkRequirementsDocListsEveryFetchHost(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "NETWORK-REQUIREMENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := markdownSection(string(raw), "## Hub package fetches")
	if section == "" {
		t.Fatal(`docs/NETWORK-REQUIREMENTS.md has no "## Hub package fetches" section`)
	}
	documented := map[string]bool{}
	for _, line := range strings.Split(section, "\n") {
		if m := networkDocRow.FindStringSubmatch(line); m != nil {
			key := m[1] + " " + m[2]
			if documented[key] {
				t.Errorf("the page lists %s twice", key)
			}
			documented[key] = true
		}
	}
	code := map[string]bool{}
	for _, e := range FetchEndpoints() {
		code[e.PackageID+" "+e.Host] = true
	}
	var missing, extra []string
	for key := range code {
		if !documented[key] {
			missing = append(missing, key)
		}
	}
	for key := range documented {
		if !code[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("hosts the Hub fetches from that the page leaves out: %v", missing)
	}
	if len(extra) > 0 {
		t.Errorf("rows on the page that no fetch reaches: %v", extra)
	}
}

// markdownSection returns the text under heading up to the next heading of
// the same level, or "" when the heading is absent.
func markdownSection(doc, heading string) string {
	start := strings.Index(doc, "\n"+heading+"\n")
	if start < 0 {
		return ""
	}
	rest := doc[start+len(heading)+2:]
	if end := strings.Index(rest, "\n## "); end >= 0 {
		rest = rest[:end]
	}
	return rest
}
