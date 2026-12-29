package operator

import "testing"

// 這四支文案函式都是只讀輸入欄位的純函式；下表是手寫、刻意挑過的分支交叉組合。
// 專案沒有「所有合法計數組合」的宣告清單，新增分支時請自己回來加一列，不要為了守衛去 production 加清單。

func TestTheToolHeadlineSaysTheseExactWords(t *testing.T) {
	tests := []struct {
		name string
		tool SoftwareTool
		want string
	}{
		{
			name: "有裝且版號一致也沒人沉默",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 4, AbsentOn: 0, UnreportedOn: 0, Spread: 1, Newest: "2026.7.1"},
			want: "openclaw: installed on 4 of 4 devices, all on 2026.7.1.",
		},
		// 版號散開時必須明講幾種版號不一致，不能改口說「都是」最新版。
		{
			name: "有裝但版號散開",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 5, Spread: 3, Newest: "2026.7.1"},
			want: "openclaw: installed on 5 of 5 devices, on 3 different versions.",
		},
		// 沉默在 InstalledOn > 0 的那一行也不可以被吞掉；對照 production :601-604 的 ⚠⚠ 註解與只走 InstalledOn == 0 的既有測試。
		{
			name: "有裝且版號一致但有人沉默",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 3, AbsentOn: 0, UnreportedOn: 2, Spread: 1, Newest: "2026.7.1"},
			want: "openclaw: installed on 3 of 5 devices, all on 2026.7.1; 2 devices never reported it.",
		},
		{
			name: "有裝且版號散開又有人沉默",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 4, AbsentOn: 1, UnreportedOn: 2, Spread: 2, Newest: "2026.7.1"},
			want: "openclaw: installed on 4 of 7 devices, on 2 different versions; 2 devices never reported it.",
		},
		{
			name: "有裝但沒有可比較的最新版",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 2, AbsentOn: 1, UnreportedOn: 0, Spread: 1, Newest: ""},
			want: "openclaw: installed on 2 of 3 devices.",
		},
		// AbsentOn 在 InstalledOn > 0 的句子裡只進分母，不會被單獨講出來。
		{
			name: "有裝也有人沒裝",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 3, AbsentOn: 2, UnreportedOn: 0, Spread: 1, Newest: "2026.7.1"},
			want: "openclaw: installed on 3 of 5 devices, all on 2026.7.1.",
		},
		{
			name: "版號散開但比不出最新版",
			tool: SoftwareTool{Name: "openclaw", InstalledOn: 3, Spread: 2, Newest: ""},
			want: "openclaw: installed on 3 of 3 devices, on 2 different versions.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SoftwareToolHeadline(tt.tool)
			if got != tt.want {
				t.Errorf("輸入 InstalledOn=%d、AbsentOn=%d、UnreportedOn=%d、Spread=%d、Newest=%q，拿到 %q，期望 %q", tt.tool.InstalledOn, tt.tool.AbsentOn, tt.tool.UnreportedOn, tt.tool.Spread, tt.tool.Newest, got, tt.want)
			}
		})
	}
}

func TestTheToolNextStepSaysTheseExactWords(t *testing.T) {
	tests := []struct {
		name string
		tool SoftwareTool
		want string
	}{
		{
			name: "版號散開且有最新版",
			tool: SoftwareTool{Spread: 2, Newest: "2026.7.1"},
			want: "To align them, upgrade the devices that are behind to 2026.7.1.",
		},
		// 這是目前的行為：比不出最新版時，版號不一致在下一步裡不見了，只留下沉默那句。
		{
			name: "版號散開但沒有最新版且有人沉默",
			tool: SoftwareTool{Spread: 2, Newest: "", UnreportedOn: 1},
			want: "For the devices that never reported it, first check whether their agent is reporting.",
		},
		// 這是目前的行為：比不出最新版又沒人沉默時，drift 完全沒有下一步。
		{
			name: "版號散開但沒有最新版也沒人沉默",
			tool: SoftwareTool{Spread: 2, Newest: "", UnreportedOn: 0},
			want: "",
		},
		{
			name: "版號沒有散開但有人沉默",
			tool: SoftwareTool{Spread: 1, UnreportedOn: 2},
			want: "For the devices that never reported it, first check whether their agent is reporting.",
		},
		{
			name: "沒事可做",
			tool: SoftwareTool{},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := softwareToolNextStep(tt.tool)
			if got != tt.want {
				t.Errorf("輸入 Spread=%d、UnreportedOn=%d，拿到 %q，期望 %q", tt.tool.Spread, tt.tool.UnreportedOn, got, tt.want)
			}
		})
	}
}

func TestTheSoftwareReportHeadlineSaysTheseExactWords(t *testing.T) {
	one := SoftwareTool{InstalledOn: 2, Spread: 1}
	many := SoftwareTool{InstalledOn: 2, Spread: 2}
	unknown := SoftwareTool{InstalledOn: 1, AbsentOn: 1, Spread: 0}
	absent := SoftwareTool{AbsentOn: 2, Spread: 0}
	tests := []struct {
		name   string
		report SoftwareReport
		want   string
	}{
		{"名冊沒有機器", SoftwareReport{Machines: 0}, "No devices on the roster, so there is nothing to inventory."},
		{"沒有任何工具", SoftwareReport{Machines: 5, Tools: []SoftwareTool{}}, "5 devices counted; none has reported any tools yet."},
		{"consistent", SoftwareReport{Machines: 2, Reporting: 2, Tools: []SoftwareTool{one, one}},
			"2 devices counted, tools reported from 2 devices; 2 tools, each on one version across the fleet."},
		{"drifted", SoftwareReport{Machines: 2, Reporting: 2, Drifted: 1, Tools: []SoftwareTool{one, many}},
			"2 devices counted, tools reported from 2 devices; 2 tools, 1 of them on more than one version across the fleet."},
		{"none", SoftwareReport{Machines: 2, Reporting: 2, Tools: []SoftwareTool{absent, unknown}},
			"2 devices counted, tools reported from 2 devices; 2 tools, none with a reported version."},
		{"consistent and missing", SoftwareReport{Machines: 2, Reporting: 2, Tools: []SoftwareTool{one, one, one, one, unknown, absent}},
			"2 devices counted, tools reported from 2 devices; 6 tools, 4 on one version across the fleet, 2 with no reported version."},
		{"drifted and missing", SoftwareReport{Machines: 2, Reporting: 2, Drifted: 2, Tools: []SoftwareTool{many, many, one, one, absent, unknown}},
			"2 devices counted, tools reported from 2 devices; 6 tools, 2 of them on more than one version across the fleet, 2 with no reported version."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SoftwareReportHeadline(tt.report)
			if got != tt.want {
				t.Errorf("輸入 Machines=%d、Tools=%d，拿到 %q，期望 %q", tt.report.Machines, len(tt.report.Tools), got, tt.want)
			}
		})
	}
}

// 另外三臂與它們的優先順序已由 TestTheNextStepAsksWhichFileBeforeItAsksWhoIsBehind 釘住，這裡只補沒人走過的那一臂。
func TestTheSoftwareReportNextStepStaysSilentWhenThereIsNothingToDo(t *testing.T) {
	got := softwareReportNextStep(SoftwareReport{Machines: 4, Reporting: 4})
	if got != "" {
		t.Errorf("拿到 %q，期望空字串", got)
	}
}
