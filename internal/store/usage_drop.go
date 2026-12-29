package store

import (
	"database/sql"
	"time"
)

func dropUnusedUsageTables(db *sql.DB) error {
	// Open sets _txlock=immediate so no writer can race the empty checks.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	at := time.Now().UTC().Format(time.RFC3339)
	// Visit children first. A retained child protects its parent from DROP
	// even if the parent's own rows are missing.
	parents := make(map[string]bool)
	for _, table := range []struct{ name, parent string }{
		{"usage_daily", "usage_files"},
		{"usage_window", "usage_files"},
		{"usage_upload_receipts", "usage_files"},
		{"usage_recommendation_cycles", "usage_recommendations"},
		{"usage_files", ""},
		{"usage_accounts", ""},
		{"usage_sessions", ""},
		{"usage_jobs", ""},
		{"usage_recommendations", ""},
	} {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)`, table.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			continue
		}
		var populated bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM ` + table.name + `)`).Scan(&populated); err != nil {
			return err
		}
		if !populated && !parents[table.name] {
			if _, err := tx.Exec(`DROP TABLE ` + table.name); err != nil {
				return err
			}
			continue
		}
		if table.parent != "" {
			parents[table.parent] = true
		}
		if _, err := tx.Exec(`INSERT INTO hub_events(at,kind,detail)
			SELECT ?, 'usage_table_kept', ?
			WHERE NOT EXISTS (SELECT 1 FROM hub_events WHERE kind='usage_table_kept' AND detail=?)`,
			at, table.name, table.name); err != nil {
			return err
		}
	}
	return tx.Commit()
}
