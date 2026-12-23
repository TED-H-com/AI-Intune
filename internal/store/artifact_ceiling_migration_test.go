package store

import (
	"database/sql"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const artifactCeilingBeforeMigration = "1073741824"

// legacyArtifactCeilings puts both tables back the way an existing database
// has them: created under the lower ceiling, with their indexes. With
// addedColumns, artifact_fetch_operations is the table of a database older
// than source_kind and source_plan, which got them from ALTER TABLE ADD COLUMN
// as its last two columns.
func legacyArtifactCeilings(t *testing.T, s *Store, addedColumns bool) {
	t.Helper()
	db := s.db
	want := strconv.FormatInt(MaxArtifactFetchBytes, 10)
	for _, ceiling := range artifactSizeCeilings {
		var definition string
		if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='table' AND name=?`, ceiling.table).Scan(&definition); err != nil {
			t.Fatal(err)
		}
		if strings.Count(definition, want) != 1 {
			t.Fatalf("%s definition names the ceiling %d times", ceiling.table, strings.Count(definition, want))
		}
		legacy := "CREATE TABLE legacy_ceiling " + strings.Replace(definition, want, artifactCeilingBeforeMigration, 1)[strings.Index(definition, "("):]
		statements := []string{legacy}
		columns := "*"
		if addedColumns && ceiling.table == "artifact_fetch_operations" {
			added := []string{"source_kind", "source_plan"}
			for _, line := range []string{
				"  source_kind      TEXT NOT NULL DEFAULT '',\n",
				"  source_plan      TEXT NOT NULL DEFAULT '',\n",
				"  CHECK (length(CAST(source_kind AS BLOB)) <= 64),\n",
				"  CHECK (length(CAST(source_plan AS BLOB)) <= 8192),\n",
			} {
				if strings.Count(legacy, line) != 1 {
					t.Fatalf("%q is in the %s definition %d times", line, ceiling.table, strings.Count(legacy, line))
				}
				legacy = strings.Replace(legacy, line, "", 1)
			}
			rows, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, ceiling.table)
			if err != nil {
				t.Fatal(err)
			}
			var ordered []string
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					t.Fatal(err)
				}
				if name != added[0] && name != added[1] {
					ordered = append(ordered, name)
				}
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			columns = strings.Join(append(ordered, added...), ",")
			statements = []string{legacy,
				"ALTER TABLE legacy_ceiling ADD COLUMN source_kind TEXT NOT NULL DEFAULT '' CHECK (length(CAST(source_kind AS BLOB)) <= 64)",
				"ALTER TABLE legacy_ceiling ADD COLUMN source_plan TEXT NOT NULL DEFAULT '' CHECK (length(CAST(source_plan AS BLOB)) <= 8192)"}
		}
		statements = append(statements,
			"INSERT INTO legacy_ceiling SELECT "+columns+" FROM "+ceiling.table,
			"DROP TABLE "+ceiling.table,
			"ALTER TABLE legacy_ceiling RENAME TO "+ceiling.table)
		for _, statement := range statements {
			if _, err := db.Exec(statement); err != nil {
				t.Fatalf("%s: %v\n%s", ceiling.table, err, statement)
			}
		}
	}
	// The dropped tables took their indexes with them; a deployed database has them.
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
}

func artifactCeilingDefinitions(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, ceiling := range artifactSizeCeilings {
		var definition string
		if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='table' AND name=?`, ceiling.table).Scan(&definition); err != nil {
			t.Fatal(err)
		}
		out[ceiling.table] = definition
	}
	return out
}

func artifactCeilingRows(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	dest := make([]any, len(columns))
	for rows.Next() {
		values := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		out = append(out, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A database created under the 1 GiB ceiling opens with both ceilings at
// MaxArtifactFetchBytes, every row and index it had, and nothing else changed.
func TestOpenRaisesTheArtifactSizeCeilingOfAnExistingDatabase(t *testing.T) {
	for _, added := range []bool{false, true} {
		t.Run(fmt.Sprintf("columns added later=%t", added), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hub.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			req := artifactFetchTestRequest("artifact-fetch-before-the-ceiling", "c")
			prepared := artifactFetchTestPrepared(req)
			prepared.MaxBytes = 1 << 30
			created, err := s.ApplyOperatorArtifactFetch(req, func() (ArtifactFetchPrepared, error) { return prepared, nil })
			if err != nil {
				t.Fatal(err)
			}
			blob := ObjectBlob{Digest: strings.Repeat("a", 64), SizeBytes: 1 << 30, ObjectKey: "blobs/" + strings.Repeat("a", 64),
				Backend: "dir", Kind: "artifact", MediaType: "application/octet-stream"}
			if err := s.UpsertObjectBlob(blob); err != nil {
				t.Fatal(err)
			}
			legacyArtifactCeilings(t, s, added)
			original := make(map[string][][]any)
			for table, definition := range artifactCeilingDefinitions(t, s.db) {
				if !strings.Contains(definition, "<= "+artifactCeilingBeforeMigration) {
					t.Fatalf("%s was not put back under the earlier ceiling:\n%s", table, definition)
				}
				if _, err := s.db.Exec("UPDATE " + table + " SET rowid=37"); err != nil {
					t.Fatal(err)
				}
				original[table] = artifactCeilingRows(t, s.db, "SELECT rowid, * FROM "+table+" ORDER BY rowid")
			}
			before, err := s.GetArtifactFetchOperation(created.Operation.OperationID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`INSERT INTO object_blobs VALUES (?,?,?,?,?,?,?)`, strings.Repeat("b", 64), int64(1<<30)+1,
				"blobs/"+strings.Repeat("b", 64), "dir", "artifact", "application/octet-stream", "2026-12-23T00:00:00Z"); err == nil ||
				!strings.Contains(err.Error(), "CHECK constraint") {
				t.Fatalf("the earlier ceiling admitted a larger blob: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			s, err = Open(path)
			if err != nil {
				t.Fatal(err)
			}
			migrated := artifactCeilingDefinitions(t, s.db)
			want := "<= " + strconv.FormatInt(MaxArtifactFetchBytes, 10)
			for table, definition := range migrated {
				if !strings.Contains(definition, want) || strings.Contains(definition, artifactCeilingBeforeMigration) {
					t.Fatalf("%s ceiling after open:\n%s", table, definition)
				}
				got := artifactCeilingRows(t, s.db, "SELECT rowid, * FROM "+table+" ORDER BY rowid")
				if !reflect.DeepEqual(got, original[table]) {
					t.Fatalf("%s rows after open = %v, want %v", table, got, original[table])
				}
			}
			after, err := s.GetArtifactFetchOperation(created.Operation.OperationID)
			if err != nil || fmt.Sprintf("%+v", after) != fmt.Sprintf("%+v", before) {
				t.Fatalf("operation after open = %+v, %v\nbefore = %+v", after, err, before)
			}
			claim, err := s.ClaimArtifactFetchOperation(created.Operation.OperationID, false)
			if err != nil || claim.TarballURL != prepared.TarballURL || claim.Operation.MaxBytes != prepared.MaxBytes {
				t.Fatalf("claim after open = %+v, %v", claim, err)
			}
			if got, ok, err := s.GetObjectBlob(blob.Digest); err != nil || !ok || got.SizeBytes != blob.SizeBytes || got.Backend != blob.Backend {
				t.Fatalf("blob after open = %+v, %t, %v", got, ok, err)
			}
			for _, index := range []string{"ix_artifact_fetch_operations_read", "ix_artifact_fetch_operations_state_read",
				"ux_artifact_fetch_active_version", "ux_artifact_fetch_active_identity"} {
				var table string
				if err := s.db.QueryRow(`SELECT tbl_name FROM sqlite_schema WHERE type='index' AND name=?`, index).Scan(&table); err != nil ||
					table != "artifact_fetch_operations" {
					t.Fatalf("index %s after open: table %q, %v", index, table, err)
				}
			}
			var leftovers int
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_schema WHERE name LIKE '%ceiling_migration%' OR name LIKE 'legacy_ceiling%'`).Scan(&leftovers); err != nil || leftovers != 0 {
				t.Fatalf("migration left %d objects behind, %v", leftovers, err)
			}
			for pragma, want := range map[string]string{"foreign_key_check": "", "integrity_check": "ok"} {
				rows, err := s.db.Query("PRAGMA " + pragma)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for rows.Next() {
					cols, _ := rows.Columns()
					values := make([]any, len(cols))
					for i := range values {
						values[i] = new(sql.NullString)
					}
					if err := rows.Scan(values...); err != nil {
						t.Fatal(err)
					}
					got = append(got, values[0].(*sql.NullString).String)
				}
				rows.Close()
				if strings.Join(got, ",") != want {
					t.Fatalf("PRAGMA %s = %v, want %q", pragma, got, want)
				}
			}

			// The ceiling is the new number exactly: at it, and not one byte over.
			atCeiling := ObjectBlob{Digest: strings.Repeat("c", 64), SizeBytes: MaxArtifactFetchBytes, ObjectKey: "blobs/" + strings.Repeat("c", 64),
				Backend: "dir", Kind: "artifact", MediaType: "application/octet-stream"}
			if err := s.UpsertObjectBlob(atCeiling); err != nil {
				t.Fatalf("a blob at the ceiling was refused: %v", err)
			}
			over := atCeiling
			over.Digest, over.ObjectKey, over.SizeBytes = strings.Repeat("d", 64), "blobs/"+strings.Repeat("d", 64), MaxArtifactFetchBytes+1
			if err := s.UpsertObjectBlob(over); err == nil {
				t.Fatal("a blob over the ceiling was stored")
			}
			if _, err := s.db.Exec(`INSERT INTO object_blobs VALUES (?,?,?,?,?,?,?)`, over.Digest, over.SizeBytes, over.ObjectKey,
				"dir", "artifact", "application/octet-stream", "2026-12-23T00:00:00Z"); err == nil || !strings.Contains(err.Error(), "CHECK constraint") {
				t.Fatalf("the table admitted a blob over the ceiling: %v", err)
			}
			if _, err := s.db.Exec(`UPDATE artifact_fetch_operations SET max_bytes=? WHERE operation_id=?`, MaxArtifactFetchBytes, created.Operation.OperationID); err != nil {
				t.Fatalf("max_bytes at the ceiling was refused: %v", err)
			}
			if _, err := s.db.Exec(`UPDATE artifact_fetch_operations SET max_bytes=? WHERE operation_id=?`, MaxArtifactFetchBytes+1, created.Operation.OperationID); err == nil ||
				!strings.Contains(err.Error(), "CHECK constraint") {
				t.Fatalf("max_bytes over the ceiling was stored: %v", err)
			}
			for _, size := range []int64{3221225472, 3221225473} {
				key := fmt.Sprintf("fetch-%d", size)
				digest := fmt.Sprintf("sha256:%064x", size)
				if _, err := s.db.Exec(`INSERT INTO operator_idempotency
					(idempotency_key,operation,request_digest,outcome,created_at)
					VALUES (?,'artifact.fetch',?,'ok','2026-12-23T00:00:00Z')`, key, digest); err != nil {
					t.Fatal(err)
				}
				_, err := s.db.Exec(`INSERT INTO artifact_fetch_operations
					(operation_id,idempotency_key,request_digest,name,version,registry_origin,tarball_url,
					sha512_integrity,engines_node,identity_digest,preview_digest,max_bytes,state,phase,
					phase_rank,created_at,updated_at)
					VALUES (?1,?1,?2,'example',?1,'registry','package','sha512-test','',?2,?2,?3,
					'queued','queued',0,'2026-12-23T00:00:00Z','2026-12-23T00:00:00Z')`, key, digest, size)
				if size == 3221225472 && err != nil {
					t.Fatalf("insert at max_bytes %d: %v", size, err)
				}
				if size == 3221225473 && (err == nil || !strings.Contains(err.Error(), "CHECK constraint")) {
					t.Fatalf("insert over max_bytes %d: %v", size, err)
				}
			}
			const rootPages = `SELECT name, rootpage FROM sqlite_schema WHERE type='table'
				AND name IN ('artifact_fetch_operations','object_blobs') ORDER BY name`
			pages := artifactCeilingRows(t, s.db, rootPages)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			// A second open finds nothing to do.
			s, err = Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if got := artifactCeilingRows(t, s.db, rootPages); !reflect.DeepEqual(got, pages) {
				t.Fatalf("root pages after second open = %v, want %v", got, pages)
			}
			for table, definition := range artifactCeilingDefinitions(t, s.db) {
				if definition != migrated[table] {
					t.Fatalf("%s was rebuilt again:\n%s\nwas:\n%s", table, definition, migrated[table])
				}
			}
		})
	}
}

// The schema a new database gets carries the same number as the Go constant,
// in both tables.
func TestSchemaStatesTheArtifactSizeCeiling(t *testing.T) {
	want := strconv.FormatInt(MaxArtifactFetchBytes, 10)
	for _, ceiling := range artifactSizeCeilings {
		start := strings.Index(schemaSQL, "CREATE TABLE IF NOT EXISTS "+ceiling.table+" (")
		if start < 0 {
			t.Fatalf("%s is not in the schema", ceiling.table)
		}
		end := strings.Index(schemaSQL[start:], "\n);")
		if end < 0 {
			t.Fatalf("%s has no end in the schema", ceiling.table)
		}
		found := ceiling.check.FindAllStringSubmatch(schemaSQL[start:start+end], -1)
		if len(found) != 1 || found[0][1] != want {
			t.Fatalf("%s ceiling in schema.sql = %v, want one of %s", ceiling.table, found, want)
		}
	}
}

// Inspect the file without running the migration a second time.
func refusedArtifactCeiling(t *testing.T, s *Store, path, wantErr string) *sql.DB {
	t.Helper()
	before := artifactCeilingDefinitions(t, s.db)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if opened, err := Open(path); err == nil {
		opened.Close()
		t.Error("the database opened")
	} else if !strings.Contains(err.Error(), "migrate artifact size ceiling") || !strings.Contains(err.Error(), wantErr) {
		t.Errorf("open error = %v, want one about %q", err, wantErr)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for table, definition := range artifactCeilingDefinitions(t, db) {
		if definition != before[table] {
			t.Errorf("%s definition changed", table)
		}
	}
	var leftovers int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type='table' AND name GLOB '*_ceiling_migration'`).Scan(&leftovers); err != nil || leftovers != 0 {
		t.Errorf("migration left %d tables behind, %v", leftovers, err)
	}
	return db
}

// A ledger whose ceiling the Hub cannot read, or one above its own, does not open.
func TestOpenRefusesAnArtifactSizeCeilingItCannotState(t *testing.T) {
	want := strconv.FormatInt(MaxArtifactFetchBytes, 10)
	const notPlain = "the size limit in the stored table definition is not a plain number; the database was not changed. Restore the table definition this Hub version ships, then start the Hub."
	above := func(limit int64) string {
		return fmt.Sprintf("the stored size limit %d is above this Hub's %d; the database was not changed. Start the Hub version that wrote it.", limit, MaxArtifactFetchBytes)
	}
	cases := []struct {
		name, table, replacement, wantErr string
	}{
		{"fetch ceiling above this Hub's", "artifact_fetch_operations", strconv.FormatInt(MaxArtifactFetchBytes+1, 10), above(MaxArtifactFetchBytes + 1)},
		{"blob ceiling above this Hub's", "object_blobs", strconv.FormatInt(MaxArtifactFetchBytes*2, 10), above(MaxArtifactFetchBytes * 2)},
		{"blob ceiling that is not a number", "object_blobs", "(1 << 30)", notPlain},
		{"fetch arithmetic", "artifact_fetch_operations", "1073741824 * 2", notPlain},
		{"blob arithmetic", "object_blobs", "1073741824 + 0", notPlain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hub.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			var definition string
			if err := s.db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='table' AND name=?`, tc.table).Scan(&definition); err != nil {
				t.Fatal(err)
			}
			other := regexp.MustCompile(`^CREATE TABLE "?`+tc.table+`"?`).ReplaceAllString(
				strings.Replace(definition, want, tc.replacement, 1), "CREATE TABLE "+tc.table)
			for _, statement := range []string{"DROP TABLE " + tc.table, other} {
				if _, err := s.db.Exec(statement); err != nil {
					t.Fatalf("%v\n%s", err, statement)
				}
			}
			refusedArtifactCeiling(t, s, path, tc.table+": "+tc.wantErr)
		})
	}
}

func TestArtifactSizeCeilingRefusesReferences(t *testing.T) {
	cases := []struct {
		name, setup, reference string
	}{
		{"foreign key", `
			CREATE TABLE other_links (digest TEXT REFERENCES object_blobs(digest) ON DELETE CASCADE);
			CREATE TABLE blob_links (digest TEXT REFERENCES "Object_Blobs"(digest) ON DELETE CASCADE);
			INSERT INTO blob_links SELECT digest FROM object_blobs;`,
			"object_blobs is referenced by foreign key of table blob_links"},
		{"view", `
			CREATE VIEW other_view AS SELECT * FROM object_blobs;
			CREATE VIEW blob_view AS SELECT digest FROM "OBJECT_BLOBS";`,
			"object_blobs is referenced by view blob_view"},
		{"trigger", `
			CREATE VIEW other_view AS SELECT * FROM artifact_fetch_operations;
			CREATE TABLE fetch_counts (n INTEGER);
			CREATE TRIGGER count_fetches AFTER INSERT ON fetch_counts
			BEGIN
				UPDATE fetch_counts SET n=(SELECT count(*) FROM Artifact_Fetch_Operations);
			END;`,
			"artifact_fetch_operations is referenced by trigger count_fetches"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hub.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			legacyArtifactCeilings(t, s, false)
			for _, digit := range []string{"a", "b"} {
				digest := strings.Repeat(digit, 64)
				if err := s.UpsertObjectBlob(ObjectBlob{Digest: digest, SizeBytes: 1 << 30, ObjectKey: "blobs/" + digest,
					Backend: "dir", Kind: "artifact", MediaType: "application/octet-stream"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.db.Exec(tc.setup); err != nil {
				t.Fatal(err)
			}
			const parents = "SELECT rowid, * FROM object_blobs ORDER BY rowid"
			const children = "SELECT rowid, * FROM blob_links ORDER BY rowid"
			const references = `SELECT name, sql FROM sqlite_schema
				WHERE name IN ('blob_links','other_links','blob_view','other_view','count_fetches') ORDER BY name`
			definitions := artifactCeilingRows(t, s.db, references)
			blobs := artifactCeilingRows(t, s.db, parents)
			var links [][]any
			if tc.name == "foreign key" {
				links = artifactCeilingRows(t, s.db, children)
				if len(links) != 2 {
					t.Fatalf("child rows before open = %v", links)
				}
			}
			db := refusedArtifactCeiling(t, s, path, tc.reference+"; the database was not changed. Remove it, start the Hub, then create it again.")
			if got := artifactCeilingRows(t, db, references); !reflect.DeepEqual(got, definitions) {
				t.Errorf("references after refusal = %v, want %v", got, definitions)
			}
			if got := artifactCeilingRows(t, db, parents); !reflect.DeepEqual(got, blobs) {
				t.Errorf("parent rows after refusal = %v, want %v", got, blobs)
			}
			switch tc.name {
			case "foreign key":
				if got := artifactCeilingRows(t, db, children); !reflect.DeepEqual(got, links) {
					t.Errorf("child rows after refusal = %v, want %v", got, links)
				}
			case "view":
				var count int
				if err := db.QueryRow("SELECT count(*) FROM blob_view").Scan(&count); err != nil || count != 2 {
					t.Errorf("view after refusal = %d rows, %v", count, err)
				}
			}
		})
	}
}

func TestArtifactSizeCeilingRestoresOwnedObjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	legacyArtifactCeilings(t, s, false)
	if _, err := s.db.Exec(`
		CREATE TABLE blob_log (digest TEXT);
		CREATE VIEW object_blobs_summary AS SELECT count(*) FROM blob_log;
		CREATE INDEX blob_size ON object_blobs(size_bytes DESC) WHERE kind='artifact';
		CREATE TRIGGER log_blob AFTER INSERT ON object_blobs
		BEGIN
			INSERT INTO blob_log VALUES (NEW.digest);
		END;`); err != nil {
		t.Fatal(err)
	}
	const objects = `SELECT type, name, sql FROM sqlite_schema
		WHERE tbl_name='object_blobs' AND name IN ('blob_size','log_blob') ORDER BY type, name`
	before := artifactCeilingRows(t, s.db, objects)
	if len(before) != 2 {
		t.Fatalf("objects before open = %v", before)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := artifactCeilingRows(t, s.db, objects); !reflect.DeepEqual(got, before) {
		t.Errorf("objects after open = %v, want %v", got, before)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM pragma_index_list('object_blobs') WHERE name='blob_size'`).Scan(&count); err != nil || count != 1 {
		t.Errorf("blob_size listed %d times, %v", count, err)
	}
	digest := strings.Repeat("a", 64)
	if err := s.UpsertObjectBlob(ObjectBlob{Digest: digest, SizeBytes: MaxArtifactFetchBytes, ObjectKey: "blobs/" + digest,
		Backend: "dir", Kind: "artifact", MediaType: "application/octet-stream"}); err != nil {
		t.Fatal(err)
	}
	var logged string
	if err := s.db.QueryRow("SELECT digest FROM blob_log").Scan(&logged); err != nil || logged != digest {
		t.Errorf("trigger logged %q, %v, want %q", logged, err, digest)
	}
}

func TestArtifactSizeCeilingRestoresIndexesBeforeSchema(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	legacyArtifactCeilings(t, s, false)
	const indexes = `SELECT name, sql FROM sqlite_schema WHERE type='index'
		AND tbl_name='artifact_fetch_operations' AND sql IS NOT NULL ORDER BY name`
	before := artifactCeilingRows(t, s.db, indexes)
	if len(before) != 4 {
		t.Fatalf("named indexes before migration = %v", before)
	}
	if err := migrateArtifactSizeCeiling(s.db); err != nil {
		t.Fatal(err)
	}
	if got := artifactCeilingRows(t, s.db, indexes); !reflect.DeepEqual(got, before) {
		t.Fatalf("indexes before schema = %v, want %v", got, before)
	}
}

// Leave an invalid outgoing reference in the second table to exercise the
// post-copy check and rollback of both rebuilds.
func TestArtifactSizeCeilingRollsBackOnForeignKeyViolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	legacyArtifactCeilings(t, s, false)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE blob_groups (id INTEGER PRIMARY KEY);
		ALTER TABLE object_blobs ADD COLUMN group_id INTEGER REFERENCES blob_groups(id);
		INSERT INTO object_blobs VALUES (?1,1,'blobs/'||?1,'dir','artifact','application/octet-stream','2026-12-23T00:00:00Z',1)`,
		strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	before := artifactCeilingDefinitions(t, db)
	if err := migrateArtifactSizeCeiling(db); err == nil || !strings.Contains(err.Error(), "object_blobs: foreign key check failed; the database was not changed") {
		t.Fatalf("migration error = %v", err)
	}
	if !maps.Equal(artifactCeilingDefinitions(t, db), before) {
		t.Fatal("table definitions changed after foreign key check failed")
	}
}
