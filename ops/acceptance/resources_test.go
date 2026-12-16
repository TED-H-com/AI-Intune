package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func resourcesFrom(t *testing.T, body string) machineResources {
	t.Helper()
	var d machineResources
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

const reportedResources = `{
	"identity": {"value": {"boot_id": {"text": "6f1e0c52-6c2a-4d8e-9a43-0b3d7f1c2a11"}}},
	"resources": {"decoded": true, "value": {
		"mem_total_bytes": 17179869184, "mem_available_bytes": 6442450944,
		"load_1m": 1.25, "mem_measured": true}}
}`

func TestResourcesMatchingThisMachinePass(t *testing.T) {
	d := resourcesFrom(t, reportedResources)
	want := localFacts{memTotal: 17179869184, bootID: "6f1e0c52-6c2a-4d8e-9a43-0b3d7f1c2a11"}
	got, err := compareResources("darwin", d, want)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "load_1m=1.25") || !strings.Contains(got, "boot_id=6f1e0c52") {
		t.Fatalf("summary %q", got)
	}
}

func TestResourcesThatDoNotMatchThisMachineFail(t *testing.T) {
	want := localFacts{memTotal: 17179869184, bootID: "6f1e0c52-6c2a-4d8e-9a43-0b3d7f1c2a11"}
	cases := map[string]struct {
		body string
		want localFacts
	}{
		"other boot":         {reportedResources, localFacts{memTotal: want.memTotal, bootID: "0b5e0c52-6c2a-4d8e-9a43-0b3d7f1c2a11"}},
		"other memory total": {reportedResources, localFacts{memTotal: 8589934592, bootID: want.bootID}},
		"no load":            {strings.Replace(reportedResources, `"load_1m": 1.25`, `"load_1m": null`, 1), want},
		"no boot id":         {strings.Replace(reportedResources, want.bootID, "", 1), want},
		"memory not measured": {strings.NewReplacer(`"mem_total_bytes": 17179869184`, `"mem_total_bytes": 0`,
			`"mem_measured": true`, `"mem_measured": false`).Replace(reportedResources), want},
		"available above total": {strings.Replace(reportedResources, `"mem_available_bytes": 6442450944`, `"mem_available_bytes": 17179869185`, 1), want},
	}
	for name, tc := range cases {
		if got, err := compareResources("darwin", resourcesFrom(t, tc.body), tc.want); err == nil {
			t.Errorf("%s: passed with %q", name, got)
		}
	}
}

func TestWindowsResourcesNeedOnlyMemory(t *testing.T) {
	body := strings.NewReplacer(`"load_1m": 1.25`, `"load_1m": null`,
		"6f1e0c52-6c2a-4d8e-9a43-0b3d7f1c2a11", "").Replace(reportedResources)
	if _, err := compareResources("windows", resourcesFrom(t, body), localFacts{}); err != nil {
		t.Fatal(err)
	}
}
