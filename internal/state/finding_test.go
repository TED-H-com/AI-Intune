package state

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFindingCodesAtSource(t *testing.T) {
	set := token.NewFileSet()
	for _, name := range productionStateFiles(t) {
		f, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			var code ast.Expr
			switch x := n.(type) {
			case *ast.CompositeLit:
				id, ok := x.Type.(*ast.Ident)
				if !ok || id.Name != "Finding" {
					return true
				}
				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok && kv.Key.(*ast.Ident).Name == "Code" {
						code = kv.Value
					}
				}
				if id, ok := code.(*ast.Ident); ok && id.Name == "code" {
					return true
				}
			case *ast.CallExpr:
				id, ok := x.Fun.(*ast.Ident)
				if !ok || id.Name != "add" {
					return true
				}
				if len(x.Args) == 6 {
					code = x.Args[1]
				}
			default:
				return true
			}
			var value string
			if lit, ok := code.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				value, _ = strconv.Unquote(lit.Value)
			}
			if strings.TrimSpace(value) == "" {
				t.Errorf("%s: missing finding code", set.Position(n.Pos()))
			}
			return true
		})
	}
}

func TestFindingCodesAndSubjects(t *testing.T) {
	check := func(f Facts, keys ...string) {
		t.Helper()
		got := map[string]bool{}
		for _, v := range Derive(f).Findings {
			if v.Code == "" {
				t.Errorf("no code for %s", v.Kind)
			}
			if !v.Advisory {
				got[v.Key()] = true
			}
		}
		if len(got) != len(keys) {
			t.Errorf("got %v, want %v", got, keys)
		}
		for _, k := range keys {
			if !got[k] {
				t.Errorf("missing %q", k)
			}
		}
	}
	check(healthy())
	for _, events := range []*EventFact{
		{Measured: true, Err: "unreadable"},
		{Measured: true, Declared: []EventCount{{Type: "failed", Count: 1}}},
		{Measured: true, Undeclared: []EventCount{{Type: "other", Count: 1}}, Malformed: 1},
	} {
		f := baseFacts(now)
		a := freshArtifact(now, events)
		a.Unit, a.Artifact = "worker", "output"
		f.Artifacts = []ArtifactFact{a}
		if events.Err != "" || len(events.Declared) > 0 {
			check(f, "workload|workload.events|worker\x1foutput")
		} else {
			check(f)
		}
	}
	check(Facts{Conflict: true}, "agent|identity.conflict|")
	check(Facts{Now: now}, "reachability|reachability.never-reported|")
	check(Facts{Now: now, EverCheckedIn: true}, "reachability|reachability.unreachable|")
	f := healthy()
	f.AgentRestarts1h = CrashLoopRestarts
	f.BootIDChanges1h = CrashLoopBootIDs
	f.RecentOOMKills = 1
	f.HasObservation = false
	f.ClockSkew = time.Hour
	f.Artifacts = []ArtifactFact{{Unit: "worker", Artifact: "output", Checked: true, Events: &EventFact{Measured: true, Declared: []EventCount{{Type: "failed", Count: 1}}, Malformed: 1}}}
	check(f, "agent|agent.restart-loop|", "machine|machine.reboot-loop|", "memory|memory.oom|", "agent|agent.observation-stale|", "workload|workload.artifact|worker\x1foutput", "workload|workload.events|worker\x1foutput")
	for _, scan := range []string{"complete", "restricted", "unavailable", "unknown"} {
		f := healthy()
		f.OpenClawRunning = false
		f.OpenClawProcessScan = scan
		check(f, "workload|workload.openclaw|")
	}
	for _, signal := range []bool{true, false} {
		f := healthy()
		f.HasTaskSignal = signal
		f.LastTaskEnded = now.Add(-2 * SilentFailure)
		check(f, "workload|workload.task-signal|")
	}
	for _, free := range []int64{0, 50 << 30, 120 << 30} {
		f := healthy()
		f.DiskFreeBytes = free
		check(f, "disk|disk.space|")
	}
	for _, status := range []string{"expired", "expires_soon", "failed", "unknown"} {
		f := healthy()
		f.Credentials = []CredFact{{Provider: "sample", Status: status, Source: "agy"}}
		check(f, "credential|credential.health|sample")
	}
	f = healthy()
	f.AIPolicy = &AIPolicyFacts{EnvelopeRejected: "key_mismatch"}
	check(f, "config|config.ai-policy-rejected|envelope")
	f.AIPolicy = &AIPolicyFacts{Managed: true, Files: []AIFileFacts{{FileID: "claude-code/managed-settings", PathState: "symlink"}}}
	check(f, "config|config.ai-file-unsafe|claude-code/managed-settings")
	f.AIPolicy = &AIPolicyFacts{Managed: true, Files: []AIFileFacts{{FileID: "clawctl/ai-role", Result: "write_failed"}}}
	check(f, "config|config.ai-file-unreadable|clawctl/ai-role")
	f.AIPolicy = &AIPolicyFacts{Files: []AIFileFacts{{FileID: "codex/requirements", Secret: "found", Token: "0123456789ab"}}}
	check(f, "config|config.ai-file-secret|codex/requirements@0123456789ab")
}

func TestFindingRestartFamily(t *testing.T) {
	for _, restarts := range []int{0, 5} {
		f := healthy()
		f.AgentRestarts1h, f.AgentUnitSeen, f.AgentNRestarts = CrashLoopRestarts, true, restarts
		found := false
		for _, v := range Derive(f).Findings {
			if v.Key() == "agent|agent.restart-loop|" && v.Advisory == (restarts == 0) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing restart finding for system restart count %d", restarts)
		}
	}
}
