//go:build unix

package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

func TestInvalidState(t *testing.T) {
	f := linux(t)
	f.initial()
	must(t, os.Remove(f.inbox))
	original := f.read(f.state)
	invalid := func(data []byte) {
		t.Helper()
		f.put(f.state, data)
		f.run("no_bundle")
		same(t, f.load(), emptyState())
	}
	invalid(bytes.Replace(original, []byte(`"schema":"ai-policy-helper-state/v2",`), nil, 1))
	invalid(append([]byte(`{"extra":true,`), original[1:]...))
	invalid(append(original, bytes.Repeat([]byte(" "), MaxStateBytes+1-len(original))...))
	for name, change := range map[string]func(*helperState){
		"schema": func(s *helperState) { s.Schema = "other" },
		"bundle": func(s *helperState) { s.Bundle = "?" },
		"large bundle": func(s *helperState) {
			s.Bundle = base64.StdEncoding.EncodeToString(make([]byte, aipolicy.MaxBundleBytes+1))
		},
		"floor count": func(s *helperState) {
			for i := range 8 {
				row := s.Floors[0]
				row.MachineID = "other" + strconv.Itoa(i)
				s.Floors = append(s.Floors, row)
			}
		},
		"duplicate floor": func(s *helperState) { s.Floors = append(s.Floors, s.Floors[0]) },
		"machine":         func(s *helperState) { s.Floors[0].MachineID = "-bad" },
		"key":             func(s *helperState) { s.Floors[0].KeyID = "aip1-ABCDEF0123456789" },
		"revision":        func(s *helperState) { s.Floors[0].IssueRevision = 0 },
		"digest":          func(s *helperState) { s.Floors[0].EnvelopeDigest = "" },
		"file":            func(s *helperState) { s.Files[0].FileID = string(aipolicy.FileCodexRequirements) },
		"duplicate file":  func(s *helperState) { s.Files = append(s.Files, s.Files[0]) },
		"authority":       func(s *helperState) { s.Files[0].Authority = "other" },
		"identity":        func(s *helperState) { s.Files[0].Identity = "" },
		"long identity":   func(s *helperState) { s.Files[0].Identity = strings.Repeat("i", 129) },
		"bad identity":    func(s *helperState) { s.Files[0].Identity = "u:\x7f" },
		"keys":            func(s *helperState) { s.Files[0].Owned = []string{"other"} },
		"role keys":       func(s *helperState) { s.Files[1].Owned = s.Files[0].Owned },
		"duplicate keys":  func(s *helperState) { s.Files[0].Owned = []string{"deniedMcpServers", "deniedMcpServers"} },
		"projection":      func(s *helperState) { s.Files[0].ProjectionDigest = "invalid" },
		"backup":          func(s *helperState) { s.Backups[0].FileID = "other" },
		"duplicate slot":  func(s *helperState) { s.Backups = append(s.Backups, s.Backups[0]) },
		"negative slot":   func(s *helperState) { s.Backups[0].Next = -1 },
		"large slot":      func(s *helperState) { s.Backups[0].Next = 5 },
	} {
		t.Run(name, func(t *testing.T) {
			f := linux(t)
			var s helperState
			must(t, aipolicy.DecodeStrict(original, &s))
			change(&s)
			f.put(f.state, encode(t, s))
			f.run("no_bundle")
			same(t, f.load(), emptyState())
		})
	}
}
