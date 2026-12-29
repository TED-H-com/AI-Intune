package main

import (
	"io"
	"path/filepath"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

type aiFileCheckCache struct {
	report       *model.AIFileCheck
	helperDigest string
	at           time.Time
}

func (a *aiPolicyAgent) checkKey() ([]byte, error) {
	path := filepath.Join(a.dir, "check.key")
	key, err := readPrivateRegularFile(path, 64)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	key = make([]byte, 32)
	if _, err := io.ReadFull(a.rand, key); err != nil {
		return nil, err
	}
	if err := writePrivateFile(path, key); err != nil {
		return nil, err
	}
	return key, nil
}

func (a *aiPolicyAgent) fileCheck(now time.Time, pin string, status *model.AIHelperStatus, helperDigest string) *model.AIFileCheck {
	// Observe the stored bundle without advancing the check-in watermark.
	s := a.readState()
	v, err := openLocalAIPolicy(filepath.Join(a.dir, "bundle.json"), s.effectiveKey(pin))
	if err != nil {
		return nil
	}
	if v.Envelope.Role == nil && status != nil && status.State == "applied" && status.EnvelopeDigest == v.Digest {
		return nil
	}
	v.Role, err = aipolicy.CheckRole(v.Envelope, v.RoleBytes)
	if err != nil {
		return nil
	}
	c := a.check
	if c.report != nil && c.report.EnvelopeDigest == v.Digest && c.helperDigest == helperDigest && now.Sub(c.at) < 5*time.Minute {
		return c.report
	}
	report := a.checkFiles(v)
	if report == nil || !report.Valid() {
		return nil
	}
	a.check = aiFileCheckCache{report: report, helperDigest: helperDigest, at: now}
	return report
}

func (a *aiPolicyAgent) checkFiles(v aipolicy.Verified) *model.AIFileCheck {
	key, err := a.checkKey()
	if err != nil {
		return nil
	}
	want, err := aipolicy.RoleFileBytes(v)
	if err != nil {
		return nil
	}
	report := &model.AIFileCheck{
		Schema: "ai-file-check/v1", RulesetVersion: aipolicy.RulesetVersion,
		IssueRevision: v.Envelope.IssueRevision, EnvelopeDigest: v.Digest,
	}
	for _, target := range aipolicy.Targets() {
		path, ok := target.Path(a.goos)
		if !ok {
			return nil
		}
		f, err := a.fs.Read(path, safefile.Rule{})
		if err != nil {
			return nil
		}
		_ = f.Close()
		entry := model.AIFileCheckFile{
			FileID: string(target.ID), PathState: string(f.State),
			Secret: model.AIFileSecret{Status: "not_checked"},
		}
		if f.State == safefile.Regular {
			entry.CheckToken = aipolicy.CheckToken(key, f.Data)
			secrets := aipolicy.ScanSecrets(f.Data)
			if len(secrets.Categories) == 0 {
				entry.Secret.Status = "none"
			} else {
				entry.Secret = model.AIFileSecret{Status: "found", Categories: secrets.Categories, Count: secrets.Count}
			}
		}
		entry.Content, entry.Drift = aiFileContent(target.Mode, f, v.Role, want)
		report.Files = append(report.Files, entry)
	}
	return report
}

func aiFileContent(mode aipolicy.Mode, f *safefile.File, role *aipolicy.Role, want []byte) (string, *model.AIFileDrift) {
	if f.State != safefile.Regular && f.State != safefile.Absent {
		return "not_checked", nil
	}
	if mode == aipolicy.ModeVerifyOnly {
		return aipolicy.CodexContent(f.Data, role), nil
	}
	if f.State == safefile.Absent {
		if role == nil {
			return "matches", nil
		}
		return "absent", nil
	}
	if mode == aipolicy.ModeOwnedFile {
		return aipolicy.RoleFileContent(f.Data, want), nil
	}
	doc, err := aipolicy.ParseObject(f.Data)
	if err != nil {
		return "parse_failed", nil
	}
	target := aipolicy.ClaudeTarget(role)
	p, err := aipolicy.Project(doc, target.Keys)
	if err != nil {
		return "parse_failed", nil
	}
	if aipolicy.Matches(p, target, nil) {
		return "matches", nil
	}
	drift := aipolicy.ClaudeDrift(p, target)
	return "drifted", &model.AIFileDrift{Categories: drift.Categories, Count: drift.Count}
}
