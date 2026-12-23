package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// artifactSizeCeilings are the two size CHECKs that carry MaxArtifactFetchBytes.
// SQLite cannot change a CHECK in place: a table created under a lower ceiling
// is rebuilt from its own stored definition with only that number replaced, so
// its columns keep the order they have in that database. The migration
// restores the table's indexes and triggers and refuses outside references.
var artifactSizeCeilings = []struct {
	table string
	check *regexp.Regexp
}{
	{"artifact_fetch_operations", regexp.MustCompile(`\bmax_bytes\s*<=\s*([0-9]+)\s*\)`)},
	{"object_blobs", regexp.MustCompile(`\bsize_bytes\s*<=\s*([0-9]+)\s*\)`)},
}

// migrateArtifactSizeCeiling raises both ceilings to MaxArtifactFetchBytes in
// one transaction. A table that is absent is left to the schema. A definition
// it cannot read, or a ceiling above this Hub's own, is an error: the Hub does
// not open a ledger whose limit it cannot state.
func migrateArtifactSizeCeiling(db *sql.DB) error {
	const tables = "artifact_fetch_operations and object_blobs"
	tx, err := db.Begin()
	if err != nil {
		return artifactCeilingFailure(tables, err)
	}
	defer tx.Rollback()

	// Check both tables before dropping either one. DROP TABLE can cascade
	// deletes into a child table even when the parent is immediately replaced.
	type rebuild struct{ table, definition string }
	var pending []rebuild
	want := strconv.FormatInt(MaxArtifactFetchBytes, 10)
	for _, ceiling := range artifactSizeCeilings {
		var definition string
		err := tx.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='table' AND name=?`, ceiling.table).Scan(&definition)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return artifactCeilingFailure(ceiling.table, err)
		}
		found := ceiling.check.FindAllStringSubmatchIndex(definition, -1)
		open := strings.Index(definition, "(")
		if len(found) != 1 || open < 0 {
			return fmt.Errorf("%s: the size limit in the stored table definition is not a plain number; the database was not changed. Restore the table definition this Hub version ships, then start the Hub.", ceiling.table)
		}
		from, to := found[0][2], found[0][3]
		limit := definition[from:to]
		current, err := strconv.ParseInt(limit, 10, 64)
		if err != nil || current > MaxArtifactFetchBytes {
			return fmt.Errorf("%s: the stored size limit %s is above this Hub's %d; the database was not changed. Start the Hub version that wrote it.", ceiling.table, limit, MaxArtifactFetchBytes)
		}
		if current == MaxArtifactFetchBytes {
			continue
		}
		reference, err := artifactCeilingReference(tx, ceiling.table)
		if err != nil {
			return artifactCeilingFailure(ceiling.table, err)
		}
		if reference != "" {
			return fmt.Errorf("%s is referenced by %s; the database was not changed. Remove it, start the Hub, then create it again.", ceiling.table, reference)
		}
		pending = append(pending, rebuild{ceiling.table, definition[open:from] + want + definition[to:]})
	}
	for _, r := range pending {
		if err := rebuildArtifactCeiling(tx, r.table, r.definition); err != nil {
			return artifactCeilingFailure(r.table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return artifactCeilingFailure(tables, err)
	}
	return nil
}

func artifactCeilingFailure(table string, err error) error {
	return fmt.Errorf("%s: %w; the database was not changed. Check database access and integrity, then start the Hub.", table, err)
}

func artifactCeilingReference(tx *sql.Tx, table string) (string, error) {
	rows, err := tx.Query(`SELECT type, name, sql FROM sqlite_schema AS s
		WHERE (type='table' AND name<>?1 AND EXISTS (
			SELECT 1 FROM pragma_foreign_key_list(s.name) WHERE "table"=?1 COLLATE NOCASE))
		OR type='view' OR (type='trigger' AND tbl_name<>?1)
		ORDER BY name, type`, table)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	word := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(table) + `\b`)
	for rows.Next() {
		var kind, name, definition string
		if err := rows.Scan(&kind, &name, &definition); err != nil {
			return "", err
		}
		if kind == "table" {
			return "foreign key of table " + name, nil
		}
		if word.MatchString(definition) {
			return kind + " " + name, nil
		}
	}
	return "", rows.Err()
}

func rebuildArtifactCeiling(tx *sql.Tx, table, definition string) error {
	var before, after int64
	count := "SELECT count(*) FROM " + table
	if err := tx.QueryRow(count).Scan(&before); err != nil {
		return err
	}
	// Copy rowid explicitly so gaps survive. Use the stored column order
	// because ALTER TABLE can put source_kind and source_plan at the end.
	var columns string
	if err := tx.QueryRow(`SELECT group_concat(printf('"%w"', name), ', ' ORDER BY cid)
		FROM pragma_table_info(?)`, table).Scan(&columns); err != nil {
		return err
	}
	columns = "rowid, " + columns
	rebuilt := table + "_ceiling_migration"
	statements := []string{
		"CREATE TABLE " + rebuilt + " " + definition,
		"INSERT INTO " + rebuilt + " (" + columns + ") SELECT " + columns + " FROM " + table,
		"DROP TABLE " + table,
		"ALTER TABLE " + rebuilt + " RENAME TO " + table,
	}
	rows, err := tx.Query(`SELECT sql FROM sqlite_schema
		WHERE tbl_name = ? AND type IN ('index','trigger') AND sql IS NOT NULL
		ORDER BY type, name`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			return err
		}
		statements = append(statements, statement)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	if err := tx.QueryRow(count).Scan(&after); err != nil {
		return err
	}
	if after != before {
		return fmt.Errorf("row count is %d, expected %d", after, before)
	}
	var violation bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_foreign_key_check(?))`, table).Scan(&violation); err != nil {
		return err
	}
	if violation {
		return errors.New("foreign key check failed")
	}
	return nil
}
