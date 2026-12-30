//go:build linux

// Command lab runs inside the disposable Debian guest created by test-ai-policy-lab.sh.
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

func main() {
	only := flag.String("only", "", "comma-separated scenarios, for example E2,E3")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	os.Exit(run(*only))
}

func run(only string) int {
	ids := strings.Fields("Setup Join Role Helper E7 E8 E1 E14 E6 E2 E3 E12 E13 E4 E5 E11 E9 E10 secrets")
	l := &lab{results: map[string]*row{}, setupCode: rand.Text(), password: rand.Text()}
	var rows []*row
	for _, id := range ids {
		r := &row{id: id, status: "SKIPPED"}
		rows = append(rows, r)
		l.results[id] = r
	}
	l.results["E10"].status = "CI"
	selected := map[string]bool{}
	if only != "" {
		for _, id := range strings.Split(only, ",") {
			if l.results[id] == nil || !strings.HasPrefix(id, "E") {
				fmt.Fprintln(os.Stderr, "expected --only E1,E2,...")
				return 2
			}
			selected[id] = true
		}
	}
	if _, err := os.Stat("/acceptance/out"); err != nil {
		fmt.Fprintln(os.Stderr, "run in the lab guest")
		return 2
	}
	f, err := os.Create("out/lab.log")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer f.Close()
	l.log = io.MultiWriter(os.Stdout, f)
	l.scenarios(func(id string) bool { return only == "" || selected[id] })
	for i := len(l.shutdown) - 1; i >= 0; i-- {
		l.shutdown[i]()
	}
	for _, unit := range []string{"clawctl-agent", "clawctl-policy-helper"} {
		l.step("secrets", func() {
			data := command("journalctl", "--no-pager", "-u", unit)
			l.export(unit+".log", data)
		})
	}
	l.step("secrets", func() {
		must(scanSecrets("out", l.secrets()))
		l.fact("artifact tree and both journals scanned")
	})
	return table(l.log, rows)
}

func (l *lab) export(name string, data []byte) {
	clean := l.safe(string(data))
	l.check(clean == string(data), "credential detected in %s", name)
	must(os.WriteFile("out/"+name, []byte(clean), 0600))
}

func (l *lab) scenarios(want func(string) bool) {
	var controlRan bool
	for _, s := range []struct {
		id string
		f  func()
	}{
		{"Setup", l.setup}, {"Join", l.join}, {"Role", l.role}, {"Helper", l.install},
	} {
		if s.id == "Role" && want("E6") {
			controlRan = l.step("E6", l.control)
		}
		l.step(s.id, s.f)
		if l.current.status == "FAIL" {
			l.blockDependents(s.id, want)
			return
		}
	}
	rateStarted := want("E7") && l.step("E7", l.e7)
	if want("E8") {
		l.step("E8", l.e8)
	}
	if want("E1") {
		l.step("E1", l.e1)
	}
	if want("E14") {
		l.step("E14", l.e14)
	}
	if controlRan {
		l.step("E6", l.canary)
	}
	l.fileScenarios(want)
	if want("E9") {
		l.step("E9", l.e9)
	}
	if rateStarted {
		l.step("E7", l.recoverRate)
	}
	if want("E2") {
		l.step("E2", func() { l.cleared(driftCode, l.driftID) })
	}
	if want("E4") && l.results["E4"].status != "BLOCKED" {
		l.step("E4", func() { l.cleared(unsafeCode, l.unsafeID) })
	}
}

func command(name string, args ...string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := processenv.CommandContext(ctx, name, args...)
	if name == "runuser" && len(args) > 1 && args[0] == "-u" {
		cmd.Dir = "/home/" + args[1]
	}
	cmd.WaitDelay = 2 * time.Second
	b, err := cmd.Output()
	require(ctx.Err() == nil, "%s timed out after 60s", name)
	require(err == nil, "%s: %v", name, err)
	return b
}
