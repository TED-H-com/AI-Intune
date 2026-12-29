package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const (
	restoreTimeout = 10 * time.Minute
	restoreInvalid = string(aipolicy.CodeGrantInvalid)
	restoreExpired = string(aipolicy.CodeGrantExpired)
)

type aiFileRestoreExecutor struct {
	agent        *aiPolicyAgent
	hubURL       string
	token        string
	client       *http.Client
	now          func() time.Time
	sleep        func(context.Context, time.Duration) error
	pollInterval time.Duration
}

func newAIFileRestoreExecutor(opts jobsOptions) aiFileRestoreExecutor {
	return aiFileRestoreExecutor{
		agent: &aiPolicyAgent{
			dir: filepath.Join(filepath.Dir(configPath()), "ai-policy"), fs: safefile.System(), goos: runtime.GOOS,
		},
		hubURL: opts.HubURL, token: opts.Token, client: httpClient,
		now: opts.Now, sleep: opts.Sleep, pollInterval: 5 * time.Second,
	}
}

func (e aiFileRestoreExecutor) Run(ctx context.Context, job model.JobResponse) ([]model.JobVerificationRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec, err := aipolicy.ParseRestoreJobSpec(job.Spec)
	if err != nil || !aipolicy.ValidRestoreID(job.JobID) {
		return nil, &rejectError{Code: deploy.PreconditionFailed, Detail: restoreInvalid}
	}
	wait, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()
	outcome := e.execute(wait, job.JobID, spec)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if wait.Err() != nil {
		outcome = "helper_timeout"
	}
	return []model.JobVerificationRequest{{
		RuleID: aipolicy.RestoreRuleID, Command: aipolicy.RestoreCommand, ExitCode: 0,
		StdoutExcerpt: outcome, StderrExcerpt: "", Passed: aipolicy.RestorePassed(outcome),
		VerifiedAt: e.now().UTC(),
	}}, nil
}

// Read both pins from one checked config snapshot.
func (a *aiPolicyAgent) restoreConfig(layout aipolicy.Layout) (aipolicy.HelperConfig, ed25519.PublicKey, bool) {
	f, err := a.fs.Read(append(layout.ConfigDir, aipolicy.HelperConfigName), safefile.Rule{})
	if err != nil {
		log.Printf("AI file restore config: %v", err)
		return aipolicy.HelperConfig{}, nil, false
	}
	defer f.Close()
	if f.State != safefile.Regular {
		return aipolicy.HelperConfig{}, nil, false
	}
	return aipolicy.ParseHelperConfig(a.goos, f.Data)
}

func (a *aiPolicyAgent) restoreInbox(layout aipolicy.Layout) (*safefile.Dir, safefile.State) {
	if a.goos == "linux" {
		// This is the agent's own directory containing bundle.json.
		return safefile.Rooted(a.dir).OpenDir(nil, safefile.Rule{})
	}
	rule := safefile.Rule{Home: layout.Inbox}
	if runtime.GOOS == "windows" {
		rule.Owner = safefile.ProcessUserSID()
		if rule.Owner == "" {
			return nil, safefile.UnsafePermissions
		}
	}
	return a.fs.OpenDir(layout.Inbox, rule)
}

func (e aiFileRestoreExecutor) fetch(ctx context.Context, id string) ([]byte, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint := strings.TrimRight(e.hubURL, "/") + "/v1/ai-policy/restore-grants/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "grant_unavailable"
	}
	req.Header.Set("Authorization", "Bearer "+agentBearer(e.token))
	client := *e.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("grant redirect refused") }
	resp, err := client.Do(req)
	if err != nil {
		return nil, "grant_unavailable"
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, aipolicy.MaxRestoreGrantBytes+1))
	if err != nil || len(raw) > aipolicy.MaxRestoreGrantBytes {
		return nil, "grant_unavailable"
	}
	if resp.StatusCode != http.StatusOK {
		var fields map[string]json.RawMessage
		var code string
		if aipolicy.DecodeStrict(raw, &fields) == nil && json.Unmarshal(fields["code"], &code) == nil &&
			(code == "assignment_changed" || code == restoreExpired) {
			return nil, code
		}
		return nil, "grant_unavailable"
	}
	return raw, ""
}

func (a *aiPolicyAgent) restoreOutcome(layout aipolicy.Layout, jobID string) string {
	f, err := a.fs.Read(append(layout.StatusDir, aipolicy.HelperRestoreName), safefile.Rule{})
	if err != nil {
		log.Printf("AI file restore result: %v", err)
		return ""
	}
	defer f.Close()
	var result aipolicy.RestoreResult
	if f.State != safefile.Regular || aipolicy.DecodeStrict(f.Data, &result) != nil ||
		result.JobID != jobID || aipolicy.ValidateRestoreResult(result) != nil {
		return ""
	}
	return result.Outcome
}

func clearRestoreSlot(dir *safefile.Dir, written []byte) {
	if written == nil {
		return
	}
	f, err := dir.Inspect(aipolicy.InboxGrantName)
	if err != nil {
		log.Printf("AI file restore slot: %v", err)
		return
	}
	defer f.Close()
	if f.State != safefile.Regular || !bytes.Equal(f.Data, written) {
		return
	}
	removed, err := dir.RemoveIf(aipolicy.InboxGrantName, f.Identity)
	if err == nil && removed {
		err = dir.Sync()
	}
	if err != nil {
		log.Printf("AI file restore cleanup: %v", err)
	}
}

func (e aiFileRestoreExecutor) execute(ctx context.Context, id string, spec aipolicy.RestoreJobSpec) string {
	deadline := e.now().Add(restoreTimeout)
	layout, ok := aipolicy.HelperLayout(e.agent.goos)
	if !ok {
		return "helper_not_installed"
	}
	cfg, pub, ok := e.agent.restoreConfig(layout)
	if !ok {
		return "helper_not_installed"
	}
	dir, state := e.agent.restoreInbox(layout)
	if state != safefile.OK {
		log.Printf("AI file restore inbox: %s", state)
		return "helper_not_installed"
	}
	defer dir.Close()
	var written []byte
	defer func() { clearRestoreSlot(dir, written) }()

	var grant aipolicy.RestoreGrant
	var nextRefresh time.Time
	for ctx.Err() == nil && e.now().Before(deadline) {
		if written != nil {
			if err := e.sleep(ctx, min(e.pollInterval, deadline.Sub(e.now()))); err != nil {
				return "helper_timeout"
			}
			now := e.now()
			if ctx.Err() != nil || !now.Before(deadline) {
				break
			}
			outcome := e.agent.restoreOutcome(layout, id)
			if slices.Contains(aipolicy.RestoreTerminalOutcomes, outcome) || outcome == restoreInvalid {
				return outcome
			}
			if now.Before(nextRefresh) || (outcome != restoreExpired && !aipolicy.RestoreGrantExpired(grant, now.Add(90*time.Second))) {
				continue
			}
			nextRefresh = now.Add(30 * time.Second)
		}
		raw, failure := e.fetch(ctx, id)
		if ctx.Err() != nil || !e.now().Before(deadline) {
			break
		}
		if failure != "" {
			return failure
		}
		var err error
		grant, err = aipolicy.OpenRestoreGrant(raw, pub)
		if err != nil || grant.MachineID != cfg.MachineID || grant.JobID != id ||
			grant.RestoreID != spec.RestoreID || grant.FileID != spec.FileID || grant.TupleDigest != spec.TupleDigest {
			return restoreInvalid
		}
		if err := dir.WriteDurable(aipolicy.InboxGrantName, raw, 0o600); err != nil {
			log.Printf("AI file restore slot write: %v", err)
			return "grant_unavailable"
		}
		written = raw
	}
	return "helper_timeout"
}
