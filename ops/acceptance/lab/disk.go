//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const diskDir = "/home/sample-agent/lab-disk/"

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

func (l *lab) decide(path string, req object, script string) string {
	var plan store.DiskActionPreview
	l.login()
	l.api("disk-ops/"+path+"/preview", req, &plan)
	require(plan.Approval.ID != "" && plan.ManifestID != "", "missing %s approval", path)
	var review, applied store.OpsApprovalDecisionResult
	l.login()
	l.api("disk-ops/actions/decide", object{"id": plan.Approval.ID, "decision": "approved", "reason": reason}, &review)
	require(review.Request.PreviewDigest != "" && review.Request.ID == plan.Approval.ID, "unbound decision")
	apply := "disk-ops/actions/decide"
	if path == "restores" {
		apply = "disk-ops/restores"
	}
	l.login()
	l.api(apply, review.Request, &applied)
	l.diskJob(applied.Approval.JobID, script)
	return plan.ManifestID
}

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
	manifest := l.decide("actions", object{"report_id": report, "report_digest": digest, "action": "quarantine", "item_ids": []string{item}, "reason": reason}, "disk-approved-quarantine-v1")
	q := fmt.Sprintf("/home/sample-agent/.local/state/ai-intune/quarantine/%x.data", sha256.Sum256([]byte(manifest+"\x00"+item)))
	l.check(absent(path), "original path present after quarantine")
	var listing struct{ Items []store.DiskQuarantineItem }
	l.api("disk-ops/quarantine/"+l.machine, nil, &listing)
	present := false
	for _, entry := range listing.Items {
		if entry.ManifestID == manifest && entry.ItemID == item && entry.State == "quarantined" {
			present = true
		}
	}
	l.check(present, "quarantine missing selected item")
	fi, err := os.Stat(q)
	l.check(err == nil && os.SameFile(before, fi) && bytes.Equal(data, read(q)), "quarantine inode or bytes differ")
	l.fact("quarantine present=%t original absent=%t", present, absent(path))
	l.decide("restores", object{"quarantine_id": manifest, "machine_id": l.machine, "item_ids": []string{item}, "reason": reason}, "disk-quarantine-restore-v1")
	same := os.SameFile(before, info(path)) && bytes.Equal(data, read(path))
	l.fact("restored original inode and bytes=%t", same)
	l.check(same && absent(q), "expected original inode and bytes back, quarantine entry gone")
}
