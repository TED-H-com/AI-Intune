package artifact

import "fmt"

// EarlierBundleMaxBytes is the bundle budget recorded in Codex and Claude Code
// fetch plans previewed under the 1 GiB ledger ceiling. A recorded plan keeps
// the budget it was previewed with.
const EarlierBundleMaxBytes = int64(1 << 30)

// artifactSourcePolicyVersions is the only source-kind to policy-version mapping.
// A kind missing from this table is rejected instead of inheriting the npm policy.
var artifactSourcePolicyVersions = map[string]string{
	ArtifactSourceNPM:         FetchPolicyVersion,
	ArtifactSourceNode:        NodeRuntimeFetchPolicyVersion,
	ArtifactSourceHermesImage: HermesImageFetchPolicyVersion,
	ArtifactSourceClaudeCode:  ClaudeCodeFetchPolicyVersion,
	ArtifactSourceCodex:       CodexFetchPolicyVersion,
	ArtifactSourceGrok:        GrokFetchPolicyVersion,
	ArtifactSourceBATServer:   BATServerFetchPolicyVersion,
	ArtifactSourceAntigravity: AntigravityFetchPolicyVersion,
}

// PolicyVersionForSourceKind returns the fetch policy bound to a known source kind.
// An empty or unknown kind returns an error.
func PolicyVersionForSourceKind(sourceKind string) (string, error) {
	policy, ok := artifactSourcePolicyVersions[sourceKind]
	if !ok || policy == "" {
		return "", fmt.Errorf("%w: unknown artifact source kind", ErrInvalidFetchRequest)
	}
	return policy, nil
}

// artifactSourcePreviewBudgets is the only source-kind to preview MaxBytes
// mapping. Every budget fits the durable artifact fetch ledger; a missing kind
// is rejected.
var artifactSourcePreviewBudgets = map[string]int64{
	ArtifactSourceNPM:         DefaultArtifactMaxBytes,
	ArtifactSourceNode:        DefaultNodeRuntimeBundleMaxBytes,
	ArtifactSourceClaudeCode:  DefaultClaudeCodeBundleMaxBytes,
	ArtifactSourceCodex:       DefaultCodexBundleMaxBytes,
	ArtifactSourceGrok:        DefaultGrokBundleMaxBytes,
	ArtifactSourceBATServer:   DefaultBATServerBundleMaxBytes,
	ArtifactSourceHermesImage: DefaultHermesImageBundleMaxBytes,
	ArtifactSourceAntigravity: DefaultAntigravityBundleMaxBytes,
}

// previewBudgetForSourceKind returns the preview MaxBytes bound to a known source kind.
func previewBudgetForSourceKind(sourceKind string) (int64, error) {
	budget, ok := artifactSourcePreviewBudgets[sourceKind]
	if !ok || budget <= 0 {
		return 0, fmt.Errorf("%w: unknown artifact source kind", ErrInvalidFetchRequest)
	}
	return budget, nil
}

// RecordedBundleBudget reports whether a stored fetch operation has a valid budget.
func RecordedBundleBudget(sourceKind string, maxBytes int64) bool {
	active, ok := artifactSourcePreviewBudgets[sourceKind]
	return ok && matchesBundleBudget(sourceKind, maxBytes, active)
}

func matchesBundleBudget(sourceKind string, recorded, active int64) bool {
	if recorded == active {
		return true
	}
	return (sourceKind == ArtifactSourceCodex || sourceKind == ArtifactSourceClaudeCode) &&
		active > EarlierBundleMaxBytes && recorded == EarlierBundleMaxBytes
}
