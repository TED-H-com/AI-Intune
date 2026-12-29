//go:build unix || windows

package main

import (
	"bytes"
	"slices"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

// targetFile keeps the checked parent for every inspection and operation
// on this name. The initial leaf stays open through the lost-edit check.
type targetFile struct {
	*pass
	id      string
	mode    aipolicy.Mode
	name    string
	parent  *safefile.Dir
	version string
	grant   *aipolicy.RestoreGrant
}

func (p *pass) openTarget(target aipolicy.Target) (*targetFile, safefile.State) {
	path, _ := target.Path(p.goos)
	last := len(path) - 1
	d, state := p.fs.OpenDir(path[:last], safefile.Rule{})
	return &targetFile{pass: p, id: string(target.ID), mode: target.Mode, name: path[last], parent: d}, state
}

func (t *targetFile) canApply() bool {
	return t.writeOK && t.id != string(t.active)
}

func (p *pass) apply(target aipolicy.Target) (fileStatus, error) {
	t, state := p.openTarget(target)
	s := fileStatus{FileID: t.id, Result: string(state)}
	var err error
	switch state {
	case safefile.Absent:
		t.version = aipolicy.VersionAbsent
		s.Result, err = t.absent()
	case safefile.OK:
		defer t.parent.Close()
		leaf := t.inspect()
		defer leaf.Close()
		switch leaf.State {
		case safefile.Absent:
			s.Result, err = t.absent()
		case safefile.Regular:
			s.Result, err = t.present(leaf)
		default:
			s.Result = string(leaf.State)
		}
	}
	s.Version = t.version
	if rec := p.state.record(t.id); rec != nil {
		s.Authority = rec.Authority
	}
	return s, err
}

func (t *targetFile) inspect() *safefile.File {
	f, _ := t.parent.Inspect(t.name)
	t.version = ""
	if f.State == safefile.Regular || f.State == safefile.Absent {
		t.version = f.Version(t.key)
	}
	return f
}

func (t *targetFile) absent() (string, error) {
	if t.v.Role == nil {
		t.state.setRecord(t.id, nil)
		return "clear", nil
	}
	if t.state.record(t.id) != nil {
		return "drifted", nil
	}
	if !t.canApply() {
		return "out_of_date", nil
	}
	if t.parent == nil {
		return "write_failed", nil
	}
	return t.assign(nil, &aipolicy.Object{}, "created", nil)
}

func owned(rec *fileRecord) []string {
	if rec == nil {
		return nil
	}
	return rec.Owned
}

func matches(doc *aipolicy.Object, want aipolicy.Projection, previous []string) (bool, error) {
	keys := slices.Clone(want.Keys)
	for _, key := range previous {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	p, err := aipolicy.Project(doc, keys)
	return err == nil && aipolicy.Matches(p, want, previous), err
}

func (t *targetFile) presentRecord(leaf *safefile.File) *fileRecord {
	rec := t.state.record(t.id)
	if rec != nil && rec.Identity != leaf.Identity {
		t.state.setRecord(t.id, nil)
		return nil
	}
	return rec
}

func (t *targetFile) present(leaf *safefile.File) (string, error) {
	rec := t.presentRecord(leaf)
	doc, err := aipolicy.ParseObject(leaf.Data)
	if err != nil {
		return "parse_failed", nil
	}

	var equal, empty bool
	var digest string
	refresh := fileRecord{FileID: t.id, Authority: "none", Identity: leaf.Identity, Owned: []string{}}
	if t.mode == aipolicy.ModeOwnedKeys {
		want := aipolicy.ClaudeTarget(t.v.Role)
		prev, err := aipolicy.Project(doc, owned(rec))
		if err != nil {
			return "parse_failed", nil
		}
		digest, empty = prev.Digest(), len(prev.Values) == 0
		equal, err = matches(doc, want, owned(rec))
		if err != nil {
			return "parse_failed", nil
		}
		if equal {
			current, err := aipolicy.Project(doc, want.Keys)
			if err != nil {
				return "parse_failed", nil
			}
			refresh.Owned, refresh.ProjectionDigest = want.Keys, current.Digest()
		}
	} else {
		want, err := aipolicy.RoleFileBytes(t.v)
		if err != nil {
			return "write_failed", nil
		}
		equal, digest = bytes.Equal(leaf.Data, want), aipolicy.Digest(leaf.Data)
		refresh.ProjectionDigest = digest
	}

	if t.v.Role == nil {
		return t.revoke(leaf, doc, rec, digest, empty)
	}
	if rec != nil {
		if digest != rec.ProjectionDigest {
			if rec.Authority == "none" {
				return "takeover_required", nil
			}
			return "drifted", nil
		}
		refresh.Authority = rec.Authority
	}
	if equal {
		t.state.setRecord(t.id, &refresh)
		if refresh.Authority == "none" {
			return "adopted", nil
		}
		return "applied", nil
	}
	if rec == nil || rec.Authority == "none" {
		return "takeover_required", nil
	}
	if !t.canApply() {
		return "out_of_date", nil
	}
	return t.assign(leaf, doc, rec.Authority, rec)
}

func (t *targetFile) assign(leaf *safefile.File, doc *aipolicy.Object, authority string, rec *fileRecord) (string, error) {
	after := &fileRecord{FileID: t.id, Authority: authority, Owned: []string{}}
	var data []byte
	var err error
	if t.mode == aipolicy.ModeOwnedKeys {
		want := aipolicy.ClaudeTarget(t.v.Role)
		if aipolicy.MergeOwned(doc, want, owned(rec)) != nil {
			return "write_failed", nil
		}
		data, err = doc.Bytes()
		after.Owned, after.ProjectionDigest = want.Keys, want.Digest()
	} else {
		data, err = aipolicy.RoleFileBytes(t.v)
		after.ProjectionDigest = aipolicy.Digest(data)
	}
	if err != nil {
		return "write_failed", nil
	}
	op := "replace"
	if leaf == nil {
		op = "create"
	}
	return t.write(leaf, op, data, rec, after)
}

func (t *targetFile) revoke(leaf *safefile.File, doc *aipolicy.Object, rec *fileRecord, digest string, empty bool) (string, error) {
	if rec == nil || rec.Authority == "none" || empty {
		t.state.setRecord(t.id, nil)
		return "clear", nil
	}
	if digest != rec.ProjectionDigest {
		return "drifted", nil
	}
	if !t.canApply() {
		return "out_of_date", nil
	}
	if t.mode == aipolicy.ModeOwnedKeys {
		if aipolicy.MergeOwned(doc, aipolicy.ClaudeTarget(nil), rec.Owned) != nil {
			return "write_failed", nil
		}
		if rec.Authority != "created" || len(doc.Members) != 0 {
			data, err := doc.Bytes()
			if err != nil {
				return "write_failed", nil
			}
			return t.write(leaf, "replace", data, rec, nil)
		}
	}
	return t.write(leaf, "delete", nil, rec, nil)
}
