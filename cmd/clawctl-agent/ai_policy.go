package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const aiPolicyStateSchema = "ai-policy-agent-state/v1"

var aiPolicyDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type aiPolicyAgent struct {
	dir  string
	fs   *safefile.FS
	goos string
	rand io.Reader

	usage        atomic.Bool
	usageChanged chan struct{}

	mu        sync.Mutex
	lastState string
	lastError string
	applySent aiPolicySend
	checkSent aiPolicySend
	check     aiFileCheckCache
}

// noteUsage records whether the stored role turns on Claude Code metrics and
// wakes the usage loop when that changes.
func (a *aiPolicyAgent) noteUsage(v aipolicy.Verified) {
	on := v.Role != nil && v.Role.Requirements.Usage.ClaudeCodeMetrics
	if a.usage.Swap(on) != on {
		select {
		case a.usageChanged <- struct{}{}:
		default:
		}
	}
}

type aiPolicyState struct {
	Schema           string `json:"schema"`
	PublicKey        string `json:"public_key"`
	PendingPublicKey string `json:"pending_public_key"`
	RejectedDigest   string `json:"rejected_digest"`
	Error            string `json:"error"`
	HelperKey        string `json:"helper_key"`
}

func (s aiPolicyState) rejection(digest string) model.AIPolicyReport {
	return model.AIPolicyReport{
		State: model.AIPolicyStateRejected, Digest: digest,
		Error: s.Error, RejectedDigest: s.RejectedDigest,
	}
}

func (s aiPolicyState) effectiveKey(pin string) ed25519.PublicKey {
	if pin == "" || pin == model.AIHelperConfigUnusable {
		pin = s.PublicKey
	}
	pub, _ := aipolicy.ParsePublicKey(pin)
	return pub
}

func (a *aiPolicyAgent) readState() aiPolicyState {
	raw, err := readPrivateRegularFile(filepath.Join(a.dir, "state.json"), 4<<10)
	if err != nil {
		return aiPolicyState{}
	}
	// ParseObject rejects duplicate fields and trailing documents. Require
	// exactly the v1 names and string values, including the empty fields.
	obj, err := aipolicy.ParseObject(raw)
	var s aiPolicyState
	fields := map[string]*string{
		"schema": &s.Schema, "public_key": &s.PublicKey, "pending_public_key": &s.PendingPublicKey,
		"rejected_digest": &s.RejectedDigest, "error": &s.Error, "helper_key": &s.HelperKey,
	}
	if err != nil || len(obj.Members) != len(fields) {
		return aiPolicyState{}
	}
	for _, m := range obj.Members {
		dst := fields[m.Key]
		if dst == nil || m.Value[0] != '"' || json.Unmarshal(m.Value, dst) != nil {
			return aiPolicyState{}
		}
	}
	if s.Schema != aiPolicyStateSchema {
		return aiPolicyState{}
	}
	if s.HelperKey != "" && s.HelperKey != model.AIHelperConfigUnusable {
		if _, err := aipolicy.ParsePublicKey(s.HelperKey); err != nil {
			return aiPolicyState{}
		}
	}
	if (s.Error != "" || s.RejectedDigest != "") && !s.rejection("").Valid() {
		return aiPolicyState{}
	}
	return s
}

func (a *aiPolicyAgent) writeState(s aiPolicyState) error {
	s.Schema = aiPolicyStateSchema
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writePrivateFile(filepath.Join(a.dir, "state.json"), raw)
}

func openLocalAIPolicy(path string, pub ed25519.PublicKey) (aipolicy.Verified, error) {
	raw, err := readPrivateRegularFile(path, aipolicy.MaxBundleBytes)
	if err != nil {
		return aipolicy.Verified{}, err
	}
	if pub == nil {
		return aipolicy.Verified{}, &aipolicy.Error{Code: aipolicy.CodeKeyMismatch}
	}
	return aipolicy.OpenBundle(raw, pub)
}

// Only a bundle verified for this key and machine can be a watermark.
// Moving the clock backwards must not undo an earlier acceptance.
func (a *aiPolicyAgent) stored(now time.Time, machineID string, pub ed25519.PublicKey, s *aiPolicyState) aipolicy.Verified {
	path := filepath.Join(a.dir, "bundle.json")
	v, err := openLocalAIPolicy(path, pub)
	if err == nil {
		err = aipolicy.CheckBundle(&v, machineID, aipolicy.Watermark{}, now)
		if err == nil || aipolicy.CodeOf(err) == aipolicy.CodeNotYetValid {
			return v
		}
	}
	if !os.IsNotExist(err) {
		_ = os.Remove(path)
	}
	s.PublicKey = ""
	return aipolicy.Verified{}
}

func checkAIPolicyBundle(v *aipolicy.Verified, stored aipolicy.Verified, now time.Time, machineID string) aipolicy.Code {
	w := aipolicy.Watermark{IssueRevision: stored.Envelope.IssueRevision, Digest: stored.Digest}
	if err := aipolicy.CheckBundle(v, machineID, w, now); err != nil {
		return aipolicy.CodeOf(err)
	}
	if aipolicy.Expired(*v, now) {
		return aipolicy.CodeExpired
	}
	return ""
}

func (a *aiPolicyAgent) install(v aipolicy.Verified, key, pin string) error {
	// Publish the key and clear the rejection only after the bundle is durable.
	if err := writePrivateFile(filepath.Join(a.dir, "bundle.json"), v.Raw); err != nil {
		return err
	}
	if err := a.writeState(aiPolicyState{PublicKey: key, HelperKey: pin}); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(a.dir, "pending.json"))
	return nil
}

// The config can change between a check-in and its response. In either
// case discard retries and rejections tied to the previous pin.
func (a *aiPolicyAgent) updatePin(s *aiPolicyState, pin string) {
	if s.HelperKey == pin {
		return
	}
	s.HelperKey = pin
	s.Error, s.RejectedDigest, s.PendingPublicKey = "", "", ""
	_ = os.Remove(filepath.Join(a.dir, "pending.json"))
}

func (a *aiPolicyAgent) Accept(now time.Time, machineID string, d model.AIPolicyDelivery) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// An unusable response digest must leave even the old watermark intact.
	if !aiPolicyDigestPattern.MatchString(d.Digest) {
		return
	}
	s := a.readState()
	reject := func(code aipolicy.Code) {
		s.Error, s.RejectedDigest = string(code), d.Digest
		_ = a.writeState(s)
	}
	oversize := len(d.Bundle) > aipolicy.MaxBundleBytes
	pin := a.pin()
	a.updatePin(&s, pin)
	if oversize {
		reject(aipolicy.CodeBundleInvalid)
		return
	}
	pub, err := aipolicy.ParsePublicKey(d.PublicKey)
	if err != nil || pin == model.AIHelperConfigUnusable {
		reject(aipolicy.CodeKeyMismatch)
		return
	}
	key := d.PublicKey
	if pin != "" {
		pinned, err := aipolicy.ParsePublicKey(pin)
		if err != nil || !bytes.Equal(pub, pinned) {
			reject(aipolicy.CodeKeyMismatch)
			return
		}
		key, pub = pin, pinned
	}
	stored := a.stored(now, machineID, pub, &s)
	v, err := aipolicy.OpenBundle(d.Bundle, pub)
	if err != nil {
		reject(aipolicy.CodeOf(err))
		return
	}
	if v.Digest != d.Digest {
		reject(aipolicy.CodeBundleInvalid)
		return
	}
	code := checkAIPolicyBundle(&v, stored, now, machineID)
	switch code {
	case "":
		if a.install(v, key, pin) == nil {
			a.noteUsage(v)
			a.publish(v.Raw)
		}
		return
	case aipolicy.CodeNotYetValid, aipolicy.CodeExpired:
		// A reported rejection suppresses redelivery, so save the retry first.
		if err := writePrivateFile(filepath.Join(a.dir, "pending.json"), v.Raw); err != nil {
			return
		}
		s.PendingPublicKey = key
	}
	reject(code)
}

// Called under the report lock. A failed write leaves the pending copy
// available for the next check-in.
func (a *aiPolicyAgent) recheckPending(now time.Time, machineID string, s *aiPolicyState, stored aipolicy.Verified) *aipolicy.Verified {
	path := filepath.Join(a.dir, "pending.json")
	pub, _ := aipolicy.ParsePublicKey(s.PendingPublicKey)
	v, err := openLocalAIPolicy(path, pub)
	if err == nil {
		switch checkAIPolicyBundle(&v, stored, now, machineID) {
		case "":
			if a.install(v, s.PendingPublicKey, s.HelperKey) == nil {
				return &v
			}
			return nil
		case aipolicy.CodeNotYetValid, aipolicy.CodeExpired:
			return nil
		}
	}
	if !os.IsNotExist(err) {
		_ = os.Remove(path)
	}
	s.PendingPublicKey = ""
	return nil
}

func (a *aiPolicyAgent) Report(now time.Time, machineID string) *model.AIPolicyReport {
	a.mu.Lock()
	defer a.mu.Unlock()

	s := a.readState()
	before := s
	a.updatePin(&s, a.pin())
	pub := s.effectiveKey(s.HelperKey)
	if previous, err := aipolicy.ParsePublicKey(s.PublicKey); err == nil && !bytes.Equal(previous, pub) {
		path := filepath.Join(a.dir, "bundle.json")
		if old, err := openLocalAIPolicy(path, previous); err == nil {
			s.Error, s.RejectedDigest = string(aipolicy.CodeKeyMismatch), old.Digest
			_ = os.Remove(path)
			s.PublicKey = ""
		}
	}
	v := a.stored(now, machineID, pub, &s)
	if pending := a.recheckPending(now, machineID, &s, v); pending != nil {
		v = *pending
		s = aiPolicyState{PublicKey: s.PendingPublicKey, HelperKey: s.HelperKey}
	} else if s != before {
		_ = a.writeState(s)
	}
	if v.Digest != "" {
		a.publish(v.Raw)
	}

	r := model.AIPolicyReport{Digest: v.Digest}
	switch {
	case s.Error != "":
		r = s.rejection(v.Digest)
	case v.Digest == "":
		r.State = model.AIPolicyStateNone
	case aipolicy.Expired(v, now):
		r.State = model.AIPolicyStateExpired
	case v.Envelope.Role == nil:
		r.State = model.AIPolicyStateRevoked
	case v.Envelope.Execution == aipolicy.ExecutionMonitorOnly:
		r.State = model.AIPolicyStateMonitorOnly
	default:
		r.State = model.AIPolicyStateActive
	}
	if r.State != a.lastState || r.Error != a.lastError {
		if r.Error == "" {
			log.Printf("AI policy: %s", r.State)
		} else {
			log.Printf("AI policy: %s (%s)", r.State, r.Error)
		}
		a.lastState, a.lastError = r.State, r.Error
	}
	a.noteUsage(v)
	return &r
}
