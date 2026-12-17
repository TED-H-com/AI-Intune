package store

import (
	"fmt"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// This file keeps the sentences the Store wrote before its messages were
// English. Idempotency receipts and audit rows written then still hold them,
// and a replay compares those rows with what the Store writes. Replay checks
// accept the current form or the form kept here; nothing writes these any
// more. The text guard in store_text_test.go skips this file and no other.

// legacyCodeSeparator joined a rejection code and its sentence, and
// legacyFieldSeparator joined the fields of a success receipt line.
const (
	legacyCodeSeparator  = "；"
	legacyFieldSeparator = "，"
)

// Audit markers as the Store wrote them before. Readers accept them; see
// IsOperatorReplayDetail, IsOperatorTransportRejectionDetail and
// IsAuditMissingSourceAddr.
const (
	legacyOperatorTransportRejectionPrefix = "operator transport rejection；"
	legacyOperatorIdempotencyReplayPrefix  = "idempotency replay；"
	legacyAuditMissingSourceAddr           = "(呼叫端沒有傳來源位址)"
	legacyAuditTruncationMarker            = "…（已截斷）"
)

// legacyUnreachableSilentFailure is UnreachableSilentFailure as canary silent
// failure rows hold it from before.
const legacyUnreachableSilentFailure = "失聯"

// legacyTruncAudit is truncAudit as the Store wrote it before.
func legacyTruncAudit(s string, max int) string {
	return truncAuditWith(s, max, legacyAuditTruncationMarker)
}

// legacyText maps a sentence the Store writes now to the sentence it wrote for
// the same decision before.
var legacyText = map[string]string{
	// Shared by device sync, diagnostic noop and machine lifecycle.
	"Machine not found.": "找不到這台機器",
	"confirm_display_name must match the current display name exactly.":                       "confirm_display_name 必須與目前顯示名稱逐字相同",
	"preview_digest is required. Preview again.":                                              "preview_digest 不可省略；請先重新預覽",
	"reason is required and cannot be blank.":                                                 "reason 不可省略或只含空白",
	"The agent has not reported whether it runs jobs. Preview again after its next check-in.": "agent 尚未回報工作單執行狀態；等待下一次 check-in 後重新預覽",
	"The agent does not run jobs. Set jobs_enabled to true and restart clawctl-agent.":        "agent 工作單執行未啟用；將 jobs_enabled 設為 true 並重新啟動 clawctl-agent",

	// Device sync.
	fmt.Sprintf("execution_timeout_seconds must be between %d and %d.",
		model.DeviceSyncMinTimeoutSeconds, model.DeviceSyncMaxTimeoutSeconds): fmt.Sprintf("execution_timeout_seconds 必須介於 %d 與 %d",
		model.DeviceSyncMinTimeoutSeconds, model.DeviceSyncMaxTimeoutSeconds),
	"The machine, its latest check-in, its job occupancy or its device:sync revision changed. Preview again.":       "機器、最新 check-in、工作單占用或 device:sync revision 已變更；請重新預覽",
	"The machine is retired, so no sync job was created.":                                                           "機器已退役，不建立同步工作單",
	"The latest check-in does not confirm device-sync v1. Preview again after an agent that supports it checks in.": "最新 check-in 未確認 device-sync v1；等待支援此能力的 agent 回報後重新預覽",
	"The machine has a job that has not finished. Preview again once it finishes.":                                  "機器已有未終態 job；先讓工作單結束再重新預覽",

	// Diagnostic noop.
	fmt.Sprintf("execution_timeout_seconds must be between %d and %d.",
		OperatorDiagnosticNoopMinTimeoutSeconds, OperatorDiagnosticNoopMaxTimeoutSeconds): fmt.Sprintf("execution_timeout_seconds 必須介於 %d 與 %d",
		OperatorDiagnosticNoopMinTimeoutSeconds, OperatorDiagnosticNoopMaxTimeoutSeconds),
	"preview_digest no longer matches the machine lifecycle, job occupancy, revision or diagnostic policy. Preview again.": "preview_digest 與目前 machine lifecycle、job occupancy、revision 或 diagnostic policy 不符；請重新預覽",
	"The machine has a job that has not finished. Run the drill once it finishes.":                                         "機器已有未終態 job；先讓工作單結束再跑 protocol drill",
	"The machine is retired, so no diagnostic job was created.":                                                            "機器已退役，不建立 diagnostic job",
	"The machine has never reported, so a diagnostic job cannot reach it.":                                                 "機器從未回報；diagnostic delivery unavailable",

	// Machine lifecycle.
	"desired_state must be active or retired.":                                                             "desired_state 只接受 active 或 retired",
	"The lifecycle revision is exhausted or damaged, so it cannot be read or changed.":                     "lifecycle revision 已耗盡或損毀；拒絕讀取或變更",
	"The machine still has a job that has not finished. Retire it once the job finishes.":                  "機器仍有未終態 job；先讓工作單結束，再退役機器",
	"The lifecycle revision changed. Reload the machine, then preview again.":                              "lifecycle revision 已改變；請重新讀取機器後再預覽",
	"expected_revision is required.":                                                                       "expected_revision 不可省略",
	"preview_digest no longer matches the lifecycle, credentials, tickets, jobs or policy. Preview again.": "preview_digest 與目前 lifecycle、credential、ticket、job 或 policy 不符；請重新預覽",

	// Enrollment limit.
	fmt.Sprintf("The limit must be between 0 and %d.", MaxEnrollmentLimitMachines): fmt.Sprintf("上限必須介於 0 與 %d 之間", MaxEnrollmentLimitMachines),
	"reason is required and must be at most 500 characters.":                       "reason 不可省略，最多 500 bytes",
	"Someone else changed the limit. Preview again.":                               "上限已經被別人改過；請重新預覽",
	"The limit revision changed. Reload the limit, then preview again.":            "上限 revision 已變更；請重新預覽",

	// Tailnet peer ignore.
	tailnetPeerIgnoreInvalidRequest:   "peer、action 與 reason 必須完整且合法",
	tailnetPeerIgnoreExpiryInvalid:    "expires_at 必須在現在之後且不超過 366 天",
	tailnetPeerIgnoreNotActive:        "這台 peer 目前沒有有效的忽略規則",
	tailnetPeerIgnoreHostnameMismatch: "確認名稱與目前 Tailnet hostname 不同",
	tailnetPeerIgnorePreviewStale:     "Tailnet peer 或忽略規則已變更；請重新預覽",
	tailnetPeerIgnoreRevisionChanged:  "忽略規則 revision 已變更；請重新預覽",

	// Retention cleanup.
	"reason is required, cannot start or end with spaces, and must be at most 500 characters.": "reason 不可省略、前後不可有空白，且最多 500 字",
	"The retention policy or evaluation time is invalid.":                                      "保留期或評估時間不合法",
	"The retention revision changed. Preview again.":                                           "retention revision 已變更；請重新預覽",
	"What would be pruned changed. Preview again.":                                             "清理範圍已變更；請重新預覽",
	"The confirmation text does not match the preview.":                                        "確認字串與預覽不符",
	"No data is past its retention period, so there is nothing to prune.":                      "目前沒有超過保留期且可刪除的資料",

	// Restore drill.
	"The restore drill request is invalid.":                   "還原演練 request 不合法",
	"The latest backup changed. Preview again.":               "最新備份已改變；請重新預覽",
	"A restore drill is already queued or running.":           "已有還原演練正在排隊或執行",
	"The confirmation text does not match the latest backup.": "確認文字與最新備份不符",

	// Artifact fetch.
	"The artifact fetch request or its prepared metadata is invalid.":                "artifact fetch request 或 prepared metadata 不合法",
	"The artifact metadata could not be prepared. Retry with a new idempotency key.": "artifact metadata 無法準備；請使用新的 idempotency key 重試",
	"The registry metadata identity changed. Preview again.":                         "registry metadata identity 已改變；請重新預覽",
	"A fetch for the same artifact version or metadata identity is already active.":  "同一 artifact 版本或 metadata identity 已有 active fetch",

	// Deployment control.
	"preview_digest or the deployment, material or target snapshot changed. Preview again.":                                      "preview_digest 或 deployment/material/target snapshot 已變更；請重新預覽",
	"expected_control_revision and expected_opened_batch are required. Reload the deployment.":                                   "expected_control_revision 與 expected_opened_batch 不可省略；請重新讀取 deployment",
	"The deployment control revision or opened batch is not what the request expected. Reload the deployment and preview again.": "deployment control revision 或 opened batch 不符合 request 預期；請重新讀取並預覽",
	"Deployment not found.": "找不到指定的 deployment",
	"The deployment is not paused, so it cannot be continued, retried or abandoned.":           "deployment 不是可 continue/retry/abandon 的 paused 狀態",
	"The deployment still has jobs that have not finished, so this control action cannot run.": "deployment 仍有未終態 job；不能執行這個控制動作",
	"The deployment has no targets that ended in failure to retry.":                            "deployment 沒有可 retry 的終態失敗 targets",
	"No machine can be planned right now. Resolve the exclusion reasons, then preview again.":  "目前沒有可排進計畫的機器；請處理排除原因後再預覽",
	"The stable promotion safety gate refuses this deployment action right now.":               "stable promotion safety gate 目前拒絕這個 deployment 動作",
	"The typed confirmation does not match the deployment the action targets.":                 "deployment typed confirmation 與操作目標不符",
	"deployment channel must be canary or stable.":                                             "deployment channel 只接受 canary 或 stable",
	// Already English then; only its separator was fullwidth.
	deploymentContinueRefusedDetail: deploymentContinueRefusedDetail,
	// Written in English from the start; it has no earlier form.
	deploymentNotRunningDetail:        deploymentNotRunningDetail,
	ringPausedDeploymentDetail:        ringPausedDeploymentDetail,
	deploymentExpediteNotNeededDetail: deploymentExpediteNotNeededDetail,
	deploymentExpediteReasonDetail:    deploymentExpediteReasonDetail,

	// Machine profile assignment.
	"The machine, profile or execution plan is invalid.":                                                          "machine、profile 或 execution plan 不合法",
	"The machine, profile, material, job occupancy or revision changed. Preview again.":                           "machine、profile、material、job occupancy 或 revision 已變更；請重新預覽",
	"The profile cannot be resolved for this machine's platform.":                                                 "profile 無法在這台機器的平台解析",
	"The machine's operating system or architecture is not recognized. Check what the agent reports.":             "機器的作業系統或架構資料無法辨識；請確認 agent 回報",
	"The agent has no adapter or runnable package for this machine's platform, so no profile job can be created.": "agent 沒有支援這台機器平台的 adapter 或可執行套件；不可建立 profile job",
	"Profile version not found. Choose the profile again.":                                                        "找不到指定的 profile 版本；請重新選擇 profile",
	"The profile includes an adapter the agent does not support.":                                                 "profile 包含 agent 不支援的 adapter",
	"The profile's artifact bytes are not available.":                                                             "profile artifact bytes 不可用",
	"The profile's artifact does not match its manifest identity.":                                                "profile artifact 與 manifest identity 不一致",
	"The machine is retired.":                          "機器已退役",
	"The machine has never reported.":                  "機器從未回報",
	"The machine has a job that has not finished.":     "機器已有未終態 job",
	"The agent has not reported whether it runs jobs.": "agent 尚未回報工作單執行狀態",
	"The agent does not run jobs.":                     "agent 工作單執行未啟用",
	profileReplacementRequiredDetail:                   "目前已有不同 profile；請使用 replacement workflow",
	// Written in English from the start; it has no earlier form.
	openClawLaunchdUnconfirmedDetail:       openClawLaunchdUnconfirmedDetail,
	openClawScheduledTaskUnconfirmedDetail: openClawScheduledTaskUnconfirmedDetail,

	// Catalog manifest publication.
	"The manifest, publisher or reason is invalid.":                                                    "manifest、publisher 或 reason 不合法",
	"The manifest's adapter cannot run. Choose a supported package manifest.":                          "manifest adapter 無法執行；選擇支援的 package manifest",
	"The artifact bytes failed verification. Fetch the artifact with the same digest again.":           "artifact bytes 未通過完整驗證；重新取得相同 digest 的 artifact",
	"The artifact sidecar does not match the manifest identity. Fix the manifest, then publish again.": "artifact sidecar 與 manifest identity 不一致；修正 manifest 後重新發布",
	"This package version is already bound to another immutable manifest. Use a new version.":          "package identity 已綁定另一份 immutable manifest；改用新版本",
	"The catalog manifest ledger is full. Stop publishing.":                                            "catalog manifest ledger 已達容量上限；停止發布",
	"The catalog preview changed. Preview again.":                                                      "catalog preview 已改變；重新預覽",
	"The package confirmation does not match the manifest.":                                            "package confirmation 與 manifest 不一致",
	"Choose a published Node runtime that satisfies engines.node.":                                     "選擇已發布且符合 engines.node 的 Node runtime",

	// Machine profile publication.
	"The profile, publisher or reason is invalid. Fix it, then publish again.":                         "profile、publisher 或 reason 不合法；修正後重新發布",
	"The profile's package graph cannot be resolved. Fix the package selection.":                       "profile package graph 無法解析；修正 package selection",
	"This profile revision is already bound to another immutable profile. Increase the revision.":      "profile identity 已綁定另一份 immutable profile；增加 revision",
	"The machine profile ledger is full. Stop publishing.":                                             "machine profile ledger 已達容量上限；停止發布",
	"The profile includes a manifest adapter that cannot run. Choose a supported package.":             "profile 包含無法執行的 manifest adapter；選擇支援的 package",
	"The profile's artifact bytes failed verification. Fetch the artifact with the same digest again.": "profile artifact bytes 未通過完整驗證；重新取得相同 digest 的 artifact",
	"The profile's artifact sidecar does not match the manifest identity. Fix the package manifest.":   "profile artifact sidecar 與 manifest identity 不一致；修正 package manifest",
	"The machine profile preview changed. Preview again.":                                              "machine profile preview 已改變；重新預覽",
	"The profile confirmation does not match the publication.":                                         "profile confirmation 與 publication 不一致",
}

// legacyMachineLifecycleSuccessAuditDetail is the success line of a lifecycle
// change as the Store wrote it before.
func legacyMachineLifecycleSuccessAuditDetail(receipt operatorMachineLifecycleReceipt) string {
	return machineLifecycleSuccessLine(receipt, legacyCodeSeparator)
}

// legacyEnrollTokenSuccessDetail is the success line of an enrollment ticket
// as the Store wrote it before.
func legacyEnrollTokenSuccessDetail(receipt operatorEnrollTokenReceipt) string {
	return enrollTokenSuccessLine(receipt, legacyFieldSeparator)
}

// legacyEnrollTokenRevocationSuccessDetail is the success line of a ticket
// revocation as the Store wrote it before.
func legacyEnrollTokenRevocationSuccessDetail(receipt operatorEnrollTokenRevocationReceipt) string {
	return enrollTokenRevocationSuccessLine(receipt, legacyCodeSeparator)
}

// legacyVerifierSuccessDetail is the success line of a verifier registration
// as the Store wrote it before.
func legacyVerifierSuccessDetail(receipt operatorVerifierReceipt) string {
	return verifierSuccessLine(receipt, legacyFieldSeparator)
}

// legacyRestoreDrillSuccessDetail is the success line of a restore drill as
// the Store wrote it before.
func legacyRestoreDrillSuccessDetail(receipt operatorRestoreDrillReceipt) string {
	return restoreDrillSuccessLine(receipt, legacyFieldSeparator)
}

// legacyVerifierRevocationSuccessDetail is the success line of a verifier
// revocation as the Store wrote it before.
func legacyVerifierRevocationSuccessDetail(receipt operatorVerifierRevocationReceipt) string {
	return verifierRevocationSuccessLine(receipt, legacyFieldSeparator)
}

// legacyArtifactFetchSuccessDetail is the success line of an artifact fetch
// as the Store wrote it before.
func legacyArtifactFetchSuccessDetail(receipt operatorArtifactFetchReceipt) string {
	return artifactFetchSuccessLine(receipt, legacyFieldSeparator)
}

// legacyOperatorDeploymentSuccessDetail is the success line of a deployment
// action as the Store wrote it before.
func legacyOperatorDeploymentSuccessDetail(receipt operatorDeploymentReceipt) string {
	return deploymentSuccessLine(receipt, legacyCodeSeparator)
}

// legacyOperatorProfileAssignmentSuccessDetail is the success line of a
// machine profile assignment as the Store wrote it before.
func legacyOperatorProfileAssignmentSuccessDetail(receipt operatorProfileAssignmentReceipt) string {
	return profileAssignmentSuccessLine(receipt, legacyCodeSeparator)
}

// legacyCatalogManifestSuccessDetail is the success line of a catalog
// manifest publication as the Store wrote it before.
func legacyCatalogManifestSuccessDetail(receipt operatorCatalogManifestReceipt) string {
	return catalogManifestSuccessLine(receipt, legacyFieldSeparator)
}

// legacyMachineProfileSuccessDetail is the success line of a machine profile
// publication as the Store wrote it before.
func legacyMachineProfileSuccessDetail(receipt operatorMachineProfileReceipt) string {
	return machineProfileSuccessLine(receipt, legacyFieldSeparator)
}
