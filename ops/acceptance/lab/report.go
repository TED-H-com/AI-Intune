package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const timeout = 6 * time.Minute

type row struct {
	id, status, failure string
	elapsed             time.Duration
}

func table(w io.Writer, rows []*row) int {
	code := 0
	fmt.Fprintf(w, "%-10s %-8s %8s  %s\n", "Scenario", "Result", "Seconds", "First failure")
	for _, r := range rows {
		fmt.Fprintf(w, "%-10s %-8s %8.1f  %s\n", r.id, r.status, r.elapsed.Seconds(), r.failure)
		if r.status == "FAIL" || r.status == "BLOCKED" {
			code = 1
		}
	}
	return code
}

// Never include a matched value in diagnostics, even on a failed scan.
func scanSecrets(root string, secrets []string) error {
	var hits []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected artifact type in %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, s := range secrets {
			if s != "" && bytes.Contains(data, []byte(s)) {
				hits = append(hits, path)
				break
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(hits) > 0 {
		return fmt.Errorf("credential found in %s", strings.Join(hits, ", "))
	}
	return nil
}

func (l *lab) fact(format string, args ...any) {
	fmt.Fprintf(l.log, "lab: %s %s\n", l.current.id, l.safe(fmt.Sprintf(format, args...)))
}

func (l *lab) check(ok bool, format string, args ...any) {
	if ok {
		return
	}
	reason := l.safe(fmt.Sprintf(format, args...))
	l.fact("FAIL %s", reason)
	r := l.current
	if r.status != "FAIL" {
		r.status = "FAIL"
		r.failure = reason
	}
}

// A step failure unwinds only its scenario, including any deferred cleanup.
// Checks use check instead so independent actions can still collect evidence.
type stepFailure string

func require(ok bool, format string, args ...any) {
	if !ok {
		panic(stepFailure(fmt.Sprintf(format, args...)))
	}
}

func must(err error) {
	if err != nil {
		panic(stepFailure(err.Error()))
	}
}

func (l *lab) step(id string, f func()) (completed bool) {
	r := l.results[id]
	l.current = r
	if r.status == "SKIPPED" {
		r.status = "PASS"
	}
	start := time.Now()
	defer func() {
		r.elapsed += time.Since(start)
		if e := recover(); e != nil {
			failure, ok := e.(stepFailure)
			if !ok {
				panic(e)
			}
			l.check(false, "%s", failure)
		}
	}()
	f()
	return true
}

func (l *lab) wait(what string, probe func() (bool, string)) {
	require(l.poll(what, time.Now().Add(timeout), 3*time.Second, probe), "timeout waiting for %s", what)
}

func (l *lab) poll(what string, deadline time.Time, interval time.Duration, probe func() (bool, string)) bool {
	l.fact("waiting for %s until %s", what, deadline.UTC().Format(time.RFC3339))
	last := ""
	for {
		ok, observed := probe()
		remaining := time.Until(deadline)
		if ok || observed != last || remaining <= 0 {
			l.fact("%s last=%s", what, observed)
		}
		if ok || remaining <= 0 {
			return ok
		}
		last = observed
		time.Sleep(min(interval, remaining))
	}
}
