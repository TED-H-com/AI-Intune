package operatorclient

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var errAIResponse = errors.New("operator client: invalid AI policy response")

func (c *Client) aiRead(ctx context.Context, path string, body, out any) error {
	var response operatorRawResponse
	var err error
	if body == nil {
		req, e := c.newOperatorRequest(ctx, http.MethodGet, "/v1/operator/"+path, nil)
		if e != nil {
			return e
		}
		response, err = c.doRaw(req)
	} else {
		response, err = c.postSettingJSON(ctx, "/v1/operator/"+path, "", body)
	}
	if err != nil {
		return err
	}
	if response.status != http.StatusOK {
		return fmt.Errorf("operator client: AI policy request returned HTTP %d", response.status)
	}
	if err = validateSettingReadHeaders(response.header); err != nil {
		return err
	}
	if decodeStrictJSONDocument(response.body, "AI policy", out) != nil {
		return errAIResponse
	}
	return nil
}

func (c *Client) aiApply(ctx context.Context, path, key, digest string, body, out any) (bool, bool, error) {
	if !validSettingIdempotencyKey(key) || !validSHA256Digest(digest) {
		return false, false, errors.New("operator client: invalid AI policy write coordinates")
	}
	response, err := c.postSettingJSON(ctx, "/v1/operator/"+path, key, body)
	if err != nil {
		return false, false, err
	}
	replayed, err := validateSettingWriteHeaders(response)
	if err != nil {
		return false, false, err
	}
	if decodeStrictJSONDocument(response.body, "AI policy", out) != nil {
		return false, false, errAIResponse
	}
	return response.status == http.StatusCreated, replayed, nil
}

func validAIRevision(r store.AIRoleRevision) bool {
	_, err := time.Parse(time.RFC3339, r.CreatedAt)
	return err == nil && r.Revision > 0 && validSHA256Digest(r.Digest)
}

func validAIScope(a store.AIRoleAssignment) bool {
	if a.AssignmentRevision < 1 || a.ScopeID == "" || (a.ScopeType != "channel" && a.ScopeType != "machine") {
		return false
	}
	if a.Mode == "role" {
		return a.Role != "" && a.RoleRevision > 0 && validSHA256Digest(a.RoleDigest)
	}
	return (a.Mode == "none" || (a.Mode == "inherit" && a.ScopeType == "machine")) && a.Role == "" && a.RoleRevision == 0 && a.RoleDigest == ""
}

func (c *Client) AIRoles(ctx context.Context) (store.AIRoleList, error) {
	var out store.AIRoleList
	if err := c.aiRead(ctx, "ai-roles", nil, &out); err != nil {
		return out, err
	}
	if out.Roles == nil || out.Assignments == nil {
		return out, errAIResponse
	}
	switch out.Signing.State {
	case "configured":
		key, err := aipolicy.ParsePublicKey(out.Signing.PublicKey)
		if err != nil || aipolicy.KeyID(key) != out.Signing.KeyID {
			return out, errAIResponse
		}
	case "not_configured":
		if out.Signing.KeyID != "" || out.Signing.PublicKey != "" {
			return out, errAIResponse
		}
	default:
		return out, errAIResponse
	}
	for _, r := range out.Roles {
		if r.Role == "" || !validAIRevision(r.AIRoleRevision) || r.AssignmentCount < 0 {
			return out, errAIResponse
		}
	}
	for _, a := range out.Assignments {
		if !validAIScope(a) {
			return out, errAIResponse
		}
	}
	return out, nil
}

func (c *Client) AIRole(ctx context.Context, role string, revision int64) (store.AIRoleDetail, error) {
	var out store.AIRoleDetail
	if role == "" || strings.ContainsAny(role, "./") || revision < 0 {
		return out, errors.New("operator client: invalid AI role selection")
	}
	path := "ai-roles/" + url.PathEscape(role)
	if revision > 0 {
		path += "?revision=" + strconv.FormatInt(revision, 10)
	}
	if err := c.aiRead(ctx, path, nil, &out); err != nil {
		return out, err
	}
	raw, err := aipolicy.Canonical(out.Document)
	if err != nil || out.Document.Role != role || len(out.Revisions) == 0 || len(out.Targets) != len(aipolicy.Targets()) {
		return out, errAIResponse
	}
	if revision == 0 {
		revision = out.Revisions[0].Revision
	}
	found := false
	for _, r := range out.Revisions {
		if !validAIRevision(r) {
			return out, errAIResponse
		}
		if r.Revision == revision {
			found = r.Digest == aipolicy.Digest(raw)
		}
	}
	if !found || out.Document.Revision != revision {
		return out, errAIResponse
	}
	return out, nil
}

func (c *Client) PreviewAIRole(ctx context.Context, req store.AIRoleRequest) (store.AIRolePreview, error) {
	var out store.AIRolePreview
	draft, err := aipolicy.DecodeDraft(req.Draft)
	if err != nil {
		return out, err
	}
	if err = c.aiRead(ctx, "ai-roles/preview", req, &out); err != nil {
		return out, err
	}
	raw, err := aipolicy.Canonical(out.Document)
	next := out.CurrentRevision + 1
	if out.Unchanged {
		next--
	}
	if err != nil || !aipolicy.SameContent(draft, out.Document) || out.Revision != out.Document.Revision || out.Revision != next ||
		out.Digest != aipolicy.Digest(raw) || !validSHA256Digest(out.PreviewDigest) || out.OlderAssignments < 0 || len(out.Targets) != len(aipolicy.Targets()) {
		return out, errAIResponse
	}
	return out, nil
}

func (c *Client) PublishAIRole(ctx context.Context, key string, req store.AIRoleRequest) (store.AIRoleResult, error) {
	var out store.AIRoleResult
	draft, err := aipolicy.DecodeDraft(req.Draft)
	if err != nil {
		return out, err
	}
	if req.ExpectedRevision == nil {
		return out, errors.New("operator client: expected revision required")
	}
	created, replayed, err := c.aiApply(ctx, "ai-roles", key, req.PreviewDigest, req, &out)
	if err != nil {
		return out, err
	}
	draft.Revision = *req.ExpectedRevision + 1
	if out.Unchanged {
		draft.Revision--
	}
	raw, err := aipolicy.Canonical(draft)
	if err != nil || out.Replayed != replayed || created == (out.Replayed || out.Unchanged) ||
		out.Role != draft.Role || out.Revision != draft.Revision || out.Digest != aipolicy.Digest(raw) {
		return out, errAIResponse
	}
	return out, nil
}

func (c *Client) PreviewAIAssignment(ctx context.Context, req store.AIAssignmentRequest) (store.AIAssignmentPreview, error) {
	var out store.AIAssignmentPreview
	if err := c.aiRead(ctx, "ai-role-assignments/preview", req, &out); err != nil {
		return out, err
	}
	if out.CurrentRevision < 0 || out.AssignmentRevision != out.CurrentRevision+1 || out.Machines == nil ||
		!validSHA256Digest(out.PreviewDigest) || (req.Mode == "role") != validSHA256Digest(out.RoleDigest) {
		return out, errAIResponse
	}
	if req.ScopeType == "machine" && (len(out.Machines) != 1 || out.Machines[0].MachineID != req.ScopeID) {
		return out, errAIResponse
	}
	for _, m := range out.Machines {
		switch m.Eligibility {
		case "managed", "monitor_only", "retired", "agent_update_required":
		default:
			return out, errAIResponse
		}
		if !validEffectiveAI(m.Before) || !validEffectiveAI(m.After) {
			return out, errAIResponse
		}
	}
	return out, nil
}

func (c *Client) AssignAIRole(ctx context.Context, key string, req store.AIAssignmentRequest) (store.AIAssignmentResult, error) {
	var out store.AIAssignmentResult
	if req.ExpectedAssignmentRevision == nil {
		return out, errors.New("operator client: expected assignment revision required")
	}
	created, replayed, err := c.aiApply(ctx, "ai-role-assignments", key, req.PreviewDigest, req, &out)
	if err != nil {
		return out, err
	}
	a := out.Assignment
	if out.Replayed != replayed || created == replayed || !validAIScope(a) || a.Mode != req.Mode || a.ScopeID != req.ScopeID ||
		a.ScopeType != req.ScopeType || a.Role != req.Role || a.RoleRevision != req.RoleRevision || a.AssignmentRevision != *req.ExpectedAssignmentRevision+1 {
		return out, errAIResponse
	}
	return out, nil
}

func validEffectiveAI(e store.EffectiveAIRole) bool {
	if e.Source == "none" {
		return e == (store.EffectiveAIRole{Source: "none"})
	}
	if (e.Source != "machine" && e.Source != "channel") || e.ScopeID == "" || e.AssignmentRevision < 1 {
		return false
	}
	if e.Role == "" {
		return e.Revision == 0 && e.Digest == ""
	}
	return e.Revision > 0 && validSHA256Digest(e.Digest)
}

func validAIApplied(r store.AIReceipt) bool {
	switch r.State {
	case "none", "pending", "monitor_only", "helper_not_installed", "disabled", "expired", "applied":
		return r.Error == ""
	case "rejected":
		return r.Error == "config_invalid" || slices.Contains(model.AIPolicyRejectCodes, r.Error)
	case "problem":
		return r.Error == "partial" || r.Error == "status_unreadable"
	}
	return false
}

func validAIHelper(h store.AIHelperReport) bool {
	switch h.State {
	case "unreported":
		return h == (store.AIHelperReport{State: "unreported"})
	case model.AIHelperNotInstalled, model.AIHelperConfigUnusable, "status_unavailable":
		if h.Version != "" {
			return false
		}
	default:
		if !slices.Contains(model.AIHelperStates, h.State) || len(h.Version) > 64 {
			return false
		}
		for i := range len(h.Version) {
			if h.Version[i] < ' ' || h.Version[i] > '~' {
				return false
			}
		}
	}
	if h.Error != "" && h.State != "rejected" {
		return false
	}
	observed, err := time.Parse(time.RFC3339, h.ObservedAt)
	return err == nil && observed.Location() == time.UTC
}

func validAIFile(f store.AIFileReport) bool {
	if f.Result != "" && (f.FileID == "codex/requirements" || !slices.Contains(model.AIHelperFileResults, f.Result)) {
		return false
	}
	if f.Authority != "" && (f.Result == "" || (f.Authority != "created" && f.Authority != "taken_over" && f.Authority != "none")) {
		return false
	}
	hasPath := f.PathState != ""
	if (hasPath && !model.AIFileContentValid(f.FileID, f.PathState, f.Content)) ||
		(f.Content != "") != hasPath || (f.Secret != "") != hasPath {
		return false
	}
	for _, category := range f.Drift {
		if !slices.Contains(model.AIDriftCategories, category) {
			return false
		}
	}
	switch f.Secret {
	case "", "none", "not_checked":
		return len(f.SecretCategories) == 0
	case "found":
		for _, category := range f.SecretCategories {
			if !slices.Contains(model.AISecretCategories, category) {
				return false
			}
		}
		return true
	}
	return false
}

func validAIFiles(m store.AIMachineReport, filtered bool) bool {
	if !filtered {
		return m.Files == nil
	}
	if m.Delivered.State == "none" {
		return len(m.Files) == 0
	}
	if len(m.Files) != len(model.AIFileIDs) {
		return false
	}
	for i, f := range m.Files {
		if f.FileID != model.AIFileIDs[i] || !validAIFile(f) {
			return false
		}
	}
	return true
}

func (c *Client) AIPolicyReport(ctx context.Context, machine string) (store.AIPolicyReport, error) {
	var out store.AIPolicyReport
	path := "ai-policy"
	if machine != "" {
		path += "?machine=" + url.QueryEscape(machine)
	}
	if err := c.aiRead(ctx, path, nil, &out); err != nil {
		return out, err
	}
	if out.Machines == nil || (machine != "" && len(out.Machines) > 1) {
		return out, errAIResponse
	}
	for _, m := range out.Machines {
		if m.MachineID == "" || (machine != "" && m.MachineID != machine) || !validEffectiveAI(m.Effective) {
			return out, errAIResponse
		}
		if l := m.Latest; l != nil {
			issued, err := time.Parse(time.RFC3339, l.IssuedAt)
			if machine == "" || err != nil || l.Revision <= 0 || l.ExpiresAt != aipolicy.FormatTime(issued.Add(aipolicy.MaxValidity)) ||
				!validSHA256Digest(l.Digest) || (l.Execution != "managed" && l.Execution != "monitor_only") {
				return out, errAIResponse
			}
		}
		switch m.Delivered.State {
		case "none", "pending", "monitor_only", "delivered", "agent_update_required":
			if m.Delivered.Error != "" {
				return out, errAIResponse
			}
		case "rejected":
			if !slices.Contains(model.AIPolicyRejectCodes, m.Delivered.Error) {
				return out, errAIResponse
			}
		default:
			return out, errAIResponse
		}
		if !validAIApplied(m.Applied) || m.Checked.Error != "" {
			return out, errAIResponse
		}
		switch m.Checked.State {
		case "none", "pending", "matches", "problem":
		default:
			return out, errAIResponse
		}
		if m.InEffect && (m.Delivered.State != "delivered" || m.Applied.State != "applied" || m.Checked.State != "matches") {
			return out, errAIResponse
		}
		if !validAIHelper(m.Helper) || !validAIFiles(m, machine != "") {
			return out, errAIResponse
		}
	}
	return out, nil
}

func (c *Client) AIHelperInstall(ctx context.Context, machine string) (operator.AIHelperInstall, error) {
	var out operator.AIHelperInstall
	if err := c.aiRead(ctx, "ai-policy/helper-install?machine="+url.QueryEscape(machine), nil, &out); err != nil {
		return operator.AIHelperInstall{}, err
	}
	if !validAIHelperInstall(out, machine) {
		return operator.AIHelperInstall{}, errAIResponse
	}
	return out, nil
}

// The Hub signs download links with its public URL, which can differ from
// the API address this client uses.
func validAIHelperInstall(d operator.AIHelperInstall, machine string) bool {
	if d.SchemaVersion != 1 || d.MachineID != machine || !aipolicy.ValidMachineID(machine) ||
		!validArtifactFetchSHA256(d.SHA256) || d.SizeBytes <= 0 || d.SizeBytes > 64<<20 ||
		(d.Platform.Arch != "amd64" && d.Platform.Arch != "arm64") {
		return false
	}
	switch d.Platform.OS {
	case "windows":
		if d.Shell != "powershell" || d.FileName != "clawctl-policy-helper.exe" {
			return false
		}
	case "linux", "darwin":
		if d.Shell != "sh" || d.FileName != "clawctl-policy-helper" {
			return false
		}
	default:
		return false
	}
	expires, err := time.Parse(time.RFC3339, d.ExpiresAt)
	if err != nil || d.ExpiresAt != expires.UTC().Format(time.RFC3339) {
		return false
	}
	u, err := url.Parse(d.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !validHelperHost(u.Host) {
		return false
	}
	prefix := u.Scheme + "://" + u.Host + "/v1/ai-policy/helper/" + d.Platform.OS + "-" + d.Platform.Arch + "?expires=" + strconv.FormatInt(expires.Unix(), 10) + "&sig="
	sig, ok := strings.CutPrefix(d.URL, prefix)
	if !ok || len(sig) != 43 {
		return false
	}
	if mac, err := base64.RawURLEncoding.Strict().DecodeString(sig); err != nil || len(mac) != 32 {
		return false
	}
	_, tail, ok := strings.Cut(d.Command, " --key '")
	key, _, closed := strings.Cut(tail, "'")
	if !ok || !closed {
		return false
	}
	_, err = aipolicy.ParsePublicKey(key)
	return err == nil && d.Command == d.CommandForKey(key)
}

// validHelperHost admits host names, IP literals and ports, so the link stays
// inside the single-quoted strings of the install command.
func validHelperHost(host string) bool {
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune(".-:[]", rune(c)) {
			return false
		}
	}
	return host != ""
}
