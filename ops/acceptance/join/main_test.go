package main

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func TestJoinRequiresOneEnrolledReportingMachine(t *testing.T) {
	for _, name := range []string{"online", "degraded", "ticket only", "no check-in", "not reporting", "unreachable", "duplicate", "changed ID"} {
		t.Run(name, func(t *testing.T) {
			now, reporting, status := time.Now(), true, state.Online
			list := operator.MachineListResult{Total: 1, Items: []operator.MachineSummary{{
				MachineID: "device-1", DisplayName: "Sample-Host-1", State: &status,
				Reporting: &reporting, EnrolledAt: &now, LastCheckinReceivedAt: &now,
			}}}
			switch name {
			case "degraded":
				status = state.Degraded
			case "ticket only":
				list.Items[0].EnrolledAt = nil
			case "no check-in":
				list.Items[0].LastCheckinReceivedAt = nil
			case "not reporting":
				reporting = false
			case "unreachable":
				status = state.Unreachable
			case "duplicate":
				list.Total = 2
			case "changed ID":
				list.Items[0].MachineID = "device-2"
			}
			machine, err := reportedMachine(list, "device-1")
			wantError := name == "duplicate" || name == "changed ID"
			wantReady := name == "online" || name == "degraded"
			if (err != nil) != wantError || (machine != nil) != wantReady {
				t.Fatalf("ready=%t, error=%v", machine != nil, err)
			}
		})
	}
}
