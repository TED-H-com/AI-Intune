package state

import "github.com/TED-H-com/AI-Intune/internal/phrase"

// AIPolicyFacts is the endpoint's evidence about the AI policy of the
// machine's current role. Nil when the machine has none.
type AIPolicyFacts struct {
	Managed          bool          // the current issue's execution is managed
	EnvelopeRejected string        // the agent's rejection code; empty when none
	HelperRejected   string        // the helper's rejection code, config_invalid or inbox_unsafe; empty when none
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
	"inbox_unsafe":      {helper: sayAIHelperRejectedInboxUnsafe},
}

// AIRejectionSentence returns the sentence for a rejection code reported by
// the agent (helper false) or the policy helper (helper true), or "" when
// the code has none.
func AIRejectionSentence(helper bool, code string) phrase.Code {
	sentences := aiRejectionSentences[code]
	if helper {
		return sentences.helper
	}
	return sentences.agent
}

// AIFileSentences returns the sentence of each Attention finding for one
// file: the path finding first, then the credential. managed is the
// current issue's execution mode.
func AIFileSentences(managed bool, f AIFileFacts) []phrase.Code {
	var sentences []phrase.Code
	if _, sentence := f.pathOrReadSentence(managed); sentence != "" {
		sentences = append(sentences, sentence)
	}
	if f.Secret == "found" {
		sentences = append(sentences, sayAIFileSecret)
	}
	return sentences
}

func (f AIFileFacts) pathOrReadSentence(managed bool) (string, phrase.Code) {
	if !managed || (f.FileID != "claude-code/managed-settings" && f.FileID != "clawctl/ai-role") {
		return "", ""
	}
	if sentence := f.unsafeSentence(); sentence != "" {
		return "config.ai-file-unsafe", sentence
	}
	if sentence := f.unreadableSentence(); sentence != "" {
		return "config.ai-file-unreadable", sentence
	}
	if f.Result == "takeover_required" {
		return "config.ai-file-takeover", sayAIFileTakeover
	}
	if f.Result == "drifted" || f.Content == "drifted" {
		return "config.ai-file-drifted", sayAIFileDrifted
	}
	return "", ""
}

func aiPolicyFindings(a *AIPolicyFacts) []Finding {
	if a == nil {
		return nil
	}
	var found []Finding
	if code := AIRejectionSentence(false, a.EnvelopeRejected); code != "" {
		found = append(found, Finding{
			Kind: "config", Code: "config.ai-policy-rejected", Subject: "envelope",
			Severity: 2, Message: say(phrase.P(code)),
		})
	}
	if code := AIRejectionSentence(true, a.HelperRejected); code != "" {
		found = append(found, Finding{
			Kind: "config", Code: "config.ai-policy-rejected", Subject: "helper",
			Severity: 2, Message: say(phrase.P(code)),
		})
	}
	for _, file := range a.Files {
		if code, sentence := file.pathOrReadSentence(a.Managed); code != "" {
			found = append(found, Finding{
				Kind: "config", Code: code, Subject: file.FileID,
				Severity: 2, Message: say(phrase.P(sentence, file.FileID)),
			})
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
