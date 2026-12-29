package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/restoredrill"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func drillStampPath(dbPath string) string {
	if value := os.Getenv("CLAWCTL_RESTORE_DRILL_STAMP"); value != "" {
		return value
	}
	return filepath.Join(filepath.Dir(dbPath), "restore-drill.stamp")
}

func readDrillStamp(path string) (time.Time, bool) { return restoredrill.ReadStamp(path) }

// hubRestoreDrillRunner is the restore drill of the Hub that serves dbPath: the
// backups directory next to the database and the drill stamp. The daily report
// read from a stopped Hub's database uses the same one.
func hubRestoreDrillRunner(dbPath string, st *store.Store) restoredrill.Runner {
	return restoredrill.Runner{
		BackupsDir: filepath.Join(filepath.Dir(dbPath), "backups"),
		StampPath:  drillStampPath(dbPath),
		Live:       st,
	}
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
