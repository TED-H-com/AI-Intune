package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"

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
//   - the write fails: the new credential is dropped and never sent;
//   - the process dies after the rename: it restarts with the new credential
//     and its first request completes the switch.
//
// Goroutines and executors captured the credential when the process started.
// agentBearer maps any credential this process replaced to the one it holds
// now, at every place a request header is set, and saveConfig uses it so a
// stale config copy cannot write a replaced credential back to disk.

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

// errCredentialNotSaved means the exchange returned a credential that could
// not be written to agent.json. The Agent keeps its current credential.
var errCredentialNotSaved = errors.New("the new credential could not be saved; keeping the current one")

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
	onDisk, err := deps.load()
	if err != nil || onDisk.MachineID != cfg.MachineID || onDisk.HubURL != cfg.HubURL {
		return errCredentialNotSaved
	}
	onDisk.AgentToken = next
	if err := deps.save(onDisk); err != nil {
		return errCredentialNotSaved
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
