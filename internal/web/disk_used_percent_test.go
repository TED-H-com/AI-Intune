package web

import (
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDiskUsedPercentRoundsHalfUp(t *testing.T) {
	for _, test := range []struct {
		free, total int64
		want        int
	}{
		{180250214, 196503142, 8}, // 171.9 MiB free of 187.4 MiB is 8.3% used
		{15728640, 209715200, 93}, // 92.5% used
		{1, 200, 100},             // 99.5% used
		{3, 200, 99},              // 98.5% used
		{2, 200, 99},              // 99.0% used
		{11, 200, 95},             // 94.5% used
		{12, 200, 94},             // 94.0% used
		{0, 100, 100},
		{100, 100, 0},
		{150, 100, 0},
		{-5, 100, 100},
		{5, 0, 0},
		{math.MaxInt64 / 2, math.MaxInt64, 50},
		{0, math.MaxInt64, 100},
	} {
		if got := diskUsedPercent(test.free, test.total); got != test.want {
			t.Errorf("diskUsedPercent(%d, %d) = %d, want %d", test.free, test.total, got, test.want)
		}
	}
}

// The device page and the Disk page show the same used share for the same
// measurement.
func TestDiskUsedShareMatchesOnDeviceAndDiskPages(t *testing.T) {
	for _, test := range []struct {
		name        string
		free, total int64
		device      map[string]string
		mount       map[string]string
	}{
		{"171.9 MiB free of 187.4 MiB", 180250214, 196503142,
			map[string]string{"en": `<td>\s*8% used <span class="dim small">\(171\.9 MiB free of 187\.4 MiB\)</span>`, "zh-Hant": `<td>\s*已用 8%<span class="dim small">（剩 171\.9 MiB / 共 187\.4 MiB）</span>`},
			map[string]string{"en": `<h3>/ · 8% <span class="disk-badge disk-ok">Healthy</span></h3>`, "zh-Hant": `<h3>/ · 8% <span class="disk-badge disk-ok">正常</span></h3>`}},
		{"92.5% used", 15728640, 209715200,
			map[string]string{"en": `<td>\s*93% used <span class="dim small">\(15\.0 MiB free of 200\.0 MiB\)</span>`, "zh-Hant": `<td>\s*已用 93%<span class="dim small">（剩 15\.0 MiB / 共 200\.0 MiB）</span>`},
			map[string]string{"en": `<h3>/ · 93% <span class="disk-badge disk-error">Critical</span></h3>`, "zh-Hant": `<h3>/ · 93% <span class="disk-badge disk-error">嚴重</span></h3>`}},
	} {
		s, st := newServer(t)
		id := onlineMachine(t, st, "sample-host-1")
		now := time.Now().UTC()
		c := checkin(now)
		c.DiskFreeBytes, c.DiskTotalBytes = test.free, test.total
		if err := st.RecordCheckin(id, c, now); err != nil {
			t.Fatal(err)
		}
		observation := batch(now)
		observation.Resources.DiskFreeBytes, observation.Resources.DiskTotalBytes = test.free, test.total
		if err := st.RecordObservation(id, observation, now); err != nil {
			t.Fatal(err)
		}
		used := strings.Split(test.mount["en"], " ")[2]
		for lang, want := range test.device {
			device := principalRequestInLanguage(t, s, "GET", "/machines/"+id, nil, diskWebPrincipal(true, false, ""), lang)
			if device.Code != 200 || !regexp.MustCompile(want).MatchString(device.Body.String()) {
				t.Errorf("%s in %s: device page (%d) lacks %s", test.name, lang, device.Code, want)
			}
			disk := principalRequestInLanguage(t, s, "GET", "/machines/"+id+"/disk", nil, diskWebPrincipal(true, false, ""), lang)
			body := disk.Body.String()
			if disk.Code != 200 || !strings.Contains(body, test.mount[lang]) {
				t.Errorf("%s in %s: disk page (%d) lacks %s", test.name, lang, disk.Code, test.mount[lang])
			}
			if meter := `value="` + strings.TrimSuffix(used, "%") + `">` + used + `</meter>`; !strings.Contains(body, meter) {
				t.Errorf("%s in %s: disk page lacks %s", test.name, lang, meter)
			}
		}
	}
}
