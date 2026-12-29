package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const (
	aiPolicyLimit          = 5 * time.Minute
	aiPolicyPoll           = 2 * time.Second
	aiDeliveryLimitDarwin  = 20 * time.Second
	aiDeliveryLimitWindows = 90 * time.Second
	aiTaskRunGap           = 90 * time.Second

	aiSettingPolicy = "acceptance-ai-policy"
	aiRoleName      = "acceptance"
	aiAdminFile     = `{"permissions":{"deny":["WebFetch"]}}` + "\n"
	aiDraft         = `{"schema":"ai-role/v1","role":"acceptance","duties":[],"tools":["claude"],"guidance":{"allowed":[],"forbidden":[],"approval_required":[]},"requirements":{"mcp":{"allow":[{"id":"docs","url":"https://mcp.example.com/docs/*"}],"deny":[{"id":"shell","name":"shell-exec"}]},"usage":{"claude_code_metrics":false}}}`
)

type aiPolicyRun struct {
	hub        *hubClient
	machine    string
	work       string
	paths      aiPaths
	lines      []string
	lastReport string
}

func (r *aiPolicyRun) record(format string, args ...any) {
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
}

func (r *aiPolicyRun) run() (err error) {
	r.paths, err = aiHostPaths(runtime.GOOS)
	if err != nil {
		return err
	}
	createdDir, err := r.createAdminFile()
	if err != nil {
		return err
	}
	var installStarted bool
	var deliveries *aiDeliveries
	defer func() {
		if installStarted && err != nil {
			// A failed install may not have reached the binary copy, and
			// a failed purge may already have removed the executable.
			if _, statErr := os.Lstat(r.paths.binary); !errors.Is(statErr, os.ErrNotExist) {
				err = errors.Join(err, r.uninstall())
			}
		}
		err = errors.Join(err, r.removeAdminFile(createdDir))
		if err != nil && deliveries != nil {
			for problem := range deliveries.problems {
				step("ai-policy", problem)
			}
		}
	}()
	if err := r.fileFacts("administrator"); err != nil {
		return err
	}

	if err := r.setReportingPace(); err != nil {
		return err
	}
	role, err := aipolicy.DecodeDraft([]byte(aiDraft))
	if err != nil {
		return err
	}
	digest, err := r.publishRole()
	if err != nil {
		return err
	}
	if err := r.assignRole("role"); err != nil {
		return err
	}
	assigned, err := r.waitReport("role delivered", func(m aiMachine) bool { return m.delivered(digest) })
	if err != nil {
		return err
	}

	var roles struct {
		Signing struct {
			PublicKey string `json:"public_key"`
		} `json:"signing"`
	}
	if _, err := r.hub.aiGet("ai-roles", &roles); err != nil {
		return err
	}
	key, err := aipolicy.ParsePublicKey(roles.Signing.PublicKey)
	if err != nil {
		return err
	}
	stop := watchAIDeliveries(r.paths, key)
	defer func() { deliveries = stop() }()

	var install aiHelperInstall
	if _, err := r.hub.aiGet(r.forMachine("ai-policy/helper-install"), &install); err != nil {
		return err
	}
	argv, err := install.script(runtime.GOOS, runtime.GOARCH, r.machine, r.work)
	if err != nil {
		return err
	}
	// The command can fail after copying the binary or registering the trigger.
	installStarted = true
	if err := r.runHelper("install", argv); err != nil {
		return err
	}

	first, err := r.waitReport("first apply", func(m aiMachine) bool { return m.firstApply(assigned) })
	if err != nil {
		return err
	}
	if err := r.paths.checkFirstApply(); err != nil {
		return err
	}
	r.record("helper %s partial, role file applied, administrator file unchanged", first.Helper.Version)
	if err := r.triggerFacts("first apply"); err != nil {
		return err
	}

	job, err := r.takeOver()
	if err != nil {
		return err
	}
	if _, err := r.waitReport("takeover in effect", func(m aiMachine) bool { return m.takenOver(assigned) }); err != nil {
		return err
	}
	if err := r.paths.checkSettings(&role); err != nil {
		return err
	}
	if err := r.fileFacts("takeover"); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		if err := r.triggerFacts("takeover"); err != nil {
			return err
		}
	}

	if err := r.assignRole("none"); err != nil {
		return err
	}
	revoked, err := r.waitReport("role revoked", func(m aiMachine) bool { return m.revoked(assigned.Latest) })
	if err != nil {
		return err
	}
	if err := r.checkRevocation(revoked.Latest); err != nil {
		return err
	}
	deliveries = stop()
	if err := r.checkDeliveries(runtime.GOOS, deliveries, assigned.Latest.Digest, job, revoked.Latest.Digest); err != nil {
		return err
	}

	if err := r.uninstall(); err != nil {
		return err
	}
	if err := r.checkUninstalled(); err != nil {
		return err
	}
	if err := r.paths.checkSettings(nil); err != nil {
		return err
	}
	if _, err := r.waitReport("helper not installed", func(m aiMachine) bool { return m.notInstalled(revoked.Latest) }); err != nil {
		return err
	}
	r.record("helper purged, trigger removed, administrator permissions preserved")
	return nil
}

type aiHelperInstall struct {
	MachineID string           `json:"machine_id"`
	Platform  catalog.Platform `json:"platform"`
	Shell     string           `json:"shell"`
	Command   string           `json:"command"`
}

func (r *aiPolicyRun) forMachine(route string) string {
	return route + "?machine=" + url.QueryEscape(r.machine)
}

func (c *hubClient) aiGet(route string, out any) ([]byte, error) {
	path := "/v1/operator/" + route
	resp, data, err := c.do(http.MethodGet, path, "", nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var e apiError
		_ = json.Unmarshal(data, &e)
		return nil, fmt.Errorf("GET %s: HTTP %d %s %s", path, resp.StatusCode, e.Code, e.Message)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return data, nil
}

// Each write uses its own preview, including the current revision when it
// is zero. Only the settings routes accept a reason.
type aiPreview struct {
	Digest            string `json:"preview_digest"`
	CurrentRevision   int64  `json:"current_revision"`
	CurrentAssignment int64  `json:"current_assignment_revision"`
	Operation         string `json:"operation"`
	Precondition      string `json:"precondition"`
}

var aiVersion = regexp.MustCompile(`^ver:[0-9a-f]{32}$`)

func (r *aiPolicyRun) change(route string, body map[string]any, out any) error {
	path := "/v1/operator/" + route
	var preview aiPreview
	if err := r.hub.postJSON(path+"/preview", nil, body, &preview, http.StatusOK); err != nil {
		return err
	}
	if preview.Digest == "" {
		return fmt.Errorf("%s: missing preview digest", path)
	}
	body["preview_digest"] = preview.Digest
	switch route {
	case "setting-policies":
		body["expected_revision"] = preview.CurrentRevision
		body["confirm_policy_id"] = aiSettingPolicy
		body["reason"] = "CI acceptance"
	case "setting-assignments":
		body["confirm_scope_id"] = r.machine
		body["reason"] = "CI acceptance"
	case "ai-roles":
		body["expected_revision"] = preview.CurrentRevision
	case "ai-role-assignments":
		body["expected_assignment_revision"] = preview.CurrentAssignment
	case "ai-file-restores":
		if preview.Operation != "takeover" || !aiVersion.MatchString(preview.Precondition) {
			return fmt.Errorf("restore preview: got %q, want takeover with a ver: precondition", preview.Operation)
		}
		body["confirm_machine_id"] = r.machine
	default:
		return fmt.Errorf("unknown AI policy write %q", route)
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	header := map[string]string{"Idempotency-Key": "acceptance-" + hex.EncodeToString(key[:])}
	return r.hub.postJSON(path, header, body, out, http.StatusCreated)
}

func (r *aiPolicyRun) setReportingPace() error {
	var policy struct {
		Revision int64 `json:"policy_revision"`
	}
	if err := r.change("setting-policies", map[string]any{
		"policy_id": aiSettingPolicy, "checkin_interval_seconds": 30, "observation_interval_seconds": 60,
	}, &policy); err != nil {
		return err
	}
	if err := r.change("setting-assignments", map[string]any{
		"scope": "machine", "scope_id": r.machine, "policy_id": aiSettingPolicy, "policy_revision": policy.Revision,
	}, &struct{}{}); err != nil {
		return err
	}
	_, err := r.waitBoard("settings applied", "settings", func(m aiMachine) bool { return m.settingsApplied(policy.Revision) })
	return err
}

func (r *aiPolicyRun) publishRole() (string, error) {
	var published struct {
		Role     string `json:"role"`
		Revision int64  `json:"revision"`
		Digest   string `json:"digest"`
	}
	if err := r.change("ai-roles", map[string]any{"draft": json.RawMessage(aiDraft)}, &published); err != nil {
		return "", err
	}
	if published.Role != aiRoleName || published.Revision != 1 || published.Digest == "" {
		return "", fmt.Errorf("expected %s revision 1 with digest, got %+v", aiRoleName, published)
	}
	return published.Digest, nil
}

func (r *aiPolicyRun) assignRole(mode string) error {
	body := map[string]any{"scope_type": "machine", "scope_id": r.machine, "mode": mode}
	if mode == "role" {
		body["role"], body["role_revision"] = aiRoleName, 1
	}
	return r.change("ai-role-assignments", body, &struct{}{})
}

func (r *aiPolicyRun) takeOver() (string, error) {
	const route = "ai-file-restores"
	var created struct {
		RestoreID string `json:"restore_id"`
		JobID     string `json:"job_id"`
	}
	body := map[string]any{"machine_id": r.machine, "file_id": aipolicy.FileClaudeSettings}
	if err := r.change(route, body, &created); err != nil {
		return "", err
	}
	if created.JobID == "" || created.RestoreID == "" {
		return "", errors.New("missing restore or job ID")
	}
	start := time.Now()
	state, err := r.hub.waitJobWithin(created.JobID, nil, aiPolicyLimit)
	r.record("restore job %s wait %s", created.JobID, time.Since(start).Round(time.Millisecond))
	if err != nil {
		return "", err
	}
	if state != "succeeded" {
		return "", fmt.Errorf("restore job %s ended %s%s", created.JobID, state, r.hub.jobOutcome(created.JobID))
	}
	var history struct {
		Restores []struct {
			RestoreID string `json:"restore_id"`
			Outcome   string `json:"outcome"`
		} `json:"restores"`
	}
	if _, err := r.hub.aiGet(r.forMachine(route), &history); err != nil {
		return "", err
	}
	for _, restore := range history.Restores {
		if restore.RestoreID == created.RestoreID {
			if restore.Outcome != "restored" {
				return "", fmt.Errorf("restore %s outcome %q, want restored", created.RestoreID, restore.Outcome)
			}
			r.record("takeover %s restored by job %s", created.RestoreID, created.JobID)
			return created.JobID, nil
		}
	}
	return "", fmt.Errorf("restore %s missing from history", created.RestoreID)
}

type aiIssue struct {
	Revision int64  `json:"issue_revision"`
	Digest   string `json:"envelope_digest"`
}

type aiReceipt struct {
	State string `json:"state"`
	Error string `json:"error"`
}

// The settings board and the per-machine AI report both return machines.
// Decode a fresh row on every poll, as the Hub omits files after revocation.
type aiMachine struct {
	MachineID      string `json:"machine_id"`
	PolicyID       string `json:"policy_id"`
	PolicyRevision int64  `json:"policy_revision"`
	Verdict        string `json:"verdict"`

	Effective struct {
		Role     string `json:"role"`
		Revision int64  `json:"revision"`
		Digest   string `json:"digest"`
	} `json:"effective"`
	Delivered aiReceipt `json:"delivered"`
	Applied   aiReceipt `json:"applied"`
	Checked   aiReceipt `json:"checked"`
	InEffect  bool      `json:"in_effect"`
	Helper    struct {
		State   string `json:"state"`
		Version string `json:"version"`
	} `json:"helper"`
	Files []struct {
		FileID    aipolicy.FileID `json:"file_id"`
		Result    string          `json:"result"`
		Authority string          `json:"authority"`
	} `json:"files"`
	Latest aiIssue `json:"latest_issue"`
}

type aiBoard struct {
	Machines []aiMachine `json:"machines"`
}

func (m aiMachine) settingsApplied(revision int64) bool {
	return m.PolicyID == aiSettingPolicy && revision > 0 && m.PolicyRevision == revision && m.Verdict == "applied"
}

func (m aiMachine) delivered(digest string) bool {
	return m.Effective.Role == aiRoleName && m.Effective.Revision == 1 && m.Effective.Digest == digest &&
		m.Delivered.State == "delivered" && m.Latest.Revision > 0 && m.Latest.Digest != ""
}

func (m aiMachine) firstApply(assigned aiMachine) bool {
	if !m.delivered(assigned.Effective.Digest) || m.Latest != assigned.Latest ||
		m.Helper.State != "partial" || m.Helper.Version == "" || m.Applied != (aiReceipt{"problem", "partial"}) {
		return false
	}
	var role, settings bool
	for _, file := range m.Files {
		switch file.FileID {
		case aipolicy.FileRole:
			role = file.Result == "applied"
		case aipolicy.FileClaudeSettings:
			settings = file.Result == "takeover_required"
		}
	}
	return role && settings
}

func (m aiMachine) takenOver(assigned aiMachine) bool {
	if !m.delivered(assigned.Effective.Digest) || m.Latest != assigned.Latest ||
		m.Helper.State != "applied" || m.Applied.State != "applied" || m.Checked.State != "matches" || !m.InEffect {
		return false
	}
	for _, file := range m.Files {
		if file.FileID == aipolicy.FileClaudeSettings {
			return file.Result == "applied" && file.Authority == "taken_over"
		}
	}
	return false
}

func (m aiMachine) revoked(previous aiIssue) bool {
	return m.Effective.Role == "" && m.Effective.Digest == "" && m.Delivered.State == "none" &&
		m.Latest.Revision > previous.Revision && m.Latest.Digest != "" && m.Latest.Digest != previous.Digest &&
		m.Helper.State == "applied"
}

func (m aiMachine) notInstalled(revoked aiIssue) bool {
	return m.Latest == revoked && m.Delivered.State == "none" && m.Helper.State == "not_installed"
}

func (r *aiPolicyRun) wait(name string, poll func() (bool, error)) error {
	start := time.Now()
	defer func() { r.record("%s wait %s", name, time.Since(start).Round(time.Millisecond)) }()
	deadline := start.Add(aiPolicyLimit)
	for time.Now().Before(deadline) {
		done, err := poll()
		if done || err != nil {
			return err
		}
		time.Sleep(min(aiPolicyPoll, time.Until(deadline)))
	}
	return fmt.Errorf("%s timed out after %s", name, aiPolicyLimit)
}

func (r *aiPolicyRun) waitReport(name string, ready func(aiMachine) bool) (aiMachine, error) {
	return r.waitBoard(name, r.forMachine("ai-policy"), ready)
}

func (r *aiPolicyRun) waitBoard(name, route string, ready func(aiMachine) bool) (aiMachine, error) {
	var last aiMachine
	var report []byte
	err := r.wait(name, func() (bool, error) {
		var board aiBoard
		data, err := r.hub.aiGet(route, &board)
		if err != nil {
			return false, err
		}
		report = data
		for _, m := range board.Machines {
			if m.MachineID == r.machine {
				last = m
				return ready(m), nil
			}
		}
		return false, nil
	})
	if report != nil {
		var compact bytes.Buffer
		if e := json.Compact(&compact, report); e != nil {
			return last, errors.Join(err, e)
		}
		r.lastReport = compact.String()
		err = errors.Join(err, r.log("report", name, compact.Bytes()))
	}
	return last, err
}

func (r *aiPolicyRun) log(kind, header string, data []byte) error {
	f, err := os.OpenFile(filepath.Join(r.work, "ai-policy-"+kind+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "=== %s ===\n%s\n", header, data)
	return errors.Join(err, f.Close())
}

func (p aiPaths) checkFirstApply() error {
	settings, err := os.ReadFile(p.settings)
	if err != nil {
		return err
	}
	if string(settings) != aiAdminFile {
		return errors.New("administrator file changed before takeover")
	}
	data, err := os.ReadFile(p.role)
	if err != nil {
		return err
	}
	var role aipolicy.RoleFile
	if err := json.Unmarshal(data, &role); err != nil {
		return err
	}
	if role.Schema != aipolicy.RoleFileSchema {
		return fmt.Errorf("role file schema %q, want %q", role.Schema, aipolicy.RoleFileSchema)
	}
	return nil
}

// After takeover only the values matter. A nil role requires both MCP
// keys to be absent, including after uninstall.
func (p aiPaths) checkSettings(role *aipolicy.Role) error {
	data, err := os.ReadFile(p.settings)
	if err != nil {
		return err
	}
	var got, want map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(aiAdminFile), &want); err != nil {
		return err
	}
	for key, value := range aipolicy.ClaudeTarget(role).Values {
		want[key] = value
	}
	for _, key := range []string{"permissions", "allowedMcpServers", "deniedMcpServers"} {
		raw, present := got[key]
		expected, required := want[key]
		if present != required {
			return fmt.Errorf("%s: %s present=%t, want %t", p.settings, key, present, required)
		}
		if present {
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			canonical, err := json.Marshal(value)
			if err != nil || !bytes.Equal(canonical, expected) {
				return fmt.Errorf("%s: unexpected %s value", p.settings, key)
			}
		}
	}
	return nil
}

func (r *aiPolicyRun) checkRevocation(issue aiIssue) error {
	if err := r.paths.checkSettings(nil); err != nil {
		return err
	}
	if _, err := os.Lstat(r.paths.role); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("expected %s absent after revocation (%v)", r.paths.role, err)
	}
	data, err := os.ReadFile(filepath.Join(r.paths.status, aipolicy.HelperStatusName))
	if err != nil {
		return err
	}
	var status model.AIHelperStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return err
	}
	if status.EnvelopeDigest != issue.Digest || status.IssueRevision != issue.Revision {
		return errors.New("helper status does not match the revocation")
	}
	for _, id := range []aipolicy.FileID{aipolicy.FileClaudeSettings, aipolicy.FileRole} {
		result := ""
		for _, file := range status.Files {
			if file.FileID == string(id) {
				result = file.Result
			}
		}
		if result == "" {
			return fmt.Errorf("missing revocation result for %s", id)
		}
		r.record("revocation %s result=%s", id, result)
	}
	return nil
}

// Only the watcher touches these maps until stop has joined it. Matching
// by digest and job lets polling begin before either result is known.
type aiDeliveries struct {
	bundles  []aiBundle
	statuses map[string]time.Time
	results  map[string]time.Time
	grant    time.Time
	problems map[string]bool
}

type aiBundle struct {
	content, digest string
	modified        time.Time
}

func (d *aiDeliveries) bundleTime(digest string) time.Time {
	for _, b := range d.bundles {
		if b.digest == digest {
			return b.modified
		}
	}
	return time.Time{}
}

func newAIDeliveries() *aiDeliveries {
	return &aiDeliveries{
		statuses: make(map[string]time.Time),
		results:  make(map[string]time.Time),
		problems: make(map[string]bool),
	}
}

func watchAIDeliveries(paths aiPaths, key ed25519.PublicKey) func() *aiDeliveries {
	stop, done := make(chan struct{}), make(chan struct{})
	d := newAIDeliveries()
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			d.poll(paths, key)
			select {
			case <-ticker.C:
			case <-stop:
				d.poll(paths, key)
				return
			}
		}
	}()
	return sync.OnceValue(func() *aiDeliveries {
		close(stop)
		<-done
		return d
	})
}

// Read bytes and modification time from the same handle across atomic
// replacements. Keep one copy of each error, including missing files.
func readAIFile(path string) ([]byte, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	body, err := io.ReadAll(f)
	return body, info.ModTime(), err
}

func (d *aiDeliveries) poll(paths aiPaths, key ed25519.PublicKey) {
	for _, name := range []string{aipolicy.InboxBundleName, aipolicy.InboxGrantName, aipolicy.HelperStatusName, aipolicy.HelperRestoreName} {
		dir := paths.inbox
		if name == aipolicy.HelperStatusName || name == aipolicy.HelperRestoreName {
			dir = paths.status
		}
		body, modified, err := readAIFile(filepath.Join(dir, name))
		if err == nil {
			err = d.observe(name, body, modified, key)
		}
		if err != nil {
			d.problems[name+": "+err.Error()] = true
		}
	}
}

func (d *aiDeliveries) observe(name string, body []byte, modified time.Time, key ed25519.PublicKey) error {
	var times map[string]time.Time
	var id string
	switch name {
	case aipolicy.InboxBundleName:
		content := aipolicy.Digest(body)
		for _, b := range d.bundles {
			if b.content == content {
				return nil
			}
		}
		bundle, err := aipolicy.OpenBundle(body, key)
		if err != nil {
			return err
		}
		d.bundles = append(d.bundles, aiBundle{content, bundle.Digest, modified})
		return nil
	case aipolicy.InboxGrantName:
		if d.grant.IsZero() {
			d.grant = modified
		}
		return nil
	case aipolicy.HelperStatusName:
		var status model.AIHelperStatus
		if err := json.Unmarshal(body, &status); err != nil {
			return err
		}
		times, id = d.statuses, status.EnvelopeDigest
	case aipolicy.HelperRestoreName:
		var result aipolicy.RestoreResult
		if err := json.Unmarshal(body, &result); err != nil {
			return err
		}
		times, id = d.results, result.JobID
	}
	if id != "" && times[id].IsZero() {
		times[id] = modified
	}
	return nil
}

func aiDeliveryDelay(goos string, sent, received time.Time) (time.Duration, error) {
	if sent.IsZero() || received.IsZero() {
		return 0, errors.New("delivery not observed")
	}
	limit := aiDeliveryLimitDarwin
	if goos == "windows" {
		limit = aiDeliveryLimitWindows
	}
	delay := received.Sub(sent)
	if delay < 0 || delay > limit {
		return delay, fmt.Errorf("delivery delay %s outside 0 to %s", delay, limit)
	}
	return delay, nil
}

func (r *aiPolicyRun) checkDeliveries(goos string, d *aiDeliveries, assigned, job, revoked string) error {
	var err error
	for _, delivery := range []struct {
		name           string
		sent, received time.Time
	}{
		{"assignment", d.bundleTime(assigned), d.statuses[assigned]},
		{"grant", d.grant, d.results[job]},
		{"revocation", d.bundleTime(revoked), d.statuses[revoked]},
	} {
		delay, problem := aiDeliveryDelay(goos, delivery.sent, delivery.received)
		if !delivery.sent.IsZero() && !delivery.received.IsZero() {
			r.record("%s delivery %s", delivery.name, delay)
		}
		if problem != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", delivery.name, problem))
		}
	}
	return err
}
