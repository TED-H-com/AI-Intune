package operatorclient

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func removalClientDigest() string { return "sha256:" + strings.Repeat("d", 64) }

func removalClientPreview() PackageRemovalPreview {
	return PackageRemovalPreview{PackageID: "claude-code", PackageTitle: "Claude Code", ScopeType: "channel", ScopeID: "stable",
		Devices: []store.PackageRemovalDevice{
			{MachineID: "machine-1", DisplayName: "cnode-1", Outcome: store.PackageRemovalRemove,
				Detail: "AI-Intune removes its copy.", Release: "2.1.278"},
			{MachineID: "machine-2", DisplayName: "cnode-2", Outcome: store.PackageRemovalAlreadyAbsent,
				Detail: "AI-Intune's copy is already gone."},
			{MachineID: "machine-3", DisplayName: "cnode-3", Outcome: store.PackageRemovalRefused,
				Refusal: store.PackageRemovalRefusedJobPending, Detail: "A job is already waiting."},
		},
		Removing: 1, AlreadyAbsent: 1, Refused: 1,
		PreviewedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), PreviewDigest: removalClientDigest()}
}

func removalClientResult() PackageRemovalResult {
	return PackageRemovalResult{PackageID: "claude-code", PackageTitle: "Claude Code", ScopeType: "channel", ScopeID: "stable",
		Devices: []store.PackageRemovalResultDevice{
			{MachineID: "machine-1", DisplayName: "cnode-1", Outcome: store.PackageRemovalRemove,
				DesiredID: "desired-1", Revision: 1, JobID: "job-1"},
			{MachineID: "machine-2", DisplayName: "cnode-2", Outcome: store.PackageRemovalAlreadyAbsent,
				DesiredID: "desired-2", Revision: 1},
		},
		Refused: 1, AppliedAt: time.Date(2026, 12, 15, 9, 1, 0, 0, time.UTC), PreviewDigest: removalClientDigest()}
}

func TestPackageRemovalClientPreviewsAppliesAndReplays(t *testing.T) {
	var applies atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" || r.UserAgent() != UserAgent || r.URL.RawQuery != "" ||
			r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unsafe request=%s %s headers=%v", r.Method, r.URL.String(), r.Header)
		}
		raw, _ := io.ReadAll(r.Body)
		reply := func(status int, value any) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if status == http.StatusOK && r.Header.Get("Idempotency-Key") != "" {
				w.Header().Set("Idempotency-Replayed", "true")
			}
			w.WriteHeader(status)
			writeRenameClientJSON(t, w, value)
		}
		switch r.URL.Path {
		case "/v1/operator/packages/claude-code/removal-preview":
			if string(raw) != `{"scope_type":"channel","scope_id":"stable"}` || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("preview headers=%v body=%s", r.Header, raw)
			}
			reply(http.StatusOK, removalClientPreview())
		case "/v1/operator/packages/claude-code/removals":
			if r.Header.Get("Idempotency-Key") != "remove-key" || string(raw) !=
				`{"scope_type":"channel","scope_id":"stable","preview_digest":"`+removalClientDigest()+`","reason":"moving to another tool"}` {
				t.Errorf("apply headers=%v body=%s", r.Header, raw)
			}
			result := removalClientResult()
			if applies.Add(1) > 1 {
				result.Replayed = true
				reply(http.StatusOK, result)
				return
			}
			reply(http.StatusCreated, result)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	preview, err := client.PreviewPackageRemoval(t.Context(), "claude-code", "channel", "stable")
	if err != nil || preview.Removing != 1 || len(preview.Devices) != 3 {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	request := PackageRemovalRequest{ScopeType: "channel", ScopeID: "stable", PreviewDigest: preview.PreviewDigest,
		Reason: "moving to another tool"}
	fresh, err := client.RemovePackage(t.Context(), "claude-code", "remove-key", request)
	if err != nil || fresh.Replayed || fresh.Devices[0].JobID != "job-1" {
		t.Fatalf("apply=%+v err=%v", fresh, err)
	}
	replay, err := client.RemovePackage(t.Context(), "claude-code", "remove-key", request)
	if err != nil || !replay.Replayed {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestPackageRemovalClientRefusesIncompleteRequestsBeforeSending(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.NotFound(w, nil)
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	good := PackageRemovalRequest{ScopeType: "machine", ScopeID: "machine-1", PreviewDigest: removalClientDigest(), Reason: "x"}
	edit := func(change func(*PackageRemovalRequest)) PackageRemovalRequest {
		value := good
		change(&value)
		return value
	}
	for name, call := range map[string]func() error{
		"preview with fleet scope": func() error {
			_, err := client.PreviewPackageRemoval(t.Context(), "claude-code", "fleet", "all")
			return err
		},
		"preview without scope ID": func() error {
			_, err := client.PreviewPackageRemoval(t.Context(), "claude-code", "machine", " ")
			return err
		},
		"preview with slash in package": func() error {
			_, err := client.PreviewPackageRemoval(t.Context(), "../claude-code", "machine", "machine-1")
			return err
		},
		"apply without digest": func() error {
			_, err := client.RemovePackage(t.Context(), "claude-code", "k", edit(func(v *PackageRemovalRequest) { v.PreviewDigest = "" }))
			return err
		},
		"apply without reason": func() error {
			_, err := client.RemovePackage(t.Context(), "claude-code", "k", edit(func(v *PackageRemovalRequest) { v.Reason = "" }))
			return err
		},
		"apply without key": func() error {
			_, err := client.RemovePackage(t.Context(), "claude-code", "", good)
			return err
		},
		"apply with long key": func() error {
			_, err := client.RemovePackage(t.Context(), "claude-code", strings.Repeat("k", 201), good)
			return err
		},
		"apply with dot package": func() error {
			_, err := client.RemovePackage(t.Context(), "..", "k", good)
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s was sent", name)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("incomplete requests reached the Hub %d times", calls.Load())
	}
}

func TestPackageRemovalClientRejectsContradictoryResponses(t *testing.T) {
	type answer struct {
		status   int
		replayed bool
		value    any
	}
	previewWith := func(edit func(*PackageRemovalPreview)) any {
		value := removalClientPreview()
		edit(&value)
		return value
	}
	resultWith := func(edit func(*PackageRemovalResult)) any {
		value := removalClientResult()
		edit(&value)
		return value
	}
	for name, response := range map[string]answer{
		"preview for another package": {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) { v.PackageID = "codex" })},
		"preview for another scope":   {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) { v.ScopeID = "beta" })},
		"preview counts disagree":     {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) { v.Removing = 2 })},
		"refused without reason": {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) {
			v.Devices[2].Refusal = ""
		})},
		"removal with a refusal": {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) {
			v.Devices[0].Refusal = store.PackageRemovalRefusedJobPending
		})},
		"unknown outcome":     {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) { v.Devices[0].Outcome = "wipe" })},
		"local time":          {http.StatusOK, false, previewWith(func(v *PackageRemovalPreview) { v.PreviewedAt = v.PreviewedAt.In(time.FixedZone("", 8*3600)) })},
		"preview created":     {http.StatusCreated, false, removalClientPreview()},
		"preview extra field": {http.StatusOK, false, map[string]any{"package_id": "claude-code", "agent_token": "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(response.status)
				writeRenameClientJSON(t, w, response.value)
			}))
			defer server.Close()
			if _, err := operatorClientForServer(t, server).PreviewPackageRemoval(t.Context(), "claude-code", "channel", "stable"); err == nil {
				t.Fatal("contradictory preview was accepted")
			}
		})
	}
	request := PackageRemovalRequest{ScopeType: "channel", ScopeID: "stable", PreviewDigest: removalClientDigest(), Reason: "x"}
	for name, response := range map[string]answer{
		"result for another package": {http.StatusCreated, false, resultWith(func(v *PackageRemovalResult) { v.PackageID = "codex" })},
		"result with another digest": {http.StatusCreated, false, resultWith(func(v *PackageRemovalResult) {
			v.PreviewDigest = "sha256:" + strings.Repeat("e", 64)
		})},
		"result with no devices":  {http.StatusCreated, false, resultWith(func(v *PackageRemovalResult) { v.Devices = nil })},
		"removal without job":     {http.StatusCreated, false, resultWith(func(v *PackageRemovalResult) { v.Devices[0].JobID = "" })},
		"already absent with job": {http.StatusCreated, false, resultWith(func(v *PackageRemovalResult) { v.Devices[1].JobID = "job-2" })},
		"refused device in result": {http.StatusCreated, false, resultWith(func(v *PackageRemovalResult) {
			v.Devices[1].Outcome = store.PackageRemovalRefused
		})},
		"replay without header": {http.StatusOK, false, resultWith(func(v *PackageRemovalResult) { v.Replayed = true })},
		"created but replayed":  {http.StatusCreated, true, resultWith(func(v *PackageRemovalResult) { v.Replayed = true })},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				if response.replayed {
					w.Header().Set("Idempotency-Replayed", "true")
				}
				w.WriteHeader(response.status)
				writeRenameClientJSON(t, w, response.value)
			}))
			defer server.Close()
			if _, err := operatorClientForServer(t, server).RemovePackage(t.Context(), "claude-code", "k", request); err == nil {
				t.Fatal("contradictory result was accepted")
			}
		})
	}
}
