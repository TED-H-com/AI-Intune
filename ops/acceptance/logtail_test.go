package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLogTailKeepsTheLastLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, []byte("one\r\ntwo\r\nthree\r\nfour\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := logTail(path, 2), []string{"three", "four"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("logTail = %q, want %q", got, want)
	}
	if got := logTail(path, 10); len(got) != 4 || got[0] != "one" {
		t.Fatalf("logTail of a short log = %q", got)
	}
	if got := logTail(filepath.Join(t.TempDir(), "missing.log"), 5); got != nil {
		t.Fatalf("logTail of a missing log = %q", got)
	}
}
