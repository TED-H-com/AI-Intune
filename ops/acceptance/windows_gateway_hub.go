package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// gatewayHubLimit is how long the run waits for the Hub to hold the Agent's
// reading of the gateway task.
const gatewayHubLimit = 2 * time.Minute

// gatewayLauncherMissing is the start of the reason the Agent gives while the
// installer's task has no launcher to run.
const gatewayLauncherMissing = "AI-Intune has not written gateway.cmd yet"

// hubGatewayTask is the part of the Hub's machine evidence that carries the
// Agent's reading of the OpenClaw gateway's scheduled task.
type hubGatewayTask struct {
	Observed       bool `json:"observed"`
	InstallInvalid bool `json:"install_invalid"`
	Install        *struct {
		Service                string        `json:"service"`
		TaskState              *string       `json:"task_state"`
		UnitFound              bool          `json:"unit_found"`
		UnitReason             *evidenceText `json:"unit_reason"`
		RunningDirectoryReason *evidenceText `json:"running_directory_reason"`
		ProcessObserved        bool          `json:"process_observed"`
	} `json:"install"`
}

type evidenceText struct {
	Text string `json:"text"`
}

func (t *evidenceText) String() string {
	if t == nil {
		return "-"
	}
	return fmt.Sprintf("%q", t.Text)
}

func (g hubGatewayTask) String() string {
	if !g.Observed {
		return "no OpenClaw observation"
	}
	if g.InstallInvalid {
		return "the Hub refused the install section as invalid"
	}
	if g.Install == nil {
		return "no install section"
	}
	state := "-"
	if g.Install.TaskState != nil {
		state = *g.Install.TaskState
	}
	return fmt.Sprintf("service=%s task_state=%s unit_found=%t unit_reason=%s running_dir_reason=%s process_observed=%t",
		g.Install.Service, state, g.Install.UnitFound, g.Install.UnitReason, g.Install.RunningDirectoryReason, g.Install.ProcessObserved)
}

// checkGatewayTaskOnHub waits until the Hub holds what the scheduled Agent
// read of the gateway task the installer registered and the agent enabled:
// the task, found, enabled and not running, whose launcher AI-Intune has not
// written yet, with no node.exe running OpenClaw. This is the Agent's own
// token reading the task, not the run's elevated shell.
func (c *hubClient) checkGatewayTaskOnHub(machineID string) (string, error) {
	deadline := time.Now().Add(gatewayHubLimit)
	var last hubGatewayTask
	for {
		resp, data, err := c.do(http.MethodGet, "/v1/operator/machines/"+url.PathEscape(machineID)+"/evidence", "", nil, nil)
		if err != nil {
			return "", err
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("GET machine evidence: HTTP %d %s", resp.StatusCode, firstLine(string(data)))
		}
		var ev struct {
			OpenClaw hubGatewayTask `json:"openclaw"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return "", fmt.Errorf("decode machine evidence: %w", err)
		}
		last = ev.OpenClaw
		if i := last.Install; i != nil && !last.InstallInvalid &&
			i.Service == "scheduled_task" && i.UnitFound && i.UnitReason == nil &&
			i.TaskState != nil && *i.TaskState == "ready" &&
			i.RunningDirectoryReason != nil && strings.HasPrefix(i.RunningDirectoryReason.Text, gatewayLauncherMissing) &&
			!i.ProcessObserved {
			return "the Hub reads " + windowsTaskPath + gatewayTaskName + " as the Agent sees it: " + last.String(), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the Hub did not read the gateway task as registered, enabled and without a launcher within %s; last read: %s",
				gatewayHubLimit, last)
		}
		time.Sleep(3 * time.Second)
	}
}
