package store

import (
	"errors"
	"testing"
)

func TestDiskWritesDisabledCode(t *testing.T) {
	s, req, _ := safeDiskFixture(t)
	s.ConfigureDiskOpsV2Writes(false)
	check := func(name string, err error) {
		t.Helper()
		var refusal *OperatorRequestError
		if !errors.As(err, &refusal) || refusal.Code != "DISK_WRITES_DISABLED" || refusal.Detail != "Disk changes are off on this Hub." {
			t.Errorf("%s: want disk writes refusal, got %v", name, err)
		}
	}
	check("approval", s.diskWriteScope(diskAdmin()))
	_, err := s.DiskOwnershipManage(DiskOwnershipRequest{MachineID: req.Targets[0], Scope: "user", ExpectedRevision: 1, Action: "handoff", Reason: "review"}, false, "", diskAdmin())
	check("handoff", err)
	preview, err := s.ScriptRun(req, false, "", diskAdmin())
	if err != nil {
		t.Fatal(err)
	}
	req.PreviewDigest = preview.PreviewDigest
	_, err = s.ScriptRun(req, true, "disabled", diskAdmin())
	check("cleanup", err)
}
