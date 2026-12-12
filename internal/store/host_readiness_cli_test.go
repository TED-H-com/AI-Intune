package store

import (
	"strings"
	"testing"
	"time"

	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// A fresh machine reports every AI CLI signed out because none is installed.
// Only a CLI that its profile installs, or that the fleet expects, can fail.
func TestHostChecklistFailsOnlyAssignedCLISignIns(t *testing.T) {
	f := newAssignmentFleet(t)
	claude := storedCatalogManifest("claude-code", "2.0.0", strings.Repeat("3", 64), appcatalog.KindApp)
	record, err := f.store.PublishCatalogManifest(claude, "operator:test")
	if err != nil {
		t.Fatal(err)
	}
	f.digests["claude-code@2.0.0"] = record.Digest
	id := f.machine("fresh")
	now := time.Now().UTC().Truncate(time.Second)
	config, err := f.store.EffectiveReadinessConfig(id)
	if err != nil {
		t.Fatal(err)
	}
	no := false
	facts := &model.ReadinessFacts{Config: config, SignedIn: map[string]*bool{"claude": &no, "codex": &no, "grok": &no, "agy": &no}}
	if err := f.store.RecordObservation(id, model.ObservationBatch{MeasuredAt: now, Readiness: facts}, now); err != nil {
		t.Fatal(err)
	}
	signIns := func() map[string]ReadinessItem {
		t.Helper()
		checklist, err := f.store.HostChecklist(id, now)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]ReadinessItem{}
		for _, item := range checklist.Items {
			if name, ok := strings.CutPrefix(item.Key, "signin:"); ok {
				out[name] = item
			}
		}
		return out
	}
	want := func(items map[string]ReadinessItem, name, status, bucket string) {
		t.Helper()
		if item := items[name]; item.Status != status || item.Bucket != bucket {
			t.Errorf("%s sign-in: status=%q bucket=%q, want %q in %q", name, item.Status, item.Bucket, status, bucket)
		}
	}
	items := signIns()
	if len(items) != 4 {
		t.Fatalf("sign-in items: %+v", items)
	}
	for _, name := range []string{"claude", "codex", "grok", "agy"} {
		want(items, name, "not_assigned", "done")
	}

	ref := appcatalog.PackageRef{PackageID: "claude-code", Version: "2.0.0"}
	f.assign(id, "ai-clis", 1, f.profile("ai-clis", 1, ref), now, ref)
	items = signIns()
	want(items, "claude", "fail", "needs_you")
	want(items, "codex", "not_assigned", "done")

	if err := f.store.SaveFleetReadinessProfile(model.FleetReadinessProfile{ExpectedCLIs: []string{"codex"}}); err != nil {
		t.Fatal(err)
	}
	if facts.Config, err = f.store.EffectiveReadinessConfig(id); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordObservation(id, model.ObservationBatch{MeasuredAt: now.Add(time.Second), Readiness: facts}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	items = signIns()
	if len(items) != 1 {
		t.Fatalf("fleet expects only codex: %+v", items)
	}
	want(items, "codex", "fail", "needs_you")
}
