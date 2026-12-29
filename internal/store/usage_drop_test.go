package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// From v0.2.0 (6c03d0bb), internal/store/schema.sql.
const oldUsageSchema = `
CREATE TABLE IF NOT EXISTS usage_files (
 machine_id TEXT NOT NULL REFERENCES machine_registry(machine_id), file_hmac TEXT NOT NULL,
 generation INTEGER NOT NULL CHECK(generation>=0), offset_to INTEGER NOT NULL CHECK(offset_to>=0),
 digest TEXT NOT NULL, PRIMARY KEY(machine_id,file_hmac)
);
CREATE TABLE IF NOT EXISTS usage_accounts (
 account_id TEXT NOT NULL, machine_id TEXT NOT NULL REFERENCES machine_registry(machine_id),
 provider TEXT NOT NULL, plan TEXT NOT NULL, discovery_source TEXT NOT NULL,
 last_seen TEXT NOT NULL, last_seen_ns INTEGER NOT NULL, conflict INTEGER NOT NULL DEFAULT 0, pinned_plan TEXT,
 PRIMARY KEY(account_id,machine_id)
);
CREATE TABLE IF NOT EXISTS usage_daily (
 machine_id TEXT NOT NULL, file_hmac TEXT NOT NULL, tool TEXT NOT NULL, account_id TEXT NOT NULL,
 model TEXT NOT NULL, effort TEXT NOT NULL, effort_source TEXT NOT NULL, source_type TEXT NOT NULL,
 day TEXT NOT NULL, project_hmac TEXT NOT NULL DEFAULT '', metrics TEXT NOT NULL,
 PRIMARY KEY(machine_id,file_hmac,tool,account_id,model,effort,effort_source,source_type,day,project_hmac),
 FOREIGN KEY(machine_id,file_hmac) REFERENCES usage_files(machine_id,file_hmac) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS usage_daily_account ON usage_daily(account_id,day);
CREATE TABLE IF NOT EXISTS usage_window (
 machine_id TEXT NOT NULL, file_hmac TEXT NOT NULL, tool TEXT NOT NULL, account_id TEXT NOT NULL,
 model TEXT NOT NULL, effort TEXT NOT NULL, effort_source TEXT NOT NULL, source_type TEXT NOT NULL,
 hour TEXT NOT NULL, project_hmac TEXT NOT NULL DEFAULT '', metrics TEXT NOT NULL,
 PRIMARY KEY(machine_id,file_hmac,tool,account_id,model,effort,effort_source,source_type,hour,project_hmac),
 FOREIGN KEY(machine_id,file_hmac) REFERENCES usage_files(machine_id,file_hmac) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS usage_window_account ON usage_window(account_id,hour);
CREATE TABLE IF NOT EXISTS usage_sessions (
 machine_id TEXT NOT NULL REFERENCES machine_registry(machine_id), session_hmac TEXT NOT NULL,
 body TEXT NOT NULL, updated_at TEXT NOT NULL, end_ns INTEGER NOT NULL, PRIMARY KEY(machine_id,session_hmac)
);
CREATE TABLE IF NOT EXISTS usage_jobs (
 machine_id TEXT NOT NULL REFERENCES machine_registry(machine_id), fingerprint TEXT NOT NULL,
 day TEXT NOT NULL, body TEXT NOT NULL, last_seen_ns INTEGER NOT NULL, PRIMARY KEY(machine_id,fingerprint,day)
);
CREATE TABLE IF NOT EXISTS usage_recommendations (
 id TEXT PRIMARY KEY, rule_id TEXT NOT NULL, rule_version INTEGER NOT NULL CHECK(rule_version>0),
 machine_id TEXT NOT NULL REFERENCES machine_registry(machine_id), scope TEXT NOT NULL,
 scope_hmac TEXT NOT NULL, evidence_digest TEXT NOT NULL, evidence_start TEXT NOT NULL, evidence_end TEXT NOT NULL,
 est_savings_tokens INTEGER NOT NULL CHECK(est_savings_tokens>=0), est_savings_usd REAL NOT NULL CHECK(est_savings_usd>=0),
 confidence TEXT NOT NULL CHECK(confidence IN ('high','medium','low')),
 state TEXT NOT NULL CHECK(state IN ('open','approved','dismissed','snoozed','expired','superseded')),
 reopen_at TEXT, proposer TEXT NOT NULL, created_at TEXT NOT NULL,
 UNIQUE(rule_id,rule_version,machine_id,scope,scope_hmac,evidence_digest)
);
CREATE TABLE IF NOT EXISTS usage_upload_receipts (
 machine_id TEXT NOT NULL, file_hmac TEXT NOT NULL, generation INTEGER NOT NULL,
 offset_from INTEGER NOT NULL, offset_to INTEGER NOT NULL, digest TEXT NOT NULL, received_at TEXT NOT NULL,
 PRIMARY KEY(machine_id,file_hmac,generation,offset_from,offset_to),
 FOREIGN KEY(machine_id,file_hmac) REFERENCES usage_files(machine_id,file_hmac) ON DELETE CASCADE
);
CREATE TRIGGER IF NOT EXISTS usage_recommendation_evidence_immutable
 BEFORE UPDATE OF id,rule_id,rule_version,machine_id,scope,scope_hmac,evidence_digest,evidence_start,evidence_end,est_savings_tokens,est_savings_usd,confidence,proposer,created_at ON usage_recommendations
 BEGIN SELECT RAISE(ABORT,'immutable usage recommendation evidence'); END;
CREATE TRIGGER IF NOT EXISTS usage_recommendation_state_transition BEFORE UPDATE OF state ON usage_recommendations
 WHEN NOT (NEW.state=OLD.state OR
 (OLD.state='open' AND NEW.state IN ('approved','dismissed','snoozed','expired','superseded')) OR
 (OLD.state='snoozed' AND NEW.state IN ('open','expired','superseded')))
 BEGIN SELECT RAISE(ABORT,'invalid usage recommendation transition'); END;

-- Separate lifecycle identities preserve every prior approval receipt.
CREATE TABLE IF NOT EXISTS usage_recommendation_cycles (
 recommendation_id TEXT PRIMARY KEY REFERENCES usage_recommendations(id) ON DELETE CASCADE,
 generation INTEGER NOT NULL CHECK(generation>0), approval_id TEXT NOT NULL UNIQUE
);
CREATE TRIGGER IF NOT EXISTS usage_recommendation_reopen_cycle
 AFTER UPDATE OF state ON usage_recommendations
 WHEN OLD.state='snoozed' AND NEW.state='open'
 BEGIN
 INSERT INTO usage_recommendation_cycles VALUES (NEW.id,1,NEW.id || ':reopen:1')
 ON CONFLICT(recommendation_id) DO UPDATE SET
 generation=generation+1, approval_id=NEW.id || ':reopen:' || (generation+1);
 END;
`

func TestDropUnusedUsageTables(t *testing.T) {
	for _, test := range []struct {
		name      string
		install   bool
		populated bool
		want      string
	}{
		{name: "absent"},
		{name: "empty", install: true},
		{name: "daily", install: true, populated: true, want: "usage_daily,usage_files"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hub.db")
			s := openAndCheckUsageTables(t, path, "")
			if test.install {
				if _, err := s.db.Exec(oldUsageSchema); err != nil {
					t.Fatal(err)
				}
			}
			if test.populated {
				machine := mustEnroll(t, s, "daily", time.Now())
				if _, err := s.db.Exec(`INSERT INTO usage_files VALUES (?, 'file', 1, 10, 'digest')`, machine); err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`INSERT INTO usage_daily
					VALUES (?, 'file', 'tool', 'account', 'model', 'effort', 'source', 'type', '2026-10-13', '', '{}')`, machine); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				s = openAndCheckUsageTables(t, path, test.want)
				if test.populated {
					var count int
					if err := s.db.QueryRow(`SELECT count(*) FROM usage_daily JOIN usage_files USING(machine_id,file_hmac)`).Scan(&count); err != nil || count != 1 {
						t.Fatalf("daily rows with parent = %d, want 1, err = %v", count, err)
					}
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func openAndCheckUsageTables(t *testing.T, path, want string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`PRAGMA foreign_key_check`).Scan(); err != sql.ErrNoRows {
		t.Fatalf("foreign_key_check expected no rows, got %v", err)
	}
	var result string
	if err := s.db.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil || result != "ok" {
		t.Fatalf("integrity_check = %q, err = %v", result, err)
	}
	for _, query := range []string{
		`SELECT coalesce(group_concat(name ORDER BY name), '') FROM sqlite_master WHERE type='table' AND name GLOB 'usage_*'`,
		`SELECT coalesce(group_concat(detail ORDER BY detail), '') FROM hub_events WHERE kind='usage_table_kept'`,
	} {
		if err := s.db.QueryRow(query).Scan(&result); err != nil || result != want {
			t.Fatalf("%s = %q, want %q, err = %v", query, result, want, err)
		}
	}
	return s
}

// A kept child keeps its parent even when the parent has no rows, so the
// child's foreign key never names a dropped table. Such an orphan row can only
// have been written while foreign keys were off.
func TestDropUnusedUsageTablesKeepsTheParentOfAKeptChild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	s := openAndCheckUsageTables(t, path, "")
	if _, err := s.db.Exec(oldUsageSchema); err != nil {
		t.Fatal(err)
	}
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`PRAGMA foreign_keys=OFF`,
		`INSERT INTO usage_daily
			VALUES ('orphan', 'file', 'tool', 'account', 'model', 'effort', 'source', 'type', '2026-10-13', '', '{}')`,
	} {
		if _, err := conn.ExecContext(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var tables, kept string
	if err := s.db.QueryRow(`SELECT coalesce(group_concat(name ORDER BY name), '') FROM sqlite_master WHERE type='table' AND name GLOB 'usage_*'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT coalesce(group_concat(detail ORDER BY detail), '') FROM hub_events WHERE kind='usage_table_kept'`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if tables != "usage_daily,usage_files" || kept != "usage_daily,usage_files" {
		t.Fatalf("tables = %q, kept events = %q, want both usage_daily,usage_files", tables, kept)
	}
}
