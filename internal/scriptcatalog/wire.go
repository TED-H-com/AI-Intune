package scriptcatalog

// AgentWireSpec is the spec as the Hub delivers it to an Agent.
//
// Disk scripts keep execution_mode: CheckAgentJob refuses a disk script whose
// mode differs from its catalog entry, and every Agent that carries the disk
// catalog decodes the field. Other scripts drop it, so Agents built before
// the field existed keep decoding them with their strict decoder.
func AgentWireSpec(s Spec) Spec {
	if !IsDisk(s.ScriptID) {
		s.ExecutionMode = ""
	}
	return s
}

// AgentJob is what an Agent knows about a script job before it runs anything.
type AgentJob struct {
	ResourceKind     string
	ResourceID       string
	Spec             []byte
	ExecutionTimeout int
	Irreversible     bool
}

// CheckAgentJob is the Agent's identity check of a script job on goos: the
// catalog entry, the pinned script hash, the OS, the resource identity, the
// timeout bound, irreversibility and, for disk scripts, the execution mode.
// It runs nothing and reads nothing outside the catalog.
func CheckAgentJob(j AgentJob, goos string) (Spec, Entry, bool) {
	spec, err := Decode(j.Spec)
	if err != nil {
		return Spec{}, Entry{}, false
	}
	e, ok := Lookup(spec.ScriptID)
	if !ok || spec.ScriptSHA256 != e.SHA256 || Digest(e.Bytes) != spec.ScriptSHA256 || !e.AllowsOS(goos) ||
		j.ResourceKind != Kind || j.ResourceID != e.ID || j.ExecutionTimeout < 1 || j.ExecutionTimeout > e.MaxTimeout ||
		(j.Irreversible && !IsDiskAction(e.ID)) {
		return Spec{}, Entry{}, false
	}
	if IsDisk(e.ID) && spec.ExecutionMode != e.Mode {
		return Spec{}, Entry{}, false
	}
	return spec, e, true
}
