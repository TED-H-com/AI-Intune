package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type lab struct {
	log                                io.Writer
	results                            map[string]*row
	current                            *row
	client                             *http.Client
	base, machine                      string
	setupCode, password, secret, token string
	lastStep                           int64
	browser                            *browser
	shutdown                           []func()
	revision                           int
	saved                              []byte
	lastPost                           time.Time
	driftID, unsafeID                  int64
}

func (l *lab) secrets() []string { return []string{l.setupCode, l.password, l.secret, l.token} }
func (l *lab) safe(s string) string {
	for _, key := range l.secrets() {
		if key != "" {
			s = strings.ReplaceAll(s, key, "[redacted]")
		}
	}
	return s
}

func (l *lab) blockDependents(prerequisite string, want func(string) bool) {
	for id, r := range l.results {
		// A successful control alone cannot establish that the deny worked.
		incomplete := r.status == "SKIPPED" || id == "E6" && r.status == "PASS"
		if incomplete && id != "secrets" && (!strings.HasPrefix(id, "E") || want(id)) {
			r.status, r.failure = "BLOCKED", prerequisite+" failed"
		}
	}
}

type object map[string]any

func encode(v any) []byte {
	b, err := json.Marshal(v)
	must(err)
	return b
}

func read(path string) []byte {
	b, err := os.ReadFile(path)
	must(err)
	return b
}
