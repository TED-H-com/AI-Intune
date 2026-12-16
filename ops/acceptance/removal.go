package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
)

const (
	// removalPackage is the AI CLI a plain run lays out as AI-Intune installs
	// it and then removes through the operator API, wherever the Agent can
	// remove it on this OS.
	removalPackage = "grok"
	removalRelease = "0.0.0-acceptance"
	reviewLimit    = 2 * time.Minute
	// The Agent asks for jobs every 30 seconds.
	removalJobLimit = 3 * time.Minute
)

// removalRuns says whether a run proves package removal: only the plain run,
// whose Agent lives in a home under the work directory, and only where the
// Agent can remove the package.
func removalRuns(opts options) bool {
	return !opts.keyed && !opts.windowsInstaller && agentadapter.RemovalSupported(removalPackage, runtime.GOOS)
}

// seedManagedCLI lays the package out under home the way the Agent installs
// it: one release with its artifact marker, a read-only program in a
// read-only bin directory, and current naming the release. current is a
// link on Linux and macOS; on Windows, where the Agent makes no links, it is
// a private file holding releases\<version>. It returns the managed root.
func seedManagedCLI(home string) (string, error) {
	root := managedinstall.Root(home, removalPackage)
	release := filepath.Join(root, "releases", removalRelease)
	bin := filepath.Join(release, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(release, managedinstall.ArtifactMarker), []byte("acceptance\n"), 0o600); err != nil {
		return "", err
	}
	// On Windows a file written without write permission carries the
	// read-only attribute, which the removal has to clear.
	program := removalPackage
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, program), []byte("acceptance\n"), 0o555); err != nil {
		return "", err
	}
	if err := os.Chmod(bin, 0o555); err != nil {
		return "", err
	}
	target := filepath.Join("releases", removalRelease)
	current := filepath.Join(root, "current")
	if runtime.GOOS == "windows" {
		if err := writePrivateFile(current, []byte(target+"\n")); err != nil {
			return "", err
		}
		return root, nil
	}
	if err := os.Symlink(target, current); err != nil {
		return "", err
	}
	return root, nil
}

type removalDevice struct {
	Outcome string `json:"outcome"`
	Refusal string `json:"refusal"`
	Detail  string `json:"detail"`
	Release string `json:"release"`
}

type removalPreview struct {
	PackageTitle  string          `json:"package_title"`
	Devices       []removalDevice `json:"devices"`
	PreviewDigest string          `json:"preview_digest"`
}

// waitReview reads the removal review for the machine until its one device
// has the wanted outcome. A refusal other than waiting for the Agent's next
// report fails at once with the Hub's sentence.
func (c *hubClient) waitReview(machineID, want string, agent *process) (removalPreview, error) {
	path := "/v1/operator/packages/" + removalPackage + "/removal-preview"
	request := map[string]string{"scope_type": "machine", "scope_id": machineID}
	deadline := time.Now().Add(reviewLimit)
	last := "no review"
	for time.Now().Before(deadline) {
		if agent != nil {
			if err := agent.exited(); err != nil {
				return removalPreview{}, err
			}
		}
		var p removalPreview
		if err := c.postJSON(path, nil, request, &p, http.StatusOK); err != nil {
			return removalPreview{}, err
		}
		if len(p.Devices) != 1 {
			return p, fmt.Errorf("removal review lists %d devices, want 1", len(p.Devices))
		}
		d := p.Devices[0]
		if d.Outcome == want {
			return p, nil
		}
		last = d.Outcome + ": " + d.Detail
		if d.Outcome == "refused" && d.Refusal != "not_measured" && d.Refusal != "job_pending" {
			return p, fmt.Errorf("removal review refused (%s): %s", d.Refusal, d.Detail)
		}
		time.Sleep(3 * time.Second)
	}
	return removalPreview{}, fmt.Errorf("removal review did not read %s within %s: %s", want, reviewLimit, last)
}

// removeManagedCLI removes the seeded package through the operator API the
// way an operator confirms it: review, apply with the review's digest, wait
// for the Agent's job, find the folder gone, and read the Agent's next report
// as already absent. It returns what it proved.
func (c *hubClient) removeManagedCLI(machineID, root string, agent *process) (string, error) {
	review, err := c.waitReview(machineID, "remove", agent)
	if err != nil {
		return "", err
	}
	if got := review.Devices[0].Release; got != removalRelease {
		return "", fmt.Errorf("removal review names release %q, want %q", got, removalRelease)
	}
	step("review", review.PackageTitle+": "+review.Devices[0].Detail)

	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	var applied struct {
		Devices []struct {
			Outcome string `json:"outcome"`
			JobID   string `json:"job_id"`
		} `json:"devices"`
	}
	request := map[string]string{
		"scope_type": "machine", "scope_id": machineID,
		"preview_digest": review.PreviewDigest, "reason": "CI acceptance removal",
	}
	header := map[string]string{"Idempotency-Key": "acceptance-removal-" + hex.EncodeToString(key)}
	path := "/v1/operator/packages/" + removalPackage + "/removals"
	if err := c.postJSON(path, header, request, &applied, http.StatusCreated); err != nil {
		return "", err
	}
	if len(applied.Devices) != 1 || applied.Devices[0].Outcome != "remove" || applied.Devices[0].JobID == "" {
		return "", fmt.Errorf("removal apply created no job: %+v", applied.Devices)
	}
	jobID := applied.Devices[0].JobID
	step("removal", "job "+jobID)

	state, err := c.waitJob(jobID, agent)
	if err != nil {
		return "", err
	}
	if state != "succeeded" {
		return "", fmt.Errorf("removal job %s ended %s%s", jobID, state, c.jobOutcome(jobID))
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("removal job %s succeeded but %s is still there (%v)", jobID, root, err)
	}
	step("removal", "job succeeded; the managed folder is gone")

	after, err := c.waitReview(machineID, "already_absent", agent)
	if err != nil {
		return "", fmt.Errorf("after the removal: %w", err)
	}
	return fmt.Sprintf("%s release %s removed by job %s; the Agent's next report reads it absent",
		after.PackageTitle, removalRelease, jobID), nil
}

// waitJob reads the job until it reaches a terminal state.
func (c *hubClient) waitJob(jobID string, agent *process) (string, error) {
	deadline := time.Now().Add(removalJobLimit)
	state := "unknown"
	for time.Now().Before(deadline) {
		if agent != nil {
			if err := agent.exited(); err != nil {
				return "", err
			}
		}
		resp, data, err := c.do(http.MethodGet, "/v1/operator/jobs/"+url.PathEscape(jobID), "", nil, nil)
		if err != nil {
			return "", err
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("GET job %s: HTTP %d", jobID, resp.StatusCode)
		}
		var job struct {
			Item struct {
				State string `json:"state"`
			} `json:"item"`
		}
		if err := json.Unmarshal(data, &job); err != nil {
			return "", fmt.Errorf("decode job %s: %w", jobID, err)
		}
		state = job.Item.State
		switch state {
		case "succeeded", "failed", "rejected", "lease_expired", "manual_intervention":
			return state, nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("removal job %s did not finish within %s: last state %s", jobID, removalJobLimit, state)
}

// jobEvidence is the part of a job's evidence that says why it did not
// succeed: the Agent's rejection, or the verifications it reported.
type jobEvidence struct {
	Rejection *struct {
		Code   struct{ Text string } `json:"code"`
		Detail struct{ Text string } `json:"detail"`
	} `json:"rejection"`
	Verifications struct {
		Items []struct {
			Passed        bool                  `json:"passed"`
			StderrExcerpt struct{ Text string } `json:"stderr_excerpt"`
		} `json:"items"`
	} `json:"verifications"`
}

// jobOutcome reads a finished job's evidence and returns ": " and the reason
// the Agent gave, or "" when the evidence holds none. CI keeps no readable
// copy of the Hub, so the reason has to reach the job log.
func (c *hubClient) jobOutcome(jobID string) string {
	resp, data, err := c.do(http.MethodGet, "/v1/operator/jobs/"+url.PathEscape(jobID)+"/evidence", "", nil, nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	var ev jobEvidence
	if json.Unmarshal(data, &ev) != nil {
		return ""
	}
	return outcomeReason(ev)
}

func outcomeReason(ev jobEvidence) string {
	if r := ev.Rejection; r != nil && (r.Code.Text != "" || r.Detail.Text != "") {
		return ": " + strings.TrimSpace(r.Code.Text+" "+r.Detail.Text)
	}
	for _, v := range ev.Verifications.Items {
		if !v.Passed && v.StderrExcerpt.Text != "" {
			return ": " + v.StderrExcerpt.Text
		}
	}
	return ""
}
