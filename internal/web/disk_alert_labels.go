package web

import (
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"strings"
)

// diskAlertTableView is the disk alert table of the fleet alert page and the
// machine disk page, in the locale its including page renders.
type diskAlertTableView struct {
	Locale   navigationLocaleView
	Items    []diskAlertRow
	CanAdmin bool
}
type diskAlertRow struct {
	store.DiskAlert
	Label displayText
}

func diskAlertTable(locale navigationLocaleView, items []store.DiskAlert, admin bool, labels ...map[string][]store.DiskMountUsage) diskAlertTableView {
	out := diskAlertTableView{Locale: locale, CanAdmin: admin}
	for _, a := range items {
		out.Items = append(out.Items, diskAlertRow{DiskAlert: a, Label: diskAlertConditionLabel(a.ConditionKey, func() []store.DiskMountUsage {
			if len(labels) > 0 {
				return labels[0][a.MachineID]
			}
			return nil
		}())})
	}
	return out
}

// diskAlertConditionLabel names an alert's condition key. Mount digests become
// the mount path when the device still reports it.
func diskAlertConditionLabel(key string, mounts []store.DiskMountUsage) displayText {
	if strings.HasPrefix(key, "growth:") {
		for _, m := range mounts {
			if scriptcatalog.Digest([]byte(m.Mount)) == strings.TrimPrefix(key, "growth:") {
				g := m.Growth
				switch {
				case g == nil || !g.Known:
					return localized("disk.alert.growth_unknown", m.Mount)
				case g.TimeToFullHours != nil:
					return localized("disk.alert.growth_to_full", m.Mount, g.GBPerHour, g.WindowMinutes, g.CoverageMinutes, g.Samples, *g.TimeToFullHours)
				default:
					return localized("disk.alert.growth_known", m.Mount, g.GBPerHour, g.WindowMinutes, g.CoverageMinutes, g.Samples)
				}
			}
		}
		return localized("disk.alert.growth_unmatched")
	}
	if strings.HasPrefix(key, "mount:") {
		var mount any = localized("disk.alert.mount_unnamed")
		digest := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(key, "mount:"), ":critical"), ":warn")
		for _, m := range append([]store.DiskMountUsage{{Mount: "/"}}, mounts...) {
			if scriptcatalog.Digest([]byte(m.Mount)) == digest {
				mount = m.Mount
				break
			}
		}
		if strings.HasSuffix(key, ":critical") {
			return localized("disk.alert.mount_critical", mount)
		}
		return localized("disk.alert.mount_warning", mount)
	}
	switch {
	case strings.HasPrefix(key, "dual-owner:"):
		return localized("disk.alert.dual_owner", diskAlertScope(key))
	case strings.HasPrefix(key, "summary-stale:"):
		return localized("disk.alert.summary_stale", diskAlertScope(key))
	case strings.HasPrefix(key, "consecutive-lock-skips:"):
		return localized("disk.alert.lock_skips", diskAlertScope(key))
	case key == "approvals-pending":
		return localized("disk.alert.approvals_pending")
	case key == "truncated-scan" || key == "truncated-safe-scan":
		return localized("disk.alert.scan_truncated")
	case strings.HasPrefix(key, "delivery-failed:"):
		return localized("disk.alert.delivery_delayed")
	default:
		return localized("disk.alert.other")
	}
}
func diskAlertScope(key string) displayText {
	if strings.HasSuffix(key, ":root") {
		return localized("disk.scope.root")
	}
	return localized("disk.scope.user")
}
