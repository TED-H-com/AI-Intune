package textguard

import "testing"

func TestHasChinese(t *testing.T) {
	for value, want := range map[string]bool{
		"Disk 95% used, only 1.2 GB left":   false,
		"canary 12345678 finished — locked": false,
		"Unreachable for 3.5h (last 14:02)": false,
		"找不到這台機器":                           true,
		"loop_stall=%s；interval=%s":         true,
		"Hub process（unix）":                 true,
	} {
		if got := HasChinese(value); got != want {
			t.Errorf("HasChinese(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestPackageIsEnglish(t *testing.T) { Check(t) }
