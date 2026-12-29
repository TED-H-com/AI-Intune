//go:build unix || windows

package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

type helperStatus struct {
	Schema         string       `json:"schema"`
	HelperVersion  string       `json:"helper_version"`
	State          string       `json:"state"`
	Error          string       `json:"error"`
	Enabled        bool         `json:"enabled"`
	KeyID          string       `json:"key_id"`
	MachineID      string       `json:"machine_id"`
	IssueRevision  int64        `json:"issue_revision"`
	EnvelopeDigest string       `json:"envelope_digest"`
	RejectedDigest string       `json:"rejected_digest"`
	CheckedAt      string       `json:"checked_at"`
	Files          []fileStatus `json:"files"`
}

type fileStatus struct {
	FileID    string `json:"file_id"`
	Result    string `json:"result"`
	Authority string `json:"authority,omitempty"`
	Version   string `json:"version,omitempty"`
}

func printStatus(fs *safefile.FS, layout aipolicy.Layout, stdout, stderr io.Writer) int {
	f, _ := fs.Read(append(layout.StatusDir, aipolicy.HelperStatusName), safefile.Rule{})
	defer f.Close()
	switch f.State {
	case safefile.Regular:
		stdout.Write(f.Data)
	case safefile.Absent:
		fmt.Fprintln(stdout, "not_installed")
	default:
		fmt.Fprintln(stderr, f.State)
		return 2
	}
	return 0
}

func (r *runner) status(v aipolicy.Verified) helperStatus {
	return helperStatus{
		Schema:         "ai-policy-status/v2",
		HelperVersion:  r.version,
		Enabled:        r.cfg.Enabled,
		KeyID:          r.cfg.KeyID,
		MachineID:      r.cfg.MachineID,
		IssueRevision:  v.Envelope.IssueRevision,
		EnvelopeDigest: v.Digest,
		Files:          []fileStatus{},
	}
}

func (r *runner) writeStatus(s helperStatus) error {
	s.CheckedAt = aipolicy.FormatTime(r.now())
	return r.writeReport(aipolicy.HelperStatusName, s)
}

func (r *runner) writeReport(name string, report any) error {
	d, state := r.fs.OpenDir(r.layout.StatusDir, safefile.Rule{})
	if state != safefile.OK {
		return errWrite
	}
	defer d.Close()
	data, err := json.Marshal(report)
	if err != nil || d.WriteDurable(name, append(data, '\n'), 0o644) != nil {
		return errWrite
	}
	return nil
}

// Only the payload is needed to identify a rejected envelope.
func rejectedDigest(raw []byte) string {
	var b struct {
		Envelope struct {
			Payload *string `json:"payload"`
		} `json:"envelope"`
	}
	if json.Unmarshal(raw, &b) != nil || b.Envelope.Payload == nil {
		return ""
	}
	payload, err := base64.StdEncoding.DecodeString(*b.Envelope.Payload)
	if err != nil || len(payload) == 0 {
		return ""
	}
	return aipolicy.EnvelopeDigest(payload)
}

func inEffect(files []fileStatus, revoked bool) bool {
	for _, f := range files {
		if revoked {
			if f.Result != "removed" && f.Result != "clear" {
				return false
			}
		} else if f.Result != "applied" && f.Result != "adopted" {
			return false
		}
	}
	return true
}
