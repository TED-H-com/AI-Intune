package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func (a *aiPolicyAgent) pin() string {
	layout, ok := aipolicy.HelperLayout(a.goos)
	if !ok {
		return ""
	}
	f, err := a.fs.Read(append(layout.ConfigDir, aipolicy.HelperConfigName), safefile.Rule{})
	if err != nil {
		return model.AIHelperConfigUnusable
	}
	defer f.Close()
	switch f.State {
	case safefile.Absent:
		return ""
	case safefile.Regular:
		if cfg, _, ok := aipolicy.ParseHelperConfig(a.goos, f.Data); ok {
			return cfg.PublicKey
		}
	}
	return model.AIHelperConfigUnusable
}

func (a *aiPolicyAgent) publish(raw []byte) {
	if a.goos != "darwin" {
		return
	}
	layout, _ := aipolicy.HelperLayout(a.goos)
	dir, state := a.fs.OpenDir(layout.Inbox, safefile.Rule{Home: layout.Inbox})
	if state != safefile.OK {
		return
	}
	defer dir.Close()
	f, err := dir.Inspect(aipolicy.InboxBundleName)
	if err != nil {
		return
	}
	_ = f.Close()
	if f.State == safefile.Regular && bytes.Equal(f.Data, raw) {
		return
	}
	// WriteDurable is part of the Unix directory API.
	type inboxWriter interface {
		WriteDurable(string, []byte, uint32) error
	}
	if writer, ok := any(dir).(inboxWriter); ok {
		_ = writer.WriteDurable(aipolicy.InboxBundleName, raw, 0o600)
	}
}

func (a *aiPolicyAgent) applyReport() model.AIPolicyApply {
	return a.applyReportForPin(a.pin())
}

func (a *aiPolicyAgent) applyReportForPin(pin string) model.AIPolicyApply {
	report := model.AIPolicyApply{Helper: model.AIHelperInstalled}
	switch pin {
	case "":
		return model.AIPolicyApply{Helper: model.AIHelperNotInstalled}
	case model.AIHelperConfigUnusable:
		report.Helper = model.AIHelperConfigUnusable
	}
	layout, _ := aipolicy.HelperLayout(a.goos)
	f, err := a.fs.ReadLimit(append(layout.StatusDir, aipolicy.HelperStatusName), safefile.Rule{}, 64<<10)
	if err != nil {
		report.StatusState = string(safefile.Unreadable)
		return report
	}
	defer f.Close()
	if f.State != safefile.Regular {
		report.StatusState = string(f.State)
		return report
	}
	var status model.AIHelperStatus
	if aipolicy.DecodeStrict(f.Data, &status) != nil || !status.Valid() {
		report.StatusState = "invalid"
	} else {
		report.Status = &status
	}
	return report
}

type aiPolicySend struct {
	digest string
	at     time.Time
}

func aiReportDigest(report any) string {
	data, _ := json.Marshal(report)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// aiApplyDigest identifies a relay for resending. It leaves out checked_at,
// which the helper rewrites on every run.
func aiApplyDigest(r model.AIPolicyApply) string {
	if r.Status != nil {
		status := *r.Status
		status.CheckedAt = ""
		r.Status = &status
	}
	return aiReportDigest(r)
}

func (s aiPolicySend) due(digest string, now time.Time) bool {
	return s.digest != digest || now.Sub(s.at) >= 6*time.Hour
}

func (a *aiPolicyAgent) observe(now time.Time) (*model.AIPolicyApply, *model.AIFileCheck) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// Use one config read for both reports, even between check-ins.
	pin := a.pin()
	apply := a.applyReportForPin(pin)
	digest := aiApplyDigest(apply)
	var relay *model.AIPolicyApply
	if a.applySent.due(digest, now) {
		relay = &apply
	}
	check := a.fileCheck(now, pin, apply.Status, digest)
	if check != nil && !a.checkSent.due(aiReportDigest(check), now) {
		check = nil
	}
	return relay, check
}

func (a *aiPolicyAgent) sent(batch model.ObservationBatch, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if batch.AIPolicyApply != nil {
		a.applySent = aiPolicySend{digest: aiApplyDigest(*batch.AIPolicyApply), at: now}
	}
	if batch.AIFileCheck != nil {
		a.checkSent = aiPolicySend{digest: aiReportDigest(batch.AIFileCheck), at: now}
	}
}
