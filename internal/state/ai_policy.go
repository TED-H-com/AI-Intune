package state

import "github.com/TED-H-com/AI-Intune/internal/phrase"

// AIPolicyFacts is the endpoint's evidence about the AI policy of the
// machine's current role. Nil when the machine has none.
type AIPolicyFacts struct {
	Managed          bool          // the current issue's execution is managed
	EnvelopeRejected string        // the agent's rejection code; empty when none
	HelperRejected   string        // the helper's rejection code or config_invalid; empty when none
	Files            []AIFileFacts // the managed files in policy order
}

// AIFileFacts is the evidence about one managed file. A field is empty when
// no counted report carries it.
type AIFileFacts struct {
	FileID    string
	PathState string // file check path state
	Content   string // file check content
	Secret    string // file check secret status
	Token     string // check_token[3:15] when Secret is found
	Result    string // helper result
}

var aiRejectionSentences = map[string]struct{ agent, helper phrase.Code }{
	"bundle_invalid":    {sayAIAgentRejectedBundleInvalid, sayAIHelperRejectedBundleInvalid},
	"signature_invalid": {sayAIAgentRejectedSignatureInvalid, sayAIHelperRejectedSignatureInvalid},
	"key_mismatch":      {sayAIAgentRejectedKeyMismatch, sayAIHelperRejectedKeyMismatch},
	"machine_mismatch":  {sayAIAgentRejectedMachineMismatch, sayAIHelperRejectedMachineMismatch},
	"revision_rollback": {sayAIAgentRejectedRevisionRollback, sayAIHelperRejectedRevisionRollback},
	"not_yet_valid":     {sayAIAgentRejectedNotYetValid, sayAIHelperRejectedNotYetValid},
	"expired":           {sayAIAgentRejectedExpired, sayAIHelperRejectedExpired},
	"role_invalid":      {sayAIAgentRejectedRoleInvalid, sayAIHelperRejectedRoleInvalid},
	"config_invalid":    {helper: sayAIHelperRejectedConfigInvalid},
}

func aiPolicyFindings(a *AIPolicyFacts) []Finding {
	if a == nil {
		return nil
	}
	var found []Finding
	if code := aiRejectionSentences[a.EnvelopeRejected].agent; code != "" {
		found = append(found, Finding{
			Kind: "config", Code: "config.ai-policy-rejected", Subject: "envelope",
			Severity: 2, Message: say(phrase.P(code)),
		})
	}
	if code := aiRejectionSentences[a.HelperRejected].helper; code != "" {
		found = append(found, Finding{
			Kind: "config", Code: "config.ai-policy-rejected", Subject: "helper",
			Severity: 2, Message: say(phrase.P(code)),
		})
	}
	for _, file := range a.Files {
		if a.Managed && (file.FileID == "claude-code/managed-settings" || file.FileID == "clawctl/ai-role") {
			if code := file.unsafeSentence(); code != "" {
				found = append(found, Finding{
					Kind: "config", Code: "config.ai-file-unsafe", Subject: file.FileID,
					Severity: 2, Message: say(phrase.P(code, file.FileID)),
				})
			} else if code := file.unreadableSentence(); code != "" {
				found = append(found, Finding{
					Kind: "config", Code: "config.ai-file-unreadable", Subject: file.FileID,
					Severity: 2, Message: say(phrase.P(code, file.FileID)),
				})
			}
		}
		if file.Secret == "found" && file.Token != "" {
			found = append(found, Finding{
				Kind: "config", Code: "config.ai-file-secret", Subject: file.FileID + "@" + file.Token,
				Severity: 2, Message: say(phrase.P(sayAIFileSecret, file.FileID)),
			})
		}
	}
	return found
}

func (f AIFileFacts) unsafeSentence() phrase.Code {
	for _, state := range []string{f.PathState, f.Result} {
		switch state {
		case "symlink":
			return sayAIFileSymlink
		case "alias":
			return sayAIFileAlias
		case "not_regular":
			return sayAIFileNotRegular
		case "too_large":
			return sayAIFileTooLarge
		case "unsafe_permissions":
			return sayAIFileUnsafePermissions
		}
	}
	return ""
}

func (f AIFileFacts) unreadableSentence() phrase.Code {
	switch {
	case f.PathState == "unreadable":
		return sayAIFileUnreadable
	case f.Content == "parse_failed":
		return sayAIFileParseFailed
	case f.Result == "unreadable":
		return sayAIFileHelperUnreadable
	case f.Result == "parse_failed":
		return sayAIFileParseFailed
	case f.Result == "write_failed":
		return sayAIFileWriteFailed
	case f.Result == "concurrent_change":
		return sayAIFileConcurrentChange
	}
	return ""
}
