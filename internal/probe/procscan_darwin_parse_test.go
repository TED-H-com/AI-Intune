package probe

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// procArgs2 builds a kern.procargs2 buffer the way macOS lays it out.
func procArgs2(argc int, exe string, pad int, rest ...string) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(int32(argc)))
	b = append(b, exe...)
	b = append(b, make([]byte, 1+pad)...)
	for _, s := range rest {
		b = append(b, s...)
		b = append(b, 0)
	}
	return b
}

func TestParseProcArgs2ReadsExecutableAndArgumentsButNotEnvironment(t *testing.T) {
	node := "/Users/ann/.local/share/clawctl/node-runtime/current/bin/node"
	index := "/Users/ann/.local/share/clawctl/openclaw/current/lib/node_modules/openclaw/dist/index.js"
	raw := procArgs2(5, node, 7, node, index, "gateway", "--port", "18789",
		"OPENCLAW_GATEWAY_TOKEN=secret-value", "HOME=/Users/ann")

	exe, argv := parseProcArgs2(raw)
	if exe != node {
		t.Fatalf("exe = %q, want %q", exe, node)
	}
	want := []string{node, index, "gateway", "--port", "18789"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv = %q, want %q", argv, want)
	}
	if strings.Contains(strings.Join(argv, " "), "secret-value") {
		t.Fatal("the environment after argc leaked into argv")
	}
}

func TestParseProcArgs2Edges(t *testing.T) {
	for _, tc := range []struct {
		name     string
		raw      []byte
		wantExe  string
		wantArgv []string
	}{
		{"empty", nil, "", nil},
		{"short", []byte{1, 0}, "", nil},
		{"no NUL after the executable", append([]byte{1, 0, 0, 0}, "/bin/x"...), "", nil},
		{"argc zero keeps the executable", procArgs2(0, "/bin/x", 0, "HOME=/x"), "/bin/x", nil},
		{"negative argc", procArgs2(-1, "/bin/x", 0, "a"), "/bin/x", nil},
		{"absurd argc", procArgs2(maxProcArgsArgc+1, "/bin/x", 0, "a"), "/bin/x", nil},
		{"argc larger than the buffer", procArgs2(3, "/bin/x", 0, "a", "b"), "/bin/x", []string{"a", "b"}},
		{"last argument cut", append(procArgs2(2, "/bin/x", 0, "a"), "tail"...), "/bin/x", []string{"a", "tail"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, argv := parseProcArgs2(tc.raw)
			if exe != tc.wantExe || !reflect.DeepEqual(argv, tc.wantArgv) {
				t.Fatalf("got (%q, %q), want (%q, %q)", exe, argv, tc.wantExe, tc.wantArgv)
			}
		})
	}
}

func TestParseProcArgs2CapsArguments(t *testing.T) {
	args := make([]string, maxArgv+10)
	for i := range args {
		args[i] = fmt.Sprintf("a%d", i)
	}
	_, argv := parseProcArgs2(procArgs2(len(args), "/bin/x", 0, args...))
	if len(argv) != maxArgv {
		t.Fatalf("len(argv) = %d, want %d", len(argv), maxArgv)
	}
}

func TestScanDarwinProcessesReadsOwnUsersCommandLines(t *testing.T) {
	const self, euid, other = 900, 501, 0
	node := "/Users/ann/.local/share/clawctl/node-runtime/current/bin/node"
	index := "/Users/ann/.local/share/clawctl/openclaw/current/lib/node_modules/openclaw/dist/index.js"
	list := []darwinProc{
		{pid: 0, uid: 0, comm: "kernel_task"},
		{pid: 1, uid: 0, comm: "launchd"},
		{pid: self, uid: euid, comm: "clawctl-agent"},
		{pid: 3191, uid: euid, comm: "node"},
		{pid: 3200, uid: euid, comm: "zombie"},
		{pid: 4000, uid: other, comm: "codex"},
	}
	for i := 0; i < minPlausibleProcs; i++ {
		list = append(list, darwinProc{pid: 5000 + i, uid: other, comm: "filler"})
	}
	var asked []int
	procargs := func(pid int) ([]byte, error) {
		asked = append(asked, pid)
		switch pid {
		case 3191:
			return procArgs2(5, node, 3, node, index, "gateway", "--port", "18789", "TOKEN=x"), nil
		case 3200:
			return nil, errors.New("invalid argument")
		}
		t.Fatalf("procargs asked for pid %d, which is not the Agent user's", pid)
		return nil, nil
	}

	procs, status := scanDarwinProcesses(list, self, euid, procargs)
	if status != model.ProcessScanComplete {
		t.Fatalf("status = %q, want complete", status)
	}
	if !reflect.DeepEqual(asked, []int{3191, 3200}) {
		t.Fatalf("procargs asked for %v, want only the Agent user's other processes", asked)
	}
	byPID := map[int]procInfo{}
	for _, p := range procs {
		byPID[p.pid] = p
	}
	if _, ok := byPID[0]; ok {
		t.Fatal("kernel_task (pid 0) was kept")
	}
	if _, ok := byPID[self]; ok {
		t.Fatal("the Agent's own process was kept")
	}
	gw := byPID[3191]
	if gw.exe != node || len(gw.argv) != 5 || gw.argv[1] != index {
		t.Fatalf("gateway row = %+v", gw)
	}
	if z := byPID[3200]; z.comm != "zombie" || z.argv != nil {
		t.Fatalf("a process whose arguments could not be read keeps only its name: %+v", z)
	}
	if c := byPID[4000]; c.comm != "codex" || c.argv != nil || c.exe != "" {
		t.Fatalf("another user's process is listed by name only: %+v", c)
	}

	// The OpenClaw gateway is found by its dist/index.js, as on Linux.
	proc, script, running := matchProcess(procs, "openclaw", "")
	if !running || proc.pid != 3191 || script != index {
		t.Fatalf("matchProcess(openclaw) = %+v, %q, %v", proc, script, running)
	}
	// Another user's tool is still found by its short name.
	if proc, _, running := matchProcess(procs, "codex", ""); !running || proc.pid != 4000 {
		t.Fatalf("matchProcess(codex) = %+v, %v", proc, running)
	}
}

func TestScanDarwinProcessesTooFewIsRestricted(t *testing.T) {
	procs, status := scanDarwinProcesses([]darwinProc{{pid: 1, comm: "launchd"}}, 9, 501, nil)
	if status != model.ProcessScanRestricted || len(procs) != 1 {
		t.Fatalf("status = %q, procs = %d", status, len(procs))
	}
}

func TestCString(t *testing.T) {
	if got := cString([]byte("node\x00\x00garbage")); got != "node" {
		t.Fatalf("cString = %q", got)
	}
	if got := cString([]byte("sixteen-chars-xx")); got != "sixteen-chars-xx" {
		t.Fatalf("cString without NUL = %q", got)
	}
}
