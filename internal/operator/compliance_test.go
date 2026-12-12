package operator

import (
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
)

func TestComplianceGraceLabelNamesEveryOperatorFacingStep(t *testing.T) {
	if compliance.MaxGraceSeconds != 86400 {
		t.Fatalf("寬限期上限變成 %d 秒；上限變了，上面那張表的『天』那一格要重新確認", compliance.MaxGraceSeconds)
	}

	tests := []struct {
		seconds int
		want    string
	}{
		{seconds: 0, want: "applies as soon as the device is noncompliant"},
		{seconds: 1, want: "applies after 1 sec of continuous noncompliance"},
		{seconds: 59, want: "applies after 59 sec of continuous noncompliance"},
		{seconds: 60, want: "applies after 1 min of continuous noncompliance"},
		{seconds: 3599, want: "applies after 3599 sec of continuous noncompliance"},
		{seconds: 3600, want: "applies after 1 hour of continuous noncompliance"},
		{seconds: 5400, want: "applies after 90 min of continuous noncompliance"},
		{seconds: 82800, want: "applies after 23 hours of continuous noncompliance"},
		{seconds: 86400, want: "applies after 1 day of continuous noncompliance"},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			got := complianceGraceLabel(tc.seconds)
			if got != tc.want {
				t.Errorf("seconds=%d：實際輸出 %q，期望輸出 %q", tc.seconds, got, tc.want)
			}
		})
	}
}
