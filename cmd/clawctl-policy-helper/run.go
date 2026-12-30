//go:build unix || windows

package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"slices"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

// A runner owns the state for the lifetime of the configuration lock.
type runner struct {
	*env
	layout    aipolicy.Layout
	cfg       aipolicy.HelperConfig
	publicKey ed25519.PublicKey
	key       []byte
	inbox     safefile.Path
	rule      safefile.Rule
	dir       *safefile.Dir
	state     helperState
	last      []byte
	restarts  int
	halted    bool
}

type pass struct {
	*runner
	v          aipolicy.Verified
	token      string
	grantToken string
	active     aipolicy.FileID
	result     *aipolicy.RestoreResult
	writeOK    bool
	restart    bool
}

func (r *runner) run(config *safefile.Dir) error {
	f, _ := config.Inspect(aipolicy.HelperConfigName)
	f.Close()
	if f.State == safefile.Absent {
		return nil
	}
	if f.State != safefile.Regular || !r.configure(f.Data) {
		s := r.status(aipolicy.Verified{})
		s.State, s.Error = "rejected", "config_invalid"
		return r.writeStatus(s)
	}
	defer r.dir.Close()
	r.loadState()
	if err := r.recoverJournal(); err != nil {
		return err
	}
	if !r.cfg.Enabled {
		s := r.status(r.held())
		s.State = "disabled"
		return r.writeStatus(s)
	}

	repeated := false
	for {
		p := pass{runner: r}
		s, err := p.execute()
		if err != nil {
			return err
		}
		if err := r.saveState(false); err != nil {
			return err
		}
		if p.restart {
			continue
		}
		if err := r.writeStatus(s); err != nil {
			return err
		}
		if p.result != nil {
			if err := r.writeReport(aipolicy.HelperRestoreName, p.result); err != nil {
				return err
			}
		}
		if repeated {
			return nil
		}
		_, token := r.readInbox(aipolicy.InboxBundleName)
		_, grantToken := r.readInbox(aipolicy.InboxGrantName)
		if token == p.token && grantToken == p.grantToken {
			return nil
		}
		repeated = true
	}
}

func (r *runner) readInbox(name string) (*safefile.File, string) {
	path := slices.Clone(r.inbox)
	path[len(path)-1] = name
	f, _ := r.fs.Read(path, r.rule)
	f.Close()
	if f.State == safefile.Regular {
		return f, aipolicy.ContentToken(r.key, f.Data)
	}
	return f, "state:" + string(f.State)
}

func (r *runner) verify(raw []byte, stored bool) (aipolicy.Verified, error) {
	v, err := aipolicy.OpenBundle(raw, r.publicKey)
	if err != nil {
		return aipolicy.Verified{}, err
	}
	err = aipolicy.CheckBundle(&v, r.cfg.MachineID, r.watermark(), r.now())
	if stored && aipolicy.CodeOf(err) == aipolicy.CodeNotYetValid {
		// A clock rollback stops CheckBundle before it binds the role.
		v.Role, err = aipolicy.CheckRole(v.Envelope, v.RoleBytes)
	}
	if err != nil {
		return aipolicy.Verified{}, err
	}
	return v, nil
}

func (r *runner) held() aipolicy.Verified {
	if r.state.Bundle == "" {
		return aipolicy.Verified{}
	}
	raw, _ := base64.StdEncoding.DecodeString(r.state.Bundle)
	v, _ := r.verify(raw, true)
	return v
}

func (p *pass) execute() (helperStatus, error) {
	f, token := p.readInbox(aipolicy.InboxBundleName)
	slot, grantToken := p.readInbox(aipolicy.InboxGrantName)
	p.token, p.grantToken = token, grantToken
	switch f.State {
	case safefile.Regular:
		v, err := p.verify(f.Data, false)
		if err != nil {
			s := p.status(p.held())
			s.State, s.Error = "rejected", string(aipolicy.CodeOf(err))
			s.RejectedDigest = rejectedDigest(f.Data)
			return s, nil
		}
		if err := p.store(v); err != nil {
			return helperStatus{}, err
		}
		p.v = v
	case safefile.Absent, safefile.Unreadable:
		p.v = p.held()
		if p.v.Digest == "" {
			s := p.status(p.v)
			s.State = "no_bundle"
			return s, nil
		}
	case safefile.Symlink, safefile.UnsafePermissions:
		s := p.status(p.held())
		s.State, s.Error = "rejected", "inbox_unsafe"
		return s, nil
	default:
		s := p.status(p.held())
		s.State, s.Error = "rejected", string(aipolicy.CodeBundleInvalid)
		return s, nil
	}

	s := p.status(p.v)
	switch {
	case aipolicy.Expired(p.v, p.now()):
		s.State = "expired"
	case p.v.Envelope.Execution == aipolicy.ExecutionMonitorOnly:
		s.State = "monitor_only"
	default:
		p.writeOK = !p.halted
	}
	if slot.State == safefile.Regular {
		if err := p.restore(slot.Data); err != nil || p.restart {
			return helperStatus{}, err
		}
	}
	for _, target := range aipolicy.Targets() {
		if !target.Writable() {
			continue
		}
		file, err := p.apply(target)
		if err != nil || p.restart {
			return helperStatus{}, err
		}
		if err := p.saveState(false); err != nil {
			return helperStatus{}, err
		}
		s.Files = append(s.Files, file)
	}
	if s.State == "" {
		s.State = "partial"
		if inEffect(s.Files, p.v.Role == nil) {
			s.State = "applied"
		}
	}
	return s, nil
}
