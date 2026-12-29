package aipolicy

import (
	"regexp"
	"strings"
)

const (
	UsageReceiverAddr = "127.0.0.1:19877"
	UsageReceiverPath = "/v1/metrics"
)

// UsageModelOther is the model of every usage record whose identifier is not
// a recognised Claude model.
const UsageModelOther = "other"

var (
	families = []string{"opus", "sonnet", "haiku", "fable"}

	usageModel       = regexp.MustCompile(`^claude-(` + strings.Join(families, "|") + `)-[0-9]{1,2}(-[0-9]{1,2})?(-[0-9]{8})?(\[1m\])?$`)
	usageLegacyModel = regexp.MustCompile(`^claude-[0-9]{1,2}(-[0-9]{1,2})?-(` + strings.Join(families, "|") + `)(-[0-9]{8})?$`)
	usagePrefix      = regexp.MustCompile(`^((us|eu|apac|global)\.)?anthropic\.`)
	usageVersion     = regexp.MustCompile(`-v[0-9]{1,3}:[0-9]{1,3}$`)
	usageDate        = regexp.MustCompile(`@([0-9]{8})$`)
	usageSessionRef  = regexp.MustCompile(`^hmac:[0-9a-f]{32}$`)
)

// NormalizeUsageModel maps a model attribute to a recognised Claude model
// identifier or UsageModelOther.
func NormalizeUsageModel(raw string) string {
	model := strings.ToLower(raw)
	model = usagePrefix.ReplaceAllString(model, "")
	model = usageVersion.ReplaceAllString(model, "")
	model = usageDate.ReplaceAllString(model, "-$1")
	if ValidUsageModel(model) && model != UsageModelOther {
		return model
	}
	return UsageModelOther
}

// ValidUsageModel reports whether model is a normalised usage model.
func ValidUsageModel(model string) bool {
	return model == UsageModelOther || usageModel.MatchString(model) || usageLegacyModel.MatchString(model)
}

// ValidUsageSessionRef reports whether ref is empty or an HMAC session reference.
func ValidUsageSessionRef(ref string) bool {
	return ref == "" || usageSessionRef.MatchString(ref)
}
