package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// handleAgentCredential exchanges the Agent's current credential for a new
// one after an operator asked for a rotation. authed already proved the
// bearer belongs to machineID; the store also requires it to be the current
// credential, not a pending or previous one. The response carries the new
// credential once; it is never logged or stored in plaintext.
func (h *hub) handleAgentCredential(w http.ResponseWriter, r *http.Request, machineID string) {
	var req model.AgentCredentialRequest
	if !decode(w, r, &req) {
		return
	}
	if req.SchemaVersion != model.SchemaVersion {
		writeErr(w, http.StatusBadRequest, model.ErrBadSchemaVersion,
			"this Hub accepts only schema_version=1; upgrade the agent")
		return
	}
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	token, err := h.store.IssueAgentCredential(machineID, bearer, h.clientIP.Resolve(r))
	if errors.Is(err, store.ErrCredentialRotationNotRequested) {
		writeErr(w, http.StatusConflict, model.ErrCredentialRotationNotRequested,
			"no credential rotation is waiting for this machine, or this is not its current credential")
		return
	}
	if err != nil {
		h.writeStoreError(w, "issue agent credential", machineID, err)
		return
	}
	if line := h.agentCredentialLog.line(machineID, hubNow()); line != "" {
		log.Print(line)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, model.AgentCredentialResponse{
		SchemaVersion: model.SchemaVersion, MachineID: machineID, AgentToken: token,
	})
}

// agentCredentialIssueLogWindow is how often the Hub logs credential issues
// for one machine.
const agentCredentialIssueLogWindow = time.Hour

// agentCredentialIssueLog keeps the Hub log to one credential issue line per
// machine per hour. An older Agent that cannot save agent.json asks for a new
// credential at every check-in; the store already records only the first of
// those repeats in the audit log, and this keeps the process log as quiet.
// The next line after the hour says how many issues it left out. The zero
// value is ready to use.
type agentCredentialIssueLog struct {
	mu      sync.Mutex
	entries map[string]agentCredentialIssueEntry
}

type agentCredentialIssueEntry struct {
	loggedAt time.Time
	skipped  int
}

// line returns the line to log for a credential issued to machineID at now,
// or "" when that machine already had a line in the last hour.
func (l *agentCredentialIssueLog) line(machineID string, now time.Time) string {
	now = now.UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string]agentCredentialIssueEntry)
	}
	last, seen := l.entries[machineID]
	if seen && now.Before(last.loggedAt.Add(agentCredentialIssueLogWindow)) {
		last.skipped++
		l.entries[machineID] = last
		return ""
	}
	l.prune(now)
	l.entries[machineID] = agentCredentialIssueEntry{loggedAt: now}
	line := fmt.Sprintf("issued a new agent credential machine=%s; the current one works until the agent uses it", machineID)
	if seen && last.skipped > 0 {
		line += fmt.Sprintf("; %d more issued since %s were not logged. An Agent that keeps asking with its current credential usually cannot write agent.json: upgrade the Agent or check that it can write that file",
			last.skipped, last.loggedAt.Format(time.RFC3339))
	}
	return line
}

// prune drops machines whose last line is older than the window and that
// have nothing left to report, so the map stays about the size of the
// machines that rotated in the last hour.
func (l *agentCredentialIssueLog) prune(now time.Time) {
	if len(l.entries) < 256 {
		return
	}
	for id, entry := range l.entries {
		if entry.skipped == 0 && !now.Before(entry.loggedAt.Add(agentCredentialIssueLogWindow)) {
			delete(l.entries, id)
		}
	}
}
