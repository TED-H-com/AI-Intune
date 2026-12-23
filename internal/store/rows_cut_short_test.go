package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

var errRowsCutShort = errors.New("disk I/O error")

// cutRowsShort moves one of the Store's pools onto connections that end the
// rows of every query containing match with errRowsCutShort, after delivering
// that many rows. It stands in for a read the database gives up on part-way.
// database/sql reports such a read through Rows.Err and nowhere else: Next
// returns false as it does at the end, and Close returns nil.
func cutRowsShort(t *testing.T, s *Store, pool **sql.DB, match string, after int) {
	t.Helper()
	var path string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	u := &url.URL{Scheme: "file", Path: path}
	q := u.Query()
	for _, pragma := range []string{"foreign_keys(ON)", "busy_timeout(10000)", "synchronous(NORMAL)"} {
		q.Add("_pragma", pragma)
	}
	if pool == &s.db {
		q.Set("_txlock", "immediate")
	} else {
		q.Add("_pragma", "query_only(1)")
	}
	u.RawQuery = q.Encode()
	old := *pool
	replacement := sql.OpenDB(&cutShortConnector{driver: old.Driver(), dsn: u.String(), match: match, after: after})
	if pool == &s.db {
		replacement.SetMaxOpenConns(1)
	}
	if err := replacement.Ping(); err != nil {
		t.Fatal(err)
	}
	*pool = replacement
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
}

type cutShortConnector struct {
	driver driver.Driver
	dsn    string
	match  string
	after  int
}

func (c *cutShortConnector) Driver() driver.Driver { return c.driver }
func (c *cutShortConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &cutShortConn{Conn: conn, match: c.match, after: c.after}, nil
}

type cutShortConn struct {
	driver.Conn
	match string
	after int
}

func (c *cutShortConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	if err != nil || !strings.Contains(query, c.match) {
		return rows, err
	}
	return &cutShortRows{Rows: rows, left: c.after}, nil
}
func (c *cutShortConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}
func (c *cutShortConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

type cutShortRows struct {
	driver.Rows
	left int
}

func (r *cutShortRows) Next(dest []driver.Value) error {
	if r.left == 0 {
		return errRowsCutShort
	}
	r.left--
	return r.Rows.Next(dest)
}

// A first batch opened for one of its two machines is not the deployment the
// operator approved.
func TestCreateDeploymentFailsWhenItsBatchCannotBeReadToTheEnd(t *testing.T) {
	s := rolloutStore(t)
	for _, id := range []string{"a", "b"} {
		addRolloutMachine(t, s, id, id, true)
	}
	cutRowsShort(t, s, &s.db, "FROM deployment_targets\n WHERE deployment_id = ? AND batch_no = ?", 1)
	digest := strings.Repeat("a", 64)
	d, jobs, err := s.CreateDeployment(NewDeployment{
		Channel: "canary", ResourceKind: "openclaw", ResourceID: "openclaw",
		Spec:      `{"kind":"openclaw","version":"2026.9.2","artifact":{"sha256":"` + digest + `"}}`,
		BatchSize: 2, CreatedBy: "test",
		Job:     NewJob{ArtifactDigest: "sha256:" + digest, ExecutionTimeout: 600},
		Targets: []NewDeploymentTarget{{MachineID: "a", BatchNo: 1}, {MachineID: "b", BatchNo: 1}},
	})
	if !errors.Is(err, errRowsCutShort) {
		t.Fatalf("deployment=%+v jobs=%+v err=%v, want the read failure", d, jobs, err)
	}
	var deployments, opened int
	if err := s.DB().QueryRow(`SELECT (SELECT COUNT(*) FROM deployments), (SELECT COUNT(*) FROM jobs)`).
		Scan(&deployments, &opened); err != nil {
		t.Fatal(err)
	}
	if deployments != 0 || opened != 0 {
		t.Fatalf("a failed create left %d deployments and %d jobs", deployments, opened)
	}
}

// The fence runs when the Hub starts, to take the claim away from a worker of
// the previous process. Reporting a read it did not finish as "none running"
// leaves that claim valid.
func TestRestoreDrillFenceFailsWhenRunningOperationsCannotBeReadToTheEnd(t *testing.T) {
	st := newTestStore(t)
	st.nowFn = func() time.Time { return time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC) }
	created, err := st.ApplyOperatorRestoreDrill(restoreDrillTestRequest("restore-drill-cut-short", "2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimRestoreDrillOperation(created.Operation.OperationID, false); err != nil {
		t.Fatal(err)
	}
	cutRowsShort(t, st, &st.db, "FROM restore_drill_operations WHERE state='running'", 0)
	if fenced, err := st.FenceRunningRestoreDrillOperations(); !errors.Is(err, errRowsCutShort) {
		t.Fatalf("fenced=%d err=%v, want the read failure", fenced, err)
	}
}

// TraceSQL reopens both pools on the path it reads from the database list. A
// read cut short left that path empty, and SQLite opens an empty path as a new
// private database: the Store would go on working against nothing.
func TestTraceSQLFailsWhenTheDatabaseListCannotBeRead(t *testing.T) {
	s := newTestStore(t)
	if err := s.UpsertMachine(Machine{MachineID: "m-1", DisplayName: "one", Expected: true}); err != nil {
		t.Fatal(err)
	}
	cutRowsShort(t, s, &s.rdb, "database_list", 0)
	if err := s.TraceSQL(func(string, []any, time.Duration) {}); !errors.Is(err, errRowsCutShort) {
		t.Fatalf("TraceSQL err=%v, want the read failure", err)
	}
	if machines, err := s.ListMachines(); err != nil || len(machines) != 1 {
		t.Fatalf("after a refused trace the Store reads %d machines, err=%v", len(machines), err)
	}
}
