package operatorclient

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestIdentityDecisionValidation(t *testing.T) {
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	text := func(s string) operator.EvidenceText {
		return operator.EvidenceText{Text: s, Bytes: len(s), MaxBytes: 256, Issues: []string{}}
	}
	for _, name := range []string{"valid", "inactive registry", "inactive kept", "active count", "future", "missing actor", "unexplained inactive", "wrong decision"} {
		t.Run(name, func(t *testing.T) {
			d := operator.MachineDetailResult{EvaluatedAt: at, Disclosure: operator.MachineDetailDisclosure{IdentityHintLimit: 100, MaxTextBytes: 4096},
				Judgement: operator.MachineJudgement{State: "Online"},
				IdentityHints: operator.MachineIdentityHintPage{Total: 2, ActiveCount: 1,
					Decision: &operator.MachineIdentityDecision{KeptHint: text("a"), Actor: text("sample-operator"), DecidedAt: at},
					Items: []operator.MachineIdentityHint{
						{Hint: text("a"), RegistryDeclared: true, Active: true, ObservationCount: 1, FirstSeenAt: &at, LastSeenAt: &at},
						{Hint: text("b"), ObservationCount: 1, FirstSeenAt: &at, LastSeenAt: &at},
					}}}
			p := &d.IdentityHints
			switch name {
			case "inactive registry":
				p.Items[0].RegistryDeclared = false
				p.Items[1].RegistryDeclared = true
			case "inactive kept":
				p.Items[0].RegistryDeclared = false
				p.Items[0].Active = false
				p.Items[1].Active = true
			case "active count":
				p.ActiveCount = 2
			case "future":
				p.Decision.DecidedAt = at.Add(time.Minute)
			case "missing actor":
				p.Decision.Actor = text("")
			case "unexplained inactive":
				p.Decision = nil
			case "wrong decision":
				p.Decision.KeptHint = text("c")
			}
			if err := validateMachineIdentityHints(d); (err == nil) != (name == "valid") {
				t.Fatalf("validation: %v", err)
			}
		})
	}
}

func TestIdentityClientRefusesContradictions(t *testing.T) {
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"valid", "wrong choice", "duplicate", "interval", "inactive registry", "conflict", "replay", "wrong receipt"} {
		t.Run(name, func(t *testing.T) {
			digest := "sha256:" + strings.Repeat("a", 64)
			p := operator.MachineIdentityPreviewResult{MachineID: "sample-device", DisplayName: "sample-host-1", PreviewedAt: at, KeptHint: "b", PreviewDigest: digest, ConflictEnds: true, OtherReportRestoresConflict: true, Hints: []store.IdentityPreviewHint{
				{Hint: "b", FirstSeen: &at, LastSeen: &at, ReportCount: 1, Active: true},
				{Hint: "a", FromRegistry: true, Active: true},
			}}
			result := operator.MachineIdentityResult{MachineID: p.MachineID, DisplayName: p.DisplayName, PreviewDigest: digest, IdentityDecision: store.IdentityDecision{KeptHint: "b", Actor: "sample-operator", DecidedAt: at}}
			switch name {
			case "wrong choice":
				p.KeptHint = "a"
			case "duplicate":
				p.Hints[1].Hint = "b"
			case "interval":
				p.Hints[0].FirstSeen = nil
			case "inactive registry":
				p.Hints[1].Active = false
			case "conflict":
				p.OtherReportRestoresConflict = false
			case "replay":
				result.Replayed = true
			case "wrong receipt":
				result.KeptHint = "a"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					writeRenameClientJSON(t, w, p)
					return
				}
				writeRenameClientJSON(t, w, result)
			}))
			defer server.Close()
			c := operatorClientForServer(t, server)
			_, err := c.PreviewMachineIdentity(t.Context(), p.MachineID, operator.MachineIdentityPreviewInput{KeptHint: "b"})
			if name != "valid" && name != "replay" && name != "wrong receipt" {
				if err == nil {
					t.Fatal("contradictory preview accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.PutMachineIdentity(t.Context(), p.MachineID, "sample-request", operator.MachineIdentityInput{KeptHint: "b", ConfirmDisplayName: p.DisplayName, Reason: "Rebuilt", PreviewDigest: digest})
			if (err == nil) != (name == "valid") {
				t.Fatalf("receipt validation: %v", err)
			}
		})
	}
}
