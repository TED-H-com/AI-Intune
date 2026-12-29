#!/usr/bin/env bash
# Litestream lets the Hub write while it copies the whole database.
#
# Litestream copies the whole database when it starts on a database whose WAL
# it cannot follow from where it stopped: on its first start, after a restore,
# and on the first start of 0.5.21 after 0.5.17. The Hub waits 10 s for the
# write lock (busy_timeout in internal/store). A Litestream that holds the
# write lock for the whole copy (0.5.20 and 0.5.21 do) stops the Hub's first
# migration on a large database with SQLITE_BUSY.
#
# The test fills a database with random pages and starts `litestream replicate`
# with a file replica while a writer commits every few milliseconds without
# waiting for the lock. Litestream writes its first copy to a .tmp file and
# renames it when the copy is complete; the writer must not go without a commit
# for half of that time. It needs python3 with sqlite3.
#
#   bash ops/docker/test-litestream-write-lock.sh <litestream binary> [MiB]
#
# The copy of the default 1024 MiB lasts over a second on a fast disk. The test
# fails when the copy is too short to tell a held lock from a short one.
set -euo pipefail
bin=${1:?usage: test-litestream-write-lock.sh <litestream binary> [MiB]}
mib=${2:-1024}
[ -x "$bin" ] || { echo "FAIL: $bin is not an executable file" >&2; exit 1; }
case $mib in '' | *[!0-9]*) echo "FAIL: MiB must be a whole number" >&2; exit 1 ;; esac
bin=$(cd "$(dirname "$bin")" && pwd)/$(basename "$bin")
work=$(mktemp -d "${TMPDIR:-/tmp}/ls-lock.XXXXXX")
trap 'rm -rf "$work"' EXIT
"$bin" version

python3 -I - "$bin" "$work" "$mib" <<'PY'
import pathlib, signal, sqlite3, subprocess, sys, threading, time

binary, work, mib = sys.argv[1], pathlib.Path(sys.argv[2]), int(sys.argv[3])
SHORTEST = 1.0  # seconds; a shorter copy cannot tell a held lock from a short one
db = work / "db.sqlite"

fill = sqlite3.connect(db, isolation_level=None)
fill.execute("PRAGMA page_size=4096")
fill.execute("PRAGMA journal_mode=OFF")
fill.execute("PRAGMA synchronous=OFF")
fill.execute("CREATE TABLE fill(b BLOB)")
fill.execute("CREATE TABLE probe(t REAL)")
fill.execute("BEGIN")
fill.execute(
    "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?)"
    " INSERT INTO fill SELECT randomblob(4000) FROM c",
    (mib * 1024 * 1024 // 4096,),
)
fill.execute("COMMIT")
if fill.execute("PRAGMA journal_mode=WAL").fetchone()[0] != "wal":
    sys.exit("FAIL: the database did not change to WAL mode")
fill.close()
size = db.stat().st_size

config = work / "litestream.yml"
config.write_text(
    "dbs:\n"
    f"  - path: {db}\n"
    "    replica:\n"
    "      type: file\n"
    f"      path: {work / 'replica'}\n"
)

commits = []
stop = threading.Event()


def writer():
    con = sqlite3.connect(db, timeout=0, isolation_level=None)
    while not stop.is_set():
        try:
            con.execute("BEGIN IMMEDIATE")
            con.execute("INSERT INTO probe VALUES (?)", (time.time(),))
            con.execute("COMMIT")
            commits.append(time.monotonic())
        except sqlite3.OperationalError:
            if con.in_transaction:
                con.execute("ROLLBACK")
        time.sleep(0.005)
    con.close()


thread = threading.Thread(target=writer)
thread.start()
# The writer's first commit creates the WAL. On a busy disk that takes longer
# than any fixed pause, so wait for it before starting Litestream.
ready = time.monotonic() + 60
while not commits and time.monotonic() < ready:
    time.sleep(0.01)
time.sleep(0.5)
log = open(work / "litestream.log", "wb")
started = time.monotonic()
proc = subprocess.Popen(
    [binary, "replicate", "-config", str(config)], stdout=log, stderr=subprocess.STDOUT
)
first = work / ".db.sqlite-litestream" / "ltx" / "0" / "0000000000000001-0000000000000001.ltx"
partial = first.with_name(first.name + ".tmp")
began = copied = None
try:
    deadline = started + 600
    while copied is None:
        if first.exists():
            copied = time.monotonic()
        elif began is None and partial.exists():
            began = time.monotonic()
        elif proc.poll() is not None:
            break
        elif time.monotonic() > deadline:
            break
        else:
            time.sleep(0.01)
    time.sleep(1.0)
finally:
    stop.set()
    thread.join()
    proc.send_signal(signal.SIGTERM)
    try:
        proc.wait(timeout=60)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait()
    log.close()

if copied is None:
    sys.stdout.write((work / "litestream.log").read_text(errors="replace")[-4000:])
    sys.exit("FAIL: Litestream wrote no first copy of the database")
end = copied + 1.0
times = [t for t in commits if t <= end]
before = [t for t in times if t <= started]
if not before:
    sys.exit("FAIL: the writer made no commit before Litestream started")
window = [before[-1]] + [t for t in times if t > started] + [end]
longest = max(b - a for a, b in zip(window, window[1:]))
copy = copied - began if began is not None else 0.0
print(
    f"database {size / 2**20:.0f} MiB; first copy took {copy:.2f} s; "
    f"{len(window) - 2} commits since start; longest time without a commit {longest:.2f} s"
)
if copy < SHORTEST:
    sys.exit(f"FAIL: the first copy took {copy:.2f} s; give more MiB so a held lock can be seen")
if longest >= copy / 2:
    sys.exit(
        f"FAIL: the writer could not commit for {longest:.2f} s of the {copy:.2f} s copy"
    )
print("ok - Litestream let the writer commit while it copied the database")
PY
