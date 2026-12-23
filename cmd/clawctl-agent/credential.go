package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// Credential rotation, Agent side.
//
// When a check-in response asks for it, the Agent exchanges its current
// credential for a new one over POST /v1/agent/credential, writes the new one
// into agent.json (temp file and rename, private permissions), and only then
// starts sending it. The Hub keeps the old credential working until the
// Agent first uses the new one, so every failure before that point leaves
// the Agent on a credential that still works:
//
//   - the exchange fails or the response is lost: nothing changed; the next
//     check-in asks again and the Hub replaces the unused credential;
//   - agent.json cannot be written: the Agent finds out by saving the file
//     unchanged before it asks, so it asks for nothing it could not keep;
//   - the write fails anyway (the disk filled in between): the new credential
//     is dropped and never sent, and the Hub replaces it at the next try;
//   - the process dies after the rename: it restarts with the new credential
//     and its first request completes the switch.
//
// Goroutines and executors captured the credential when the process started.
// agentBearer maps any credential this process replaced to the one it holds
// now, at every place a request header is set, and saveConfig uses it so a
// stale config copy cannot write a replaced credential back to disk.
//
// A write failure is a local fault (permissions, a read-only or full disk)
// that rarely clears by the next check-in, so credentialRotationBackoff
// spaces the attempts out: 5 minutes after the first failure, doubling to at
// most an hour. The current credential keeps working the whole time, because
// the Hub ends it only after the Agent uses a new one, so waiting costs
// nothing but the rotation's delay, while retrying at every check-in would
// only repeat the same log line and, without the check above, the same
// exchange at the Hub. Each attempt logs one line; skipped check-ins log
// nothing. The backoff lives in memory: a restart tries once at once.

type credentialRotations struct {
	mu       sync.RWMutex
	replaced map[string]string
}

var processCredentials credentialRotations

// agentBearer returns the credential to send for a request built with token.
func agentBearer(token string) string {
	processCredentials.mu.RLock()
	defer processCredentials.mu.RUnlock()
	if current, ok := processCredentials.replaced[token]; ok {
		return current
	}
	return token
}

// replaceCredential records that previous was replaced by next, including
// every credential that previous had itself replaced.
func replaceCredential(previous, next string) {
	processCredentials.mu.Lock()
	defer processCredentials.mu.Unlock()
	if processCredentials.replaced == nil {
		processCredentials.replaced = map[string]string{}
	}
	for old, current := range processCredentials.replaced {
		if current == previous {
			processCredentials.replaced[old] = next
		}
	}
	processCredentials.replaced[previous] = next
	delete(processCredentials.replaced, next)
}

// errCredentialNotSaved means agent.json could not be read back or written,
// before or after the exchange. The Agent keeps its current credential.
var errCredentialNotSaved = errors.New("agent.json cannot be written, so the Agent keeps its current credential")

const (
	credentialRotationRetryFirst = 5 * time.Minute
	credentialRotationRetryMax   = time.Hour
)

// credentialRotationBackoff spaces out rotations while agent.json cannot be
// written. The zero value tries at once. Only the check-in loop uses it.
type credentialRotationBackoff struct {
	failures  int
	notBefore time.Time
}

// rotateWhenDue runs one rotation unless an earlier write failure asks it to
// wait until later than now. It logs at most one line and never a credential;
// a failure to save the new credential is also a record in the error log,
// without the credential.
func (b *credentialRotationBackoff) rotateWhenDue(ctx context.Context, cfg config, now time.Time, deps credentialRotationDeps) {
	if now.Before(b.notBefore) {
		return
	}
	err := rotateAgentCredential(ctx, cfg, deps)
	if errors.Is(err, errCredentialNotSaved) {
		wait := min(credentialRotationRetryFirst<<min(b.failures, 8), credentialRotationRetryMax)
		b.failures++
		b.notBefore = now.Add(wait)
		reportFailure(failureRuntime, "credential rotation is waiting %s: %v", wait, err)
		return
	}
	*b = credentialRotationBackoff{}
	if err != nil {
		reportHubCallFailure(err, "credential rotation did not complete (will retry at the next check-in): %v", err)
	}
}

// credentialRotationDeps are the steps of one rotation, replaceable in tests.
type credentialRotationDeps struct {
	exchange func(ctx context.Context, hubURL, token string) (model.AgentCredentialResponse, error)
	load     func() (config, error)
	save     func(config) error
	confirm  func(ctx context.Context, hubURL, token string) error
}

func defaultCredentialRotationDeps() credentialRotationDeps {
	return credentialRotationDeps{
		exchange: func(ctx context.Context, hubURL, token string) (model.AgentCredentialResponse, error) {
			var resp model.AgentCredentialResponse
			err := postJSONStrict(ctx, strings.TrimRight(hubURL, "/")+"/v1/agent/credential", token,
				model.AgentCredentialRequest{SchemaVersion: model.SchemaVersion}, &resp)
			return resp, err
		},
		load: loadConfig,
		save: saveConfig,
		confirm: func(ctx context.Context, hubURL, token string) error {
			var receipt model.AgentReadinessResponse
			return doJSON(ctx, http.MethodGet, strings.TrimRight(hubURL, "/")+"/v1/agent/readiness", token, nil, &receipt)
		},
	}
}

// rotateAgentCredential runs one rotation for the machine in cfg. It never
// logs or returns a credential.
func rotateAgentCredential(ctx context.Context, cfg config, deps credentialRotationDeps) error {
	current := agentBearer(cfg.AgentToken)
	// Save agent.json unchanged first: a file that cannot be written now
	// would lose the new credential, and the Hub would hold one for nothing.
	if err := saveCredentialFile(cfg, current, deps); err != nil {
		return err
	}
	resp, err := deps.exchange(ctx, cfg.HubURL, current)
	if err != nil {
		var httpErr *hubHTTPError
		if errors.As(err, &httpErr) && httpErr.APIError.Code == model.ErrCredentialRotationNotRequested {
			return nil
		}
		return fmt.Errorf("credential exchange failed: %w", err)
	}
	next := resp.AgentToken
	if resp.SchemaVersion != model.SchemaVersion || resp.MachineID != cfg.MachineID || next == current ||
		next == "" || next != strings.TrimSpace(next) || strings.ContainsAny(next, "\r\n\t ") || len(next) > 200 {
		return errors.New("the Hub's credential receipt is not valid for this machine; keeping the current one")
	}
	if err := saveCredentialFile(cfg, next, deps); err != nil {
		return err
	}
	replaceCredential(current, next)
	if err := deps.confirm(ctx, cfg.HubURL, next); err != nil {
		// The next request on the new credential completes the switch.
		log.Printf("saved the new agent credential; the Hub has not confirmed it yet: %v", err)
		return nil
	}
	log.Printf("rotated the agent credential; the previous one stops working shortly")
	return nil
}

// saveCredentialFile writes agent.json as it is on disk with token as its
// credential. A read error is not quoted, since it can carry file content;
// a write error is, since it names the path and the cause.
func saveCredentialFile(cfg config, token string, deps credentialRotationDeps) error {
	onDisk, err := deps.load()
	if err != nil || onDisk.MachineID != cfg.MachineID || onDisk.HubURL != cfg.HubURL {
		return fmt.Errorf("%w: agent.json could not be read back for this machine", errCredentialNotSaved)
	}
	onDisk.AgentToken = token
	if err := deps.save(onDisk); err != nil {
		return fmt.Errorf("%w: %w", errCredentialNotSaved, err)
	}
	return nil
}
