//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	diskDir       = "/home/sample-agent/lab-disk/"
	quarantineDir = "/home/sample-agent/.local/state/ai-intune/quarantine/"
)

func (l *lab) diskJob(job, resource string) {
	require(job != "", "%s missing job", resource)
	var detail operator.JobDetailResult
	l.wait(resource+" job "+job, func() (bool, string) {
		l.api("jobs/"+job, nil, &detail)
		j := detail.Item
		require(j.JobID == job && j.MachineID == l.machine && j.ResourceID == resource, "unexpected job target for %s", resource)
		return j.TerminalAt != nil, string(j.State)
	})
	if detail.Item.State != "succeeded" {
		for _, v := range detail.Verifications.Items {
			l.fact("%s verification passed=%t", resource, v.Passed)
		}
		require(false, "%s job %s state=%s want succeeded", resource, job, detail.Item.State)
	}
}

func (l *lab) deepReport() string {
	body := object{"id": "lab", "body": store.DefaultDiskPolicy(), "expected_revision": 0, "reason": reason}
	var plan, policy store.DiskPolicyResult
	l.api("disk-ops/policies/preview", body, &plan)
	body["expires_at"], body["preview_digest"] = plan.ExpiresAt, plan.PreviewDigest
	l.login()
	l.api("disk-ops/policies", body, &policy)
	e, ok := scriptcatalog.Lookup("disk-deep-report-v1")
	require(ok, "missing deep report catalog entry")
	script := object{"script_id": e.ID, "script_sha256": e.SHA256, "targets": []string{l.machine}, "reason": reason,
		"args": object{"policy_id": policy.Policy.ID, "policy_digest": policy.Policy.Digest, "max_items": 500}}
	l.preview("script-runs", script)
	l.login()
	var result store.ScriptRunResult
	l.api("script-runs", script, &result)
	require(len(result.JobIDs) == 1, "expected one deep report job")
	job := result.JobIDs[0]
	l.diskJob(job, e.ID)
	var reports struct{ Items []store.DiskReportSummary }
	l.api("disk-ops/reports?machine_id="+l.machine, nil, &reports)
	for _, r := range reports.Items {
		if r.JobID == job {
			return r.ID
		}
	}
	require(false, "no deep report for job %s", job)
	return ""
}

func (l *lab) duplicate(id string) (string, string, string) {
	path := "disk-ops/reports/" + id
	for page := 0; page < 5; page++ {
		var report store.DiskReportPage
		l.api(path, nil, &report)
		require(report.MachineID == l.machine && report.ID == id, "unexpected disk report")
		for _, item := range report.Items {
			if item.Category != "duplicate-archives" || item.SuggestedAction != "quarantine" || !item.Reversible {
				continue
			}
			base := filepath.Base(item.DisplayPath)
			if base == "lab-a.tar.gz" || base == "lab-b.tar.gz" {
				l.fact("report=%s duplicate=%s item=%s", id, base, item.ID)
				return report.Digest, item.ID, diskDir + base
			}
		}
		if report.NextCursor == "" {
			break
		}
		path = "disk-ops/reports/" + id + "?cursor=" + report.NextCursor
	}
	require(false, "deep report %s missing reversible duplicate", id)
	return "", "", ""
}

// quarantine previews, approves and applies a quarantine of the selected items
// and waits for its job. It returns the manifest and the job.
func (l *lab) quarantine(req object) (string, string) {
	var plan store.DiskActionPreview
	l.login()
	l.api("disk-ops/actions/preview", req, &plan)
	require(plan.Approval.ID != "" && plan.ManifestID != "", "missing quarantine approval")
	var review, applied store.OpsApprovalDecisionResult
	l.login()
	l.api("disk-ops/actions/decide", object{"id": plan.Approval.ID, "decision": "approved", "reason": reason}, &review)
	require(review.Request.PreviewDigest != "" && review.Request.ID == plan.Approval.ID, "unbound decision")
	l.login()
	l.api("disk-ops/actions/decide", review.Request, &applied)
	l.diskJob(applied.Approval.JobID, "disk-approved-quarantine-v1")
	return plan.ManifestID, applied.Approval.JobID
}

// e9 approves the quarantine of a duplicate archive. The agent runs the job as
// its own user, which cannot read other users' open files under /proc, so the
// job skips the item with holder_visibility_incomplete and leaves it in place.
func (l *lab) e9() {
	command("runuser", "-u", "sample-agent", "--", "bash", "-ec", `
cd /home/sample-agent
mkdir lab-disk
cd lab-disk
printf 'sample-host-1\n' > sample
tar -czf lab-a.tar.gz sample
cp lab-a.tar.gz lab-b.tar.gz
`)
	report := l.deepReport()
	digest, item, path := l.duplicate(report)
	before, data := info(path), read(path)
	manifest, job := l.quarantine(object{"report_id": report, "report_digest": digest, "action": "quarantine", "item_ids": []string{item}, "reason": reason})
	var result struct {
		Schema string
		Items  []struct {
			ManifestID string `json:"manifest_id"`
			ItemID     string `json:"item_id"`
			Status     string
			Reason     string
		}
		QuarantinedBytes int64 `json:"quarantined_bytes"`
	}
	must(json.Unmarshal(read(quarantineDir+"result-"+job+".json"), &result))
	skipped := result.Schema == "disk-action-result/v1" && result.QuarantinedBytes == 0 && len(result.Items) == 1 &&
		result.Items[0].ManifestID == manifest && result.Items[0].ItemID == item &&
		result.Items[0].Status == "skipped" && result.Items[0].Reason == "holder_visibility_incomplete"
	l.check(skipped, "quarantine result is not one item skipped with holder_visibility_incomplete")
	same := os.SameFile(before, info(path)) && bytes.Equal(data, read(path))
	l.check(same, "approved item moved or changed")
	l.check(absent(fmt.Sprintf("%s%x.data", quarantineDir, sha256.Sum256([]byte(manifest+"\x00"+item)))), "quarantine holds the skipped item")
	var listing struct{ Items []store.DiskQuarantineItem }
	l.api("disk-ops/quarantine/"+l.machine, nil, &listing)
	listed := false
	for _, entry := range listing.Items {
		listed = listed || entry.ManifestID == manifest && entry.ItemID == item
	}
	l.check(!listed, "quarantine list shows the skipped item")
	l.login()
	var refused struct{ Code string }
	must(json.Unmarshal(l.request(operatorPath+"disk-ops/restores/preview", nil, object{"quarantine_id": manifest, "machine_id": l.machine, "item_ids": []string{item}, "reason": reason}, 412), &refused))
	l.check(refused.Code == "PRECONDITION_FAILED", "restore preview code %s want PRECONDITION_FAILED", refused.Code)
	l.fact("skipped=%t in place=%t listed=%t restore preview=%s", skipped, same, listed, refused.Code)
}
