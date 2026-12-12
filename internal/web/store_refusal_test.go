package web

import (
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The Store writes these refusals in English; the configuration, compliance
// and Apps pages name each one in their own language instead of falling back
// to the bare code.
func TestStoreRefusalsReadInThePageLanguage(t *testing.T) {
	for _, code := range []string{
		store.OperatorCodeSettingPolicyConflict, store.OperatorCodeSettingPolicyNotFound,
		store.OperatorCodeSettingPreviewStale, store.OperatorCodeSettingScopeInvalid,
		store.OperatorCodeCompliancePolicyConflict, store.OperatorCodeCompliancePolicyNotFound,
		store.OperatorCodeCompliancePreviewStale, store.OperatorCodeComplianceScopeInvalid,
		store.OperatorCodeCatalogManifestInvalid, store.OperatorCodeCatalogAdapterUnsupported,
		store.OperatorCodeCatalogArtifactUnavailable, store.OperatorCodeCatalogArtifactMismatch,
		store.OperatorCodeCatalogManifestConflict, store.OperatorCodeCatalogCapacity,
		store.OperatorCodeCatalogPreviewStale, store.OperatorCodeCatalogConfirmationMismatch,
		store.OperatorCodeCatalogDependencyInvalid,
		store.OperatorCodeMachineProfileInvalid, store.OperatorCodeMachineProfileUnresolvable,
		store.OperatorCodeMachineProfileConflict, store.OperatorCodeMachineProfileCapacity,
		store.OperatorCodeMachineProfilePreviewStale, store.OperatorCodeMachineProfileConfirmationMismatch,
		store.OperatorCodeMachineProfileNotFound,
		store.OperatorCodeProfileAssignmentInvalid, store.OperatorCodeProfileAssignmentPreviewStale,
		store.OperatorCodeMachinePlatformUnknown, store.OperatorCodeMachinePlatformUnsupported,
	} {
		err := &store.OperatorRequestError{Code: code, Detail: "An English sentence the Store wrote."}
		texts := operatorRefusal(err)
		zh := mustTextOf(t, texts[len(texts)-1], navigationLocaleTraditionalChinese)
		if !hasHan(zh) || strings.Contains(zh, code) {
			t.Errorf("%s reads %q in Traditional Chinese, want catalog text", code, zh)
		}
		if en := mustTextOf(t, texts[len(texts)-1], navigationLocaleEnglish); hasHan(en) || strings.Contains(en, code) {
			t.Errorf("%s reads %q in English, want catalog text", code, en)
		}
	}
}
