package web

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/restoredrill"
)

// A Hub with no restore drill on record tells an administrator on the
// dashboard what to do first, the step the daily report gives: a backup while
// the Hub has none, then the drill on Maintenance. An operator who can only
// view sees the state alone.
func TestDashboardGivesTheFirstRestoreDrillStep(t *testing.T) {
	s, st := newServer(t)
	stamp := filepath.Join(t.TempDir(), "restore-drill.stamp")
	directory := filepath.Join(t.TempDir(), "backups")
	service := operator.New(st)
	service.ConfigureRestoreDrill(restoredrill.Runner{BackupsDir: directory, StampPath: stamp, Live: st})
	s.SetOperatorService(service)
	s.SetDrillStampReader(func() (time.Time, bool) { return restoredrill.ReadStamp(stamp) })
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	admin := operatorauth.CapabilityNames{View: names.View, Operate: names.Operate, Admin: names.Admin}
	viewer := operatorauth.CapabilityNames{View: names.View}
	const (
		none        = "<b>No restore drill on record.</b>"
		backupFirst = "Put a clawctl-*.sqlite backup in the backups directory next to the Hub database, then run the drill."
		run         = "Run the drill."
		link        = `<a href="/tenant/maintenance">Open Maintenance</a>`
	)
	if body := renderWithCapabilities(t, s, "/", admin); !strings.Contains(body, none+" "+backupFirst+" "+link) {
		t.Errorf("administrator without a backup does not get the backup step:\n%s", tail(body, 1200))
	}
	if body := renderWithCapabilities(t, s, "/", viewer); !strings.Contains(body, none) ||
		strings.Contains(body, backupFirst) || strings.Contains(body, run) || strings.Contains(body, link) {
		t.Errorf("view-only operator: state %v, backup step %v, drill step %v, link %v", strings.Contains(body, none),
			strings.Contains(body, backupFirst), strings.Contains(body, run), strings.Contains(body, link))
	}
	maintenanceRestoreDrillBackup(t, directory)
	if body := renderWithCapabilities(t, s, "/", admin); !strings.Contains(body, none+" "+run+" "+link) ||
		strings.Contains(body, backupFirst) {
		t.Errorf("administrator with a backup does not get the drill step:\n%s", tail(body, 1200))
	}
}
