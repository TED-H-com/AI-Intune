package main

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

// Codes of the failures the Agent records in the fleet error log. The code
// that detects a failure names it. Nothing is read back out of the wording of
// a log line: a line written with log.Print is a log line and no more.
const (
	// The Hub did not answer a call. Every call that ran into it is counted
	// under one fingerprint, whichever call it was.
	failureHubUnreachable = "agent.hub.unreachable"
	// The Hub answered a call with an error.
	failureHubCall = "agent.hub_call.failed"
	// A job, or the loop that runs jobs, could not go on.
	failureJob = "agent.job.failed"
	// A measurement came back incomplete.
	failureObservation = "agent.observation.failed"
	// Anything else that failed on this machine.
	failureRuntime = "agent.runtime.failed"
)

// failureLevel is "warn" for what the machine's surroundings did and what the
// Agent carries on from with partial data, "error" for the rest.
func failureLevel(code string) string {
	if code == failureHubUnreachable || code == failureObservation {
		return "warn"
	}
	return "error"
}

type failureLog struct {
	writer    *errlog.Writer
	machineID string
}

// failures is this process's fleet error log. It stays nil in the one-shot
// subcommands and when the file cannot be opened; the log lines are written
// either way.
var failures atomic.Pointer[failureLog]

func agentErrorLogPath(cfg config, goos string) (string, error) {
	if path := os.Getenv("AI_INTUNE_ERROR_LOG"); path != "" {
		return path, nil
	}
	if cfg.ErrorLog != "" {
		return cfg.ErrorLog, nil
	}
	if goos == "windows" {
		root := os.Getenv("ProgramData")
		if root == "" {
			root = `C:\ProgramData`
		}
		return filepath.Join(root, "AI-Intune", "logs", "errors.jsonl"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Logs", "clawctl", "errors.jsonl"), nil
	}
	return filepath.Join(home, ".local", "share", "clawctl", "logs", "errors.jsonl"), nil
}

// setupAgentErrorLog opens the fleet error log of this process and returns the
// function that closes it.
func setupAgentErrorLog(cfg config) func() {
	path, err := agentErrorLogPath(cfg, runtime.GOOS)
	var w *errlog.Writer
	if err == nil {
		w, err = errlog.NewWriter(path)
	}
	if err != nil {
		setting := "error_log in agent.json"
		if os.Getenv("AI_INTUNE_ERROR_LOG") != "" {
			setting = "AI_INTUNE_ERROR_LOG"
		}
		log.Printf("Error log unavailable: %v. This Agent's errors are not uploaded. Set %s to a writable path.", err, setting)
		return func() {}
	}
	failures.Store(&failureLog{writer: w, machineID: cfg.MachineID})
	return func() { failures.Store(nil); _ = w.Close() }
}

// reportFailure writes one log line and records the same failure under code.
func reportFailure(code, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Print(msg)
	recordFailure(code, msg, nil)
}

func recordFailure(code, msg string, context map[string]any) {
	spool := failures.Load()
	if spool == nil {
		return
	}
	// A record that cannot be written never stops the work it reports on.
	_ = spool.writer.Write(errlog.Record{
		MachineID: spool.machineID, Component: "intune-agent", Version: version,
		Level: failureLevel(code), Code: code, Msg: msg, Context: context,
	})
}

// reportHubCallFailure reports a Hub call the Hub answered with an error. A
// call the Hub did not answer is already in the one record hubLink keeps for
// all of them, so it adds nothing here.
func reportHubCallFailure(err error, format string, args ...any) {
	if hubLink.Load() != nil && hubDidNotAnswer(err) != "" {
		return
	}
	reportFailure(failureHubCall, format, args...)
}

// hubDidNotAnswer names why a call got no answer from the Hub, or returns ""
// when the Hub answered or the call failed for a reason of its own.
func hubDidNotAnswer(err error) string {
	switch reason := hubRetryReason(err); reason {
	case "DNS", "connection", "timeout", "EOF":
		return reason
	}
	return ""
}

// hubUnansweredReminder is how long the log stays quiet about a Hub that
// still does not answer.
const hubUnansweredReminder = time.Hour

// hubReach keeps "the Hub does not answer" as one condition with a beginning,
// a reminder and an end. Every call the long-running Agent makes to the Hub
// ends in observe, so a Hub that is away for an hour is three log lines and
// one fingerprint in the error log, not a line and a record per call.
type hubReach struct {
	now func() time.Time

	mu        sync.Mutex
	downSince time.Time // zero while the Hub answers
	lastLine  time.Time
	failed    int
}

// hubLink holds nothing in the one-shot subcommands: they report their own
// failure once and exit.
var hubLink atomic.Pointer[hubReach]

func newHubReach(now func() time.Time) *hubReach { return &hubReach{now: now} }

// observe takes the outcome of one Hub call.
func (h *hubReach) observe(method, endpoint string, err error) {
	if h == nil {
		return
	}
	var answered *hubHTTPError
	reason := hubDidNotAnswer(err)
	switch {
	case reason != "":
		call := method
		if u, parseErr := url.Parse(endpoint); parseErr == nil {
			call += " " + u.Path
		}
		h.unanswered(call, reason, err)
	case err == nil || errors.As(err, &answered):
		h.answered()
	}
}

func (h *hubReach) unanswered(call, reason string, err error) {
	h.mu.Lock()
	now := h.now()
	first := h.downSince.IsZero()
	if first {
		h.downSince, h.failed = now, 0
	}
	h.failed++
	remind := !first && now.Sub(h.lastLine) >= hubUnansweredReminder
	if first || remind {
		h.lastLine = now
	}
	since, failed := h.downSince, h.failed
	h.mu.Unlock()

	switch {
	case first:
		log.Printf("the Hub did not answer (%s: %v); the Agent keeps trying", call, err)
	case remind:
		log.Printf("the Hub has not answered for %s; failed calls: %d (last %s: %v)",
			now.Sub(since).Round(time.Second), failed, call, err)
	}
	recordFailure(failureHubUnreachable, "the Hub did not answer", map[string]any{"call": call, "reason": reason})
}

func (h *hubReach) answered() {
	h.mu.Lock()
	since, failed := h.downSince, h.failed
	h.downSince, h.failed = time.Time{}, 0
	now := h.now()
	h.mu.Unlock()
	if !since.IsZero() {
		log.Printf("the Hub answers again after %s; failed calls: %d", now.Sub(since).Round(time.Second), failed)
	}
}

// down reports whether the Hub is known not to answer. Retry progress is not
// logged while it is: the condition already has its line.
func (h *hubReach) down() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.downSince.IsZero()
}
