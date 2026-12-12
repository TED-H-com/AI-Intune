package operator

import "testing"

// 這四支文案函式都是只讀輸入欄位的純函式；下表是手寫、刻意挑過的分支交叉組合。
// 專案沒有「所有合法計數組合」的宣告清單，新增分支時請自己回來加一列，不要為守衛去 production 加清單。

func TestTheResourceHeadlineSaysTheseExactWords(t *testing.T) {
	tests := []struct {
		name     string
		resource InstallResource
		want     string
	}{
		{
			name:     "完全沒指派",
			resource: InstallResource{Name: "openclaw", AssignedOn: 0, UnassignedOn: 3},
			want:     "openclaw: never assigned on 3 devices.",
		},
		{
			name:     "全部對上",
			resource: InstallResource{Name: "openclaw", AssignedOn: 4, MatchingOn: 4, DifferingOn: 0},
			want:     "openclaw: assigned on 4 of 4 devices, assigned and seen match on all of them.",
		},
		// 沉默不是一個對得上。
		{
			name:     "全部沉默",
			resource: InstallResource{Name: "openclaw", AssignedOn: 5, MatchingOn: 0, DifferingOn: 0},
			want:     "openclaw: assigned on 5 of 5 devices; 5 cannot be matched.",
		},
		// 沉默不是一個對得上。
		{
			name:     "部分沉默",
			resource: InstallResource{Name: "openclaw", AssignedOn: 5, MatchingOn: 1, DifferingOn: 0},
			want:     "openclaw: assigned on 5 of 5 devices; 4 cannot be matched.",
		},
		{
			name:     "有不一樣",
			resource: InstallResource{Name: "openclaw", AssignedOn: 4, UnassignedOn: 1, MatchingOn: 1, DifferingOn: 2},
			want:     "openclaw: assigned on 4 of 5 devices, assigned and seen differ on 2; 1 cannot be matched; 1 never assigned.",
		},
		{
			name:     "全對上但量錯檔案",
			resource: InstallResource{Name: "openclaw", AssignedOn: 4, MatchingOn: 4, MisattributedOn: 2},
			want:     "openclaw: assigned on 4 of 4 devices, assigned and seen match on all of them; on 2, the seen version comes from a copy that is not running.",
		},
		{
			name:     "四種都有",
			resource: InstallResource{Name: "openclaw", AssignedOn: 6, UnassignedOn: 2, MatchingOn: 1, DifferingOn: 2, MisattributedOn: 1},
			want:     "openclaw: assigned on 6 of 8 devices, assigned and seen differ on 2; on 1, the seen version comes from a copy that is not running; 3 cannot be matched; 2 never assigned.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := InstallResourceHeadline(tt.resource)
			if got != tt.want {
				t.Errorf("輸入 AssignedOn=%d、UnassignedOn=%d、MatchingOn=%d、DifferingOn=%d、MisattributedOn=%d，拿到 %q，期望 %q", tt.resource.AssignedOn, tt.resource.UnassignedOn, tt.resource.MatchingOn, tt.resource.DifferingOn, tt.resource.MisattributedOn, got, tt.want)
			}
		})
	}
}

func TestTheResourceNextStepSaysTheseExactWords(t *testing.T) {
	tests := []struct {
		name     string
		resource InstallResource
		want     string
	}{
		{"量錯檔案排在最前面", InstallResource{MisattributedOn: 1, DifferingOn: 2, UnassignedOn: 3}, "Start with the devices whose seen version comes from a copy that is not running, then decide which side is right."},
		{"有不一樣也有未指派", InstallResource{DifferingOn: 2, UnassignedOn: 3}, "Start with the devices where assigned and seen differ, and decide which side is right."},
		{"只有未指派", InstallResource{UnassignedOn: 3}, "Assign it once to the devices that have never had it, if they should install it."},
		{"沒事可做", InstallResource{}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := installResourceNextStep(tt.resource)
			if got != tt.want {
				t.Errorf("輸入 MisattributedOn=%d、DifferingOn=%d、UnassignedOn=%d，拿到 %q，期望 %q", tt.resource.MisattributedOn, tt.resource.DifferingOn, tt.resource.UnassignedOn, got, tt.want)
			}
		})
	}
}

func TestTheInstallReportHeadlineSaysTheseExactWords(t *testing.T) {
	// 這裡只有資源個數會進到句子裡。
	tests := []struct {
		name   string
		report InstallReport
		want   string
	}{
		{"名冊沒有機器", InstallReport{Machines: 0}, "No devices on the roster, so there is nothing to compare."},
		{"沒有任何資源", InstallReport{Machines: 5, Resources: []InstallResource{}}, "5 devices counted; none has been assigned anything yet."},
		{"一個資源且有人未指派", InstallReport{Machines: 5, Resources: []InstallResource{{}}, Assigned: 4}, "5 devices and 1 resource: 4 devices assigned; no assignment on 1 device."},
		{"兩個資源且有不一樣和量錯檔案", InstallReport{Machines: 5, Resources: []InstallResource{{}, {}}, Assigned: 5, Differing: 1, Misattributed: 2}, "5 devices and 2 resources: 5 devices assigned, assigned and seen differ on 1 resource; in 2 cells, the seen version was measured on a copy that is not running."},
		{"全部乾淨", InstallReport{Machines: 3, Resources: []InstallResource{{}}, Assigned: 3}, "3 devices and 1 resource: 3 devices assigned."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := InstallReportHeadline(tt.report)
			if got != tt.want {
				t.Errorf("輸入 Machines=%d、Resources=%d、Assigned=%d、Differing=%d、Misattributed=%d，拿到 %q，期望 %q", tt.report.Machines, len(tt.report.Resources), tt.report.Assigned, tt.report.Differing, tt.report.Misattributed, got, tt.want)
			}
		})
	}
}

func TestTheInstallReportNextStepSaysTheseExactWords(t *testing.T) {
	tests := []struct {
		name   string
		report InstallReport
		want   string
	}{
		{"量錯檔案排在最前面", InstallReport{Machines: 5, Assigned: 3, Differing: 1, Misattributed: 2}, "Start with the cells whose seen version comes from a copy that is not running, then look at the resources that do not match."},
		{"有不一樣也有未指派", InstallReport{Machines: 5, Assigned: 3, Differing: 1}, "Start with the resources where assigned and seen differ."},
		{"只有未指派", InstallReport{Machines: 5, Assigned: 3}, "Assign resources to the devices that have none, if they should install something."},
		{"沒事可做", InstallReport{Machines: 5, Assigned: 5}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := installReportNextStep(tt.report)
			if got != tt.want {
				t.Errorf("輸入 Machines=%d、Assigned=%d、Differing=%d、Misattributed=%d，拿到 %q，期望 %q", tt.report.Machines, tt.report.Assigned, tt.report.Differing, tt.report.Misattributed, got, tt.want)
			}
		})
	}
}
