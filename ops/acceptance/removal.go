package main

import (
	"context"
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
	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

const (
	// removalPackage is the AI CLI a plain run lays out as AI-Intune installs
	// it and then removes through the operator API, wherever the Agent can
	// remove it on this OS.
	removalPackage = "grok"
	removalRelease = "0.0.0-acceptance"
	// nodeRemovalPackage is laid out too, with a program set up outside
	// AI-Intune that starts from it, so the run proves the Agent keeps the
	// Node runtime while something starts from it and removes it after.
	nodeRemovalPackage = agentadapter.ExecutorKindNodeRuntime
	// nodeStartupName is the name every form of that program carries.
	nodeStartupName = "acceptance-node-bot"
	reviewLimit     = 2 * time.Minute
	// The Agent asks for jobs every 30 seconds.
	jobLimit = 3 * time.Minute
	// holdArg makes the driver wait instead of running. On Windows the seeded
	// CLI is a copy of the driver started with it, so a real program runs
	// from AI-Intune's folder while the first removal is sent.
	holdArg = "--hold-for-removal-check"
	// holdLimit ends a held copy that nothing stopped.
	holdLimit = 15 * time.Minute
)

// removalRuns says whether a run proves package removal: only the plain run,
// whose Agent lives in a home under the work directory, and only where the
// Agent can remove the package.
func removalRuns(opts options) bool {
	return !opts.keyed && !opts.windowsInstaller && agentadapter.RemovalSupported(removalPackage, runtime.GOOS)
}

// seedManagedCLI lays the AI CLI out under home the way the Agent installs
// it. It returns the managed root.
func seedManagedCLI(home string) (string, error) {
	root, err := seedManaged(home, removalPackage, removalPackage)
	if err != nil || runtime.GOOS != "windows" {
		return root, err
	}
	// On Windows the program is a copy of this driver, so it can be started.
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	body, err := os.ReadFile(self)
	if err != nil {
		return "", err
	}
	program := managedCLIProgram(root)
	if err := os.Chmod(program, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(program, body, 0o755); err != nil {
		return "", err
	}
	return root, os.Chmod(program, 0o555)
}

// managedCLIProgram is the seeded CLI's program file.
func managedCLIProgram(root string) string {
	program := removalPackage
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	return filepath.Join(root, "releases", removalRelease, "bin", program)
}

// seedManaged lays packageID out under home the way the Agent installs it:
// one release with its artifact marker, a read-only program in a read-only
// bin directory, and current naming the release. current is a link on Linux
// and macOS; on Windows, where the Agent makes no links, it is a private
// file holding releases\<version>. It returns the managed root.
func seedManaged(home, packageID, program string) (string, error) {
	root := managedinstall.Root(home, packageID)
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
func (c *hubClient) waitReview(machineID, packageID, want string, agent *process) (removalPreview, error) {
	path := "/v1/operator/packages/" + packageID + "/removal-preview"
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
	kept := ""
	if runtime.GOOS == "windows" {
		var err error
		if kept, err = c.refuseWhileRunning(machineID, root, agent); err != nil {
			return "", err
		}
	}
	jobID, title, err := c.removeAndWait(machineID, removalPackage, removalRelease, root, agent)
	if err != nil {
		return "", err
	}
	if kept != "" {
		kept = "kept by job " + kept + " while it ran, then "
	}
	return fmt.Sprintf("%s release %s %sremoved by job %s; the Agent's next report reads it absent",
		title, removalRelease, kept, jobID), nil
}

// refuseWhileRunning starts the seeded CLI on Windows and proves the Agent
// turns the removal down while it runs, naming it and its process id, with
// the folder untouched. It stops the program before it returns.
func (c *hubClient) refuseWhileRunning(machineID, root string, agent *process) (string, error) {
	program := managedCLIProgram(root)
	cmd := processenv.CommandContext(context.Background(), program, holdArg)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", program, err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	pid := cmd.Process.Pid
	step("seed", fmt.Sprintf("started %s (process %d)", program, pid))

	jobID, title, err := c.applyRemoval(machineID, removalPackage, removalRelease, agent)
	if err != nil {
		return "", err
	}
	state, err := c.waitJob(jobID, agent)
	if err != nil {
		return "", err
	}
	reason := c.jobOutcome(jobID)
	if state != "rejected" {
		return "", fmt.Errorf("removal job %s ended %s%s, want it turned down while %s runs from %s's folder",
			jobID, state, reason, filepath.Base(program), title)
	}
	named := fmt.Sprintf("%s (process %d) is running from", filepath.Base(program), pid)
	if !strings.Contains(reason, named) || !strings.Contains(reason, "nothing was deleted") {
		return "", fmt.Errorf("removal job %s was turned down for another reason%s", jobID, reason)
	}
	if _, err := os.Stat(filepath.Join(root, "releases", removalRelease, managedinstall.ArtifactMarker)); err != nil {
		return "", fmt.Errorf("removal job %s was turned down but %s was touched: %v", jobID, title, err)
	}
	step("removal", "job turned down, the folder stays"+reason)
	if err := cmd.Process.Kill(); err != nil {
		return "", fmt.Errorf("stop %s: %w", program, err)
	}
	_ = cmd.Wait()
	step("seed", fmt.Sprintf("stopped process %d", pid))
	return jobID, nil
}

// removeAndWait reviews and applies a removal of release of packageID, waits
// for the job to succeed, checks root is gone and that the Agent's next
// report reads it absent. It returns the job and the package's title.
func (c *hubClient) removeAndWait(machineID, packageID, release, root string, agent *process) (string, string, error) {
	jobID, title, err := c.applyRemoval(machineID, packageID, release, agent)
	if err != nil {
		return "", "", err
	}
	state, err := c.waitJob(jobID, agent)
	if err != nil {
		return "", "", err
	}
	if state != "succeeded" {
		return "", "", fmt.Errorf("removal job %s ended %s%s", jobID, state, c.jobOutcome(jobID))
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("removal job %s succeeded but %s is still there (%v)", jobID, root, err)
	}
	step("removal", "job succeeded; the managed folder is gone")

	if _, err := c.waitReview(machineID, packageID, "already_absent", agent); err != nil {
		return "", "", fmt.Errorf("after the removal: %w", err)
	}
	return jobID, title, nil
}

// applyRemoval waits for the review of packageID to offer release, then
// applies it with the review's digest and returns the job.
func (c *hubClient) applyRemoval(machineID, packageID, release string, agent *process) (string, string, error) {
	review, err := c.waitReview(machineID, packageID, "remove", agent)
	if err != nil {
		return "", "", err
	}
	if got := review.Devices[0].Release; got != release {
		return "", "", fmt.Errorf("removal review names release %q, want %q", got, release)
	}
	step("review", review.PackageTitle+": "+review.Devices[0].Detail)

	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return "", "", err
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
	path := "/v1/operator/packages/" + packageID + "/removals"
	if err := c.postJSON(path, header, request, &applied, http.StatusCreated); err != nil {
		return "", "", err
	}
	if len(applied.Devices) != 1 || applied.Devices[0].Outcome != "remove" || applied.Devices[0].JobID == "" {
		return "", "", fmt.Errorf("removal apply created no job: %+v", applied.Devices)
	}
	jobID := applied.Devices[0].JobID
	step("removal", review.PackageTitle+" job "+jobID)
	return jobID, review.PackageTitle, nil
}

// seedNodeRuntime lays the Node runtime out under home and sets up a
// program that starts from it, the way a user might by hand: a user service
// on Linux, a LaunchAgent on macOS, a script in the Startup folder on
// Windows. It returns the managed root and the startup file.
func seedNodeRuntime(home string) (root, startup string, err error) {
	if root, err = seedManaged(home, nodeRemovalPackage, "node"); err != nil {
		return "", "", err
	}
	node := filepath.Join(root, "releases", removalRelease, "bin", "node")
	var body string
	switch runtime.GOOS {
	case "linux":
		startup = filepath.Join(home, ".config", "systemd", "user", nodeStartupName+".service")
		body = "[Unit]\nDescription=Acceptance bot on AI-Intune's Node\n\n[Service]\nExecStart=" + node + " /srv/bot.js\n"
	case "darwin":
		startup = filepath.Join(home, "Library", "LaunchAgents", "com.example."+nodeStartupName+".plist")
		body = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.example.` + nodeStartupName + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + node + `</string>
    <string>/srv/bot.js</string>
  </array>
</dict>
</plist>
`
	case "windows":
		startup = filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs", "Startup",
			nodeStartupName+".cmd")
		body = "@\"" + node + ".exe\" C:\\bot\\index.js\r\n"
	default:
		return "", "", fmt.Errorf("no startup entry for %s", runtime.GOOS)
	}
	if err := os.MkdirAll(filepath.Dir(startup), 0o755); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(startup, []byte(body), 0o644); err != nil {
		return "", "", err
	}
	return root, startup, nil
}

// removeNodeRuntime proves the Agent keeps the Node runtime while a program
// set up outside AI-Intune starts from it: the first removal is turned down
// with that program's name and the folder stays. With the program's startup
// file deleted, the removal is sent again and the folder goes.
func (c *hubClient) removeNodeRuntime(machineID, root, startup string, agent *process) (string, error) {
	kept, title, err := c.applyRemoval(machineID, nodeRemovalPackage, removalRelease, agent)
	if err != nil {
		return "", err
	}
	state, err := c.waitJob(kept, agent)
	if err != nil {
		return "", err
	}
	reason := c.jobOutcome(kept)
	if state != "rejected" {
		return "", fmt.Errorf("removal job %s ended %s%s, want it turned down while %s starts from %s",
			kept, state, reason, filepath.Base(startup), title)
	}
	if !strings.Contains(reason, nodeStartupName) || !strings.Contains(reason, "Node runtime was not removed") {
		return "", fmt.Errorf("removal job %s was turned down for another reason%s", kept, reason)
	}
	if _, err := os.Stat(filepath.Join(root, "releases", removalRelease, managedinstall.ArtifactMarker)); err != nil {
		return "", fmt.Errorf("removal job %s was turned down but the Node runtime was touched: %v", kept, err)
	}
	step("removal", "job turned down, the folder stays"+reason)

	if err := os.Remove(startup); err != nil {
		return "", err
	}
	step("seed", "deleted "+startup)
	removed, _, err := c.removeAndWait(machineID, nodeRemovalPackage, removalRelease, root, agent)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s kept by job %s while %s started from it, then removed by job %s; "+
		"the Agent's next report reads it absent", title, kept, filepath.Base(startup), removed), nil
}

// waitJob reads the job until it reaches a terminal state.
func (c *hubClient) waitJob(jobID string, agent *process) (string, error) {
	return c.waitJobWithin(jobID, agent, jobLimit)
}

// waitJobWithin is waitJob with its own time limit.
func (c *hubClient) waitJobWithin(jobID string, agent *process, limit time.Duration) (string, error) {
	deadline := time.Now().Add(limit)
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
	return "", fmt.Errorf("job %s did not finish within %s: last state %s", jobID, limit, state)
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
