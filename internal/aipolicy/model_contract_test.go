package aipolicy_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// The model package carries the wire sets without importing aipolicy.
// These checks keep the two in step.
func TestModelContract(t *testing.T) {
	if model.AIFileRestoreJobKind != aipolicy.RestoreJobKind {
		t.Fatalf("restore kind %q, model %q", aipolicy.RestoreJobKind, model.AIFileRestoreJobKind)
	}
	var ids []string
	for _, target := range aipolicy.Targets() {
		ids = append(ids, string(target.ID))
		// The helper status lists writable files only; the model names the
		// one verify-only file explicitly.
		if target.Writable() != (target.ID != aipolicy.FileCodexRequirements) {
			t.Fatalf("%s: writable = %v", target.ID, target.Writable())
		}
	}
	if !slices.Equal(ids, model.AIFileIDs) {
		t.Fatalf("file ids %v, model %v", ids, model.AIFileIDs)
	}

	codes := []aipolicy.Code{
		aipolicy.CodeRoleInvalid, aipolicy.CodeBundleInvalid, aipolicy.CodeSignatureInvalid, aipolicy.CodeKeyMismatch,
		aipolicy.CodeMachineMismatch, aipolicy.CodeRevisionRollback, aipolicy.CodeNotYetValid, aipolicy.CodeExpired,
	}
	if len(codes) != len(model.AIPolicyRejectCodes) {
		t.Fatalf("codes %v, model %v", codes, model.AIPolicyRejectCodes)
	}
	for _, code := range codes {
		if !slices.Contains(model.AIPolicyRejectCodes, string(code)) {
			t.Fatalf("code %s is not in the model", code)
		}
	}

	all := "-----BEGIN RSA PRIVATE KEY----- sk-ant-" + strings.Repeat("a", 20) + " Bearer " + strings.Repeat("b", 20) +
		" eyJ" + strings.Repeat("c", 10) + "." + strings.Repeat("d", 10) + "." + strings.Repeat("e", 10) + " AKIA" + strings.Repeat("F", 16)
	if got := aipolicy.ScanSecrets([]byte(all)).Categories; !slices.Equal(got, model.AISecretCategories) {
		t.Fatalf("secret categories %v, model %v", got, model.AISecretCategories)
	}

	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	target := aipolicy.Projection{
		Keys:   []string{"permissions.allow", "permissions.deny", "env.A", "env.B"},
		Values: map[string]json.RawMessage{"permissions.allow": raw(`[{"a":1},{"b":2}]`), "permissions.deny": raw(`[{"c":3}]`), "env.A": raw(`"1"`), "env.B": raw(`"2"`)},
	}
	got := aipolicy.Projection{
		Keys:   target.Keys,
		Values: map[string]json.RawMessage{"permissions.allow": raw(`[{"b":2},{"a":1}]`), "permissions.deny": raw(`[{"d":4}]`), "env.A": raw(`"9"`)},
	}
	d := aipolicy.ClaudeDrift(got, target)
	for i, category := range d.Categories {
		if !slices.Contains(model.AIDriftCategories, category) ||
			(i > 0 && slices.Index(model.AIDriftCategories, category) <= slices.Index(model.AIDriftCategories, d.Categories[i-1])) {
			t.Fatalf("drift categories %v, model %v", d.Categories, model.AIDriftCategories)
		}
	}
	if len(d.Categories) < 4 {
		t.Fatalf("drift categories %v", d.Categories)
	}

	key := make([]byte, 32)
	digest := "sha256:" + strings.Repeat("a", 64)
	check := model.AIFileCheck{Schema: "ai-file-check/v1", RulesetVersion: aipolicy.RulesetVersion, IssueRevision: 1, EnvelopeDigest: digest}
	for _, id := range model.AIFileIDs {
		check.Files = append(check.Files, model.AIFileCheckFile{
			FileID: id, PathState: "regular", CheckToken: aipolicy.CheckToken(key, []byte(id)), Content: "matches",
			Secret: model.AIFileSecret{Status: "none"},
		})
	}
	if !check.Valid() {
		t.Fatalf("file check with aipolicy tokens is invalid: %+v", check)
	}
	status := model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "dev", State: "applied", Enabled: true,
		KeyID: aipolicy.KeyID(make([]byte, 32)), MachineID: "m1", IssueRevision: 1, EnvelopeDigest: digest,
		CheckedAt: aipolicy.FormatTime(time.Date(2026, 12, 29, 10, 0, 0, 500, time.FixedZone("x", 3600))),
		Files: []model.AIHelperFile{{
			FileID: string(aipolicy.FileRole), Result: "applied", Authority: "created",
			Version: aipolicy.Version(key, "id", 1, 2, []byte("x")),
		}},
	}
	if !status.Valid() {
		t.Fatalf("status with aipolicy key id, version and time is invalid: %+v", status)
	}
}
