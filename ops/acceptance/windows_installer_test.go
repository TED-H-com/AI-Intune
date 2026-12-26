package main

import (
	"os"
	"strings"
	"testing"
)

func TestSchedulerCheckAcceptsOnlyTheTaskThatRunsWithoutSignIn(t *testing.T) {
	for _, tc := range []struct {
		path string
		err  string
	}{
		{path: "../clawctl-agent.task.xml"},
		{path: "testdata/clawctl-agent-console.task.xml", err: `logon type is "InteractiveToken"`},
		{path: "testdata/clawctl-agent-logon.task.xml", err: `logon type is "InteractiveToken"`},
	} {
		body, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		task, err := windowsScheduler{XML: string(body)}.task()
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		err = task.runsWithoutSignIn()
		if tc.err == "" && err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Fatalf("%s: error %v, want %q", tc.path, err, tc.err)
		}
	}
}
