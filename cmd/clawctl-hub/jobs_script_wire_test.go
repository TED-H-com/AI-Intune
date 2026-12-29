package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Every catalog script, stored with its approved mode, reaches the Agent in a
// shape the Agent check accepts: disk scripts exactly as stored, with their
// execution_mode, other scripts without it.
func TestNextJobDeliversScriptSpecsTheAgentAccepts(t *testing.T) {
	for _, e := range scriptcatalog.List() {
		t.Run(e.ID, func(t *testing.T) {
			f := newJobsFixture(t, "example-device")
			stored := scriptcatalog.Spec{Kind: scriptcatalog.Kind, ExecutionMode: e.Mode, ScriptID: e.ID, ScriptSHA256: e.SHA256, Args: json.RawMessage(`{}`)}
			if scriptcatalog.IsDisk(e.ID) {
				stored.Policy = mustDiskOpsJSON(t, store.DefaultDiskPolicy())
			}
			spec := mustDiskOpsJSON(t, stored)
			irreversible := e.ID == "disk-approved-delete-v1" || e.ID == "disk-quarantine-expire-v1"
			now := jobsTestNow.Format(time.RFC3339Nano)
			if _, err := f.store.DB().Exec(`INSERT INTO desired_state VALUES ('desired-wire','machine',?,'script_v1',?,1,?,?,'fixture')`, f.machine.id, e.ID, string(spec), now); err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.DB().Exec(`INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,execution_timeout,artifact_digest,irreversible,created_at) VALUES ('job-wire',?,'desired-wire',1,?,?,?,?,?)`,
				f.machine.id, deploy.NotStarted, e.DefaultTimeout, "sha256:"+scriptcatalog.Digest(spec), irreversible, now); err != nil {
				t.Fatal(err)
			}
			rec := requestJobAPI(t, f.mux, http.MethodGet, "/v1/jobs/next", f.machine.token, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("next job status=%d body=%s", rec.Code, rec.Body.String())
			}
			var wire model.JobResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			if wire.JobID != "job-wire" || wire.ArtifactDigest != "sha256:"+scriptcatalog.Digest(wire.Spec) {
				t.Fatalf("delivered job identity or digest mismatch: %+v", wire)
			}
			got, _, ok := scriptcatalog.CheckAgentJob(scriptcatalog.AgentJob{ResourceKind: wire.ResourceKind, ResourceID: wire.ResourceID, Spec: wire.Spec, ExecutionTimeout: wire.ExecutionTimeout, Irreversible: wire.Irreversible}, "linux")
			if !ok {
				t.Fatalf("Agent refuses the delivered spec %s", wire.Spec)
			}
			if scriptcatalog.IsDisk(e.ID) {
				if got.ExecutionMode != e.Mode || !bytes.Equal(wire.Spec, spec) {
					t.Fatalf("disk spec changed on delivery: stored %s delivered %s", spec, wire.Spec)
				}
			} else if got.ExecutionMode != "" {
				t.Fatalf("non-disk spec delivered with execution_mode: %s", wire.Spec)
			}
		})
	}
}
