package store

import (
	"context"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// A Linux Agent enrolls with its os-release PRETTY_NAME, such as
// "Ubuntu 24.04.5 LTS", not the word "linux". Host profile delivery, disk
// setup and Hub sign-in must treat it as Linux; macOS, Windows and an empty
// name stay out.
func TestLinuxFeaturesAcceptTheOSNameALinuxAgentReports(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	s.nowFn = func() time.Time { return now }
	machines := map[string]string{
		"ubuntu":  "Ubuntu 24.04.5 LTS",
		"rocky":   "Rocky Linux 9.4 (Blue Onyx)",
		"plain":   "linux",
		"mac":     "macOS 15.1",
		"windows": "Microsoft Windows 11 Pro",
		"unknown": "",
	}
	linux := map[string]bool{"ubuntu": true, "rocky": true, "plain": true}
	for id, osName := range machines {
		if err := s.UpsertMachine(Machine{MachineID: id, DisplayName: id, OS: osName, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for id := range machines {
		got, err := s.LinuxMachine(id)
		if err != nil || got != linux[id] {
			t.Errorf("LinuxMachine(%s %q) = %v, %v; want %v", id, machines[id], got, err, linux[id])
		}
	}

	if err := s.SaveHostProfile(model.HostProfile{}, AuditEntry{At: now}); err != nil {
		t.Fatal(err)
	}
	fleet, err := s.FleetHostProfile(now)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, h := range fleet.Hosts {
		listed[h.MachineID] = true
	}
	for id := range machines {
		if listed[id] != linux[id] {
			t.Errorf("fleet host profile lists %s %q: %v; want %v", id, machines[id], listed[id], linux[id])
		}
		rows, err := s.MachineDataHoldings(id)
		if err != nil {
			t.Fatal(err)
		}
		want := int64(0)
		if linux[id] {
			want = 1
		}
		if h := holdingFor(t, rows, "fleet_host_profile"); h.Rows != want {
			t.Errorf("%s %q holds %d host profile rows; want %d", id, machines[id], h.Rows, want)
		}
	}

	for _, id := range []string{"ubuntu", "mac"} {
		d := model.BlockDevice{Type: "disk", Path: "/dev/nvme1n1", KName: "nvme1n1", Model: "Example", Serial: "example-" + id, SizeBytes: 2 << 30}
		if err := s.RecordObservation(id, model.ObservationBatch{MeasuredAt: now, BlockDevices: []model.BlockDevice{d}}, now); err != nil {
			t.Fatal(err)
		}
		j := model.DiskJob{Device: d.Path, Model: d.Model, Serial: d.Serial, SizeBytes: d.SizeBytes, MountPoint: "/data", FSType: "ext4", Label: "data", Owner: "agent"}
		_, err := s.ApproveDiskSetup(id, j, AuditEntry{At: now})
		if (err == nil) != linux[id] {
			t.Errorf("disk setup on %s %q: %v; want allowed=%v", id, machines[id], err, linux[id])
		}
	}

	for _, id := range []string{"ubuntu", "windows"} {
		_, err := s.StartSignin(context.Background(), id, "agy", 2, AuditEntry{})
		if (err == nil) != linux[id] {
			t.Errorf("sign-in on %s %q: %v; want allowed=%v", id, machines[id], err, linux[id])
		}
	}
}
