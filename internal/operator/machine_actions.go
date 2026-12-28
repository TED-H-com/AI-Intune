package operator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentrelay"
	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// 裝置動作目錄。
//
// 一台機器身上能做的每一件事，本來就各自有 preview 與寫入路徑；缺的是一個
// 「這台**現在**能做什麼、做了會怎樣、什麼卡住了」的單一答案。目錄就是那個答案。
//
// ⚠ 目錄**不自己重算**寫入路徑的固定 blocker。lifecycle 讀
// PreviewOperatorMachineLifecycle、診斷讀 PreviewOperatorDiagnosticNoop、撤票讀
// PreviewOperatorEnrollTokenRevocation、連線讀 MachineConnect。重新命名與名冊備註只有填入新值後
// 才有格式、重複或 stale 可判，所以目錄只提供入口，讓各自的專用 preview 判該次輸入。
// 同一個固定 blocker 寫兩套算法，遲早會出現「目錄說可以、按下去被拒絕」。
//
// 目錄也不重讀已經在畫面上的東西：detail、connect、lifecycle 由呼叫端傳進來，
// 所以目錄講的那台機器，就是同一頁其他面板講的那台機器。終端這一個讀
// OpenAgentSessionCount（寫入路徑拿來跟上限比的同一個函式）與
// MachinePlatformIdentity；呼叫端是不是指派使用者、終端連線接沒接上，由呼叫端傳進來。

const MachineActionsSchemaVersion = 9

// MachineActionKind is one named thing an operator can do to one machine.
type MachineActionKind string

const (
	MachineActionConnect            MachineActionKind = "connect"
	MachineActionOpenTerminal       MachineActionKind = "open_terminal"
	MachineActionDiagnosticNoop     MachineActionKind = "diagnostic_noop"
	MachineActionDeviceSync         MachineActionKind = "device_sync"
	MachineActionCollectDiagnostics MachineActionKind = "collect_diagnostics"
	MachineActionRename             MachineActionKind = "rename"
	MachineActionNotes              MachineActionKind = "notes"
	MachineActionChannel            MachineActionKind = "channel"
	MachineActionRevokeEnrollToken  MachineActionKind = "revoke_enrollment_token"
	MachineActionRetire             MachineActionKind = "retire"
	MachineActionRestore            MachineActionKind = "restore"
	MachineActionIdentityAccept     MachineActionKind = "identity_accept"
)

// MachineActionCapability is the permission an operator must hold to run one
// action. An action whose capability the caller does not hold is left out of
// the catalogue entirely; it is not shown as something they may not touch.
type MachineActionCapability string

const (
	MachineActionCapabilityOperate MachineActionCapability = "operate"
	MachineActionCapabilityAdmin   MachineActionCapability = "admin"
)

// MachineActionSurface 表示操作員從哪一個介面執行動作。
type MachineActionSurface string

const (
	MachineActionSurfaceOperatorAPI MachineActionSurface = "operator-api"
	MachineActionSurfaceWeb         MachineActionSurface = "web"
)

// MachineActionConfirm is what the operator must supply at the write step.
type MachineActionConfirm string

const (
	MachineActionConfirmNone        MachineActionConfirm = "none"
	MachineActionConfirmDisplayName MachineActionConfirm = "display_name"
)

// MachineActionBlocker is the typed reason one action is unavailable.
type MachineActionBlocker string

const (
	MachineActionBlockerRetired                MachineActionBlocker = "machine_retired"
	MachineActionBlockerNeverReported          MachineActionBlocker = "machine_never_reported"
	MachineActionBlockerExecutionUnknown       MachineActionBlocker = "agent_execution_unknown"
	MachineActionBlockerExecutionDisabled      MachineActionBlocker = "agent_execution_disabled"
	MachineActionBlockerActiveJobs             MachineActionBlocker = "nonterminal_jobs"
	MachineActionBlockerNoPendingToken         MachineActionBlocker = "enrollment_token_not_pending"
	MachineActionBlockerTicketExpired          MachineActionBlocker = "enrollment_token_expired"
	MachineActionBlockerNoConnectAddress       MachineActionBlocker = "connect_address_unavailable"
	MachineActionBlockerTerminalNotLinked      MachineActionBlocker = "terminal_not_linked"
	MachineActionBlockerTerminalLimitReached   MachineActionBlocker = "terminal_limit_reached"
	MachineActionBlockerDeviceSyncUnsupported  MachineActionBlocker = "device_sync_capability_unconfirmed"
	MachineActionBlockerDiagnosticsUnsupported MachineActionBlocker = "diagnostics_capability_unconfirmed"
)

// MachineActionBlockers lists every reason the catalogue gives for a blocked
// action. A client accepts exactly these.
func MachineActionBlockers() []MachineActionBlocker {
	return []MachineActionBlocker{
		MachineActionBlockerRetired,
		MachineActionBlockerNeverReported,
		MachineActionBlockerExecutionUnknown,
		MachineActionBlockerExecutionDisabled,
		MachineActionBlockerActiveJobs,
		MachineActionBlockerNoPendingToken,
		MachineActionBlockerTicketExpired,
		MachineActionBlockerNoConnectAddress,
		MachineActionBlockerTerminalNotLinked,
		MachineActionBlockerTerminalLimitReached,
		MachineActionBlockerDeviceSyncUnsupported,
		MachineActionBlockerDiagnosticsUnsupported,
		MachineActionBlockerCredentialUnavailable,
		MachineActionBlockerCredentialRotationPending,
		MachineActionBlockerCredentialRotationNeedsAgent,
		MachineActionBlockerMonitorOnly,
	}
}

var machineActionOrder = map[MachineActionKind]int{
	MachineActionConnect:            0,
	MachineActionOpenTerminal:       1,
	MachineActionDiagnosticNoop:     2,
	MachineActionDeviceSync:         3,
	MachineActionCollectDiagnostics: 4,
	MachineActionRename:             5,
	MachineActionNotes:              6,
	MachineActionChannel:            7,
	MachineActionRevokeEnrollToken:  8,
	MachineActionRetire:             9,
	MachineActionRestore:            10,
	MachineActionIdentityAccept:     13,
}

type machineActionShape struct {
	label       string
	effect      string
	capability  MachineActionCapability
	surface     MachineActionSurface
	method      string
	path        string
	previewPath string
	confirm     MachineActionConfirm
}

// machineActionShapes 是每個動作固定的一半：名稱、後果、權限與執行介面。
// 只有可用性會隨機器改變。
var machineActionShapes = map[MachineActionKind]machineActionShape{
	MachineActionConnect: {
		label:      "Connect to this device's BAT",
		effect:     "Gets this device's bat-server address and records the action. The device does not change.",
		capability: MachineActionCapabilityOperate,
		surface:    MachineActionSurfaceWeb,
		confirm:    MachineActionConfirmNone,
	},
	MachineActionOpenTerminal: {
		label:      "Open terminal",
		effect:     "Opens a terminal on this device for you to type in. Closing or refreshing the terminal page, or losing the connection, ends whatever runs in it.",
		capability: MachineActionCapabilityOperate,
		surface:    MachineActionSurfaceWeb,
		confirm:    MachineActionConfirmNone,
	},
	MachineActionDiagnosticNoop: {
		label:      "Open a diagnostic job",
		effect:     "Opens a job that changes no settings and runs the whole dispatch and report path.",
		capability: MachineActionCapabilityOperate,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "POST", path: "/v1/operator/machines/{id}/diagnostic-noop-jobs",
		previewPath: "/v1/operator/machines/{id}/diagnostic-noop-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionDeviceSync: {
		label:      "Sync device data",
		effect:     "Creates one sync job. When it finishes, the agent collects a full report of the device and sends it. Device settings do not change.",
		capability: MachineActionCapabilityOperate,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "POST", path: "/v1/operator/machines/{id}/device-sync-jobs",
		previewPath: "/v1/operator/machines/{id}/device-sync-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionCollectDiagnostics: {
		label:      "Collect diagnostics",
		effect:     "Asks the agent for a small, redacted bundle of its version, disk space, job progress and recent log lines. The device's settings do not change.",
		capability: MachineActionCapabilityOperate,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "POST", path: "/v1/operator/machines/{id}/collect-diagnostics-jobs",
		previewPath: "/v1/operator/machines/{id}/collect-diagnostics-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionRename: {
		label:       "Rename",
		effect:      "Changes the Hub registry name and name-based expectations. The device ID, the agent, and the device's hostname stay the same.",
		capability:  MachineActionCapabilityAdmin,
		surface:     MachineActionSurfaceOperatorAPI,
		method:      "PUT",
		path:        "/v1/operator/machines/{id}/display-name",
		previewPath: "/v1/operator/machines/{id}/display-name-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionNotes: {
		label:       "Edit registry notes",
		effect:      "Updates the notes in the Hub registry. The device settings and the agent do not change.",
		capability:  MachineActionCapabilityAdmin,
		surface:     MachineActionSurfaceOperatorAPI,
		method:      "PUT",
		path:        "/v1/operator/machines/{id}/notes",
		previewPath: "/v1/operator/machines/{id}/notes-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionChannel: {
		label:      "Assign deployment channel",
		effect:     "Changes which deployments this device receives. Jobs already running are not affected.",
		capability: MachineActionCapabilityAdmin,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "PUT", path: "/v1/operator/machines/{id}/channel",
		confirm: MachineActionConfirmDisplayName,
	},
	MachineActionRevokeEnrollToken: {
		label:      "Revoke enrollment ticket",
		effect:     "Invalidates the unused enrollment ticket. The registry entry and issued agent credentials stay unchanged.",
		capability: MachineActionCapabilityAdmin,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "POST", path: "/v1/operator/machines/{id}/enrollment-token/revocations",
		previewPath: "/v1/operator/machines/{id}/enrollment-token/revocation-preview",
		confirm:     MachineActionConfirmNone,
	},
	MachineActionIdentityAccept: {
		label:      "Accept identity",
		effect:     "Keeps one identity and clears the conflict. A report from another identity brings the conflict back.",
		capability: MachineActionCapabilityAdmin,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "PUT", path: "/v1/operator/machines/{id}/identity",
		previewPath: "/v1/operator/machines/{id}/identity-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionRetire: {
		label:      "Retire",
		effect:     "Removes the device from the device total and rejects its agent. The registry entry, history, channel, and credentials are kept.",
		capability: MachineActionCapabilityAdmin,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "PUT", path: "/v1/operator/machines/{id}/lifecycle",
		previewPath: "/v1/operator/machines/{id}/lifecycle-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
	MachineActionRestore: {
		label:      "Restore management",
		effect:     "Returns the device to the device total and accepts its agent again. History from while it was retired is kept.",
		capability: MachineActionCapabilityAdmin,
		surface:    MachineActionSurfaceOperatorAPI,
		method:     "PUT", path: "/v1/operator/machines/{id}/lifecycle",
		previewPath: "/v1/operator/machines/{id}/lifecycle-preview",
		confirm:     MachineActionConfirmDisplayName,
	},
}

// MachineActionKinds returns every kind in catalogue order.
func MachineActionKinds() []MachineActionKind {
	out := make([]MachineActionKind, 0, len(machineActionOrder))
	for kind := range machineActionOrder {
		out = append(out, kind)
	}
	sort.Slice(out, func(i, j int) bool { return machineActionOrder[out[i]] < machineActionOrder[out[j]] })
	return out
}

// MachineActionLabel is the operator-facing name of one action.
func MachineActionLabel(kind MachineActionKind) string {
	return machineActionShapes[kind].label
}

// MachineActionEffect is the sentence that says what running it does.
func MachineActionEffect(kind MachineActionKind) string {
	return machineActionShapes[kind].effect
}

// MachineActionBlockerNextStep describes what the operator can do next.
// A blocker with nothing to do returns "".
func MachineActionBlockerNextStep(blocker MachineActionBlocker) string {
	switch blocker {
	case MachineActionBlockerRetired:
		return "Restore management to bring it back into the device total."
	case MachineActionBlockerNeverReported:
		return "Wait for its first check-in."
	case MachineActionBlockerExecutionUnknown:
		return "Wait for the next check-in to report the agent's job setting."
	case MachineActionBlockerExecutionDisabled:
		return "Turn on job execution in the agent on that device."
	case MachineActionBlockerActiveJobs:
		return "Wait for the unfinished jobs to end, or resolve them on the Jobs page."
	case MachineActionBlockerTicketExpired:
		return "A new enrollment ticket creates a new registration."
	case MachineActionBlockerNoConnectAddress:
		return "Wait for the agent to report the bat-server listening address."
	case MachineActionBlockerTerminalNotLinked:
		return "Check that the agent and bat-server are running on this device."
	case MachineActionBlockerTerminalLimitReached:
		return "Close one of the terminal tabs first."
	case MachineActionBlockerDeviceSyncUnsupported, MachineActionBlockerDiagnosticsUnsupported:
		return "Update the agent on that device, then wait for its next check-in."
	default:
		return credentialActionBlockerNextStep(blocker)
	}
}

// MachineAction is one action's fixed identity plus its state on one machine.
type MachineAction struct {
	Kind        MachineActionKind       `json:"kind"`
	Label       string                  `json:"label"`
	Effect      string                  `json:"effect"`
	Capability  MachineActionCapability `json:"capability"`
	Surface     MachineActionSurface    `json:"surface"`
	Confirm     MachineActionConfirm    `json:"confirm"`
	Method      string                  `json:"method,omitempty"`
	Path        string                  `json:"path,omitempty"`
	PreviewPath string                  `json:"preview_path,omitempty"`
	Available   bool                    `json:"available"`
	// Blocker, Situation and NextStep are present exactly when Available is
	// false. Situation says what is true now; NextStep says what to do, and is
	// empty when the blocker is not something the operator has to clear.
	Blocker   MachineActionBlocker `json:"blocker,omitempty"`
	Situation string               `json:"situation,omitempty"`
	NextStep  string               `json:"next_step,omitempty"`
}

// MachineActionCatalogue is every action this operator can run on one machine.
type MachineActionCatalogue struct {
	SchemaVersion int                   `json:"schema_version"`
	EvaluatedAt   time.Time             `json:"evaluated_at"`
	MachineID     string                `json:"machine_id"`
	DisplayName   string                `json:"display_name"`
	State         MachineLifecycleState `json:"state"`
	Available     int                   `json:"available"`
	Blocked       int                   `json:"blocked"`
	Actions       []MachineAction       `json:"actions"`
}

// MachineActionGrant is what the caller may actually do.
type MachineActionGrant struct {
	Operate bool `json:"operate"`
	Admin   bool `json:"admin"`
}

func (g MachineActionGrant) holds(capability MachineActionCapability) bool {
	switch capability {
	case MachineActionCapabilityOperate:
		return g.Operate
	case MachineActionCapabilityAdmin:
		return g.Admin
	default:
		return false
	}
}

// MachineActionsRequest carries the reads the catalogue projects. Detail,
// Lifecycle and (for connect) Connect must be about the same machine: the
// catalogue never re-reads them, so what it says is exactly what the caller
// already put on the rest of the page.
type MachineActionsRequest struct {
	// Kinds limits the catalogue to these actions. Nil requests every kind.
	Kinds     []MachineActionKind
	Detail    MachineDetailResult
	Connect   MachineConnectResult
	Lifecycle MachineLifecycleReadResult
	Granted   MachineActionGrant
	// OperatorTailnetUserID is the caller's Principal.TailnetUserID. It is not
	// the login and not StableSubject().
	OperatorTailnetUserID string
	// AssignedUserID is the UserID from the same MachineAssignedUser read the
	// page shows. It is not the web label.
	AssignedUserID string
	// TerminalLinked is the caller's HasLink(machineID) answer.
	TerminalLinked bool
}

func (r MachineActionsRequest) wants(kind MachineActionKind) bool {
	return r.Kinds == nil || slices.Contains(r.Kinds, kind)
}

// MachineActions answers "what can I do to this machine right now".
// MachineActionsReachable 說這個 grant 碰不碰得到任何一個動作。
//
// 單機的子選單只有在「動作」那一節真的存在時才指得過去，而那一節存不存在就是這個
// 問題的答案。讓選單自己再判一次 capability 會漂，而漂掉的樣子是一個指向不存在段落
// 的連結——操作員按下去看到的是一頁沒有他要的東西的畫面。
func MachineActionsReachable(grant MachineActionGrant) bool {
	for _, kind := range MachineActionKinds() {
		if grant.holds(machineActionShapes[kind].capability) {
			return true
		}
	}
	return false
}

func (s *Service) MachineActions(req MachineActionsRequest) (MachineActionCatalogue, error) {
	return s.machineActions(context.Background(), req, false)
}

func (s *Service) machineActions(ctx context.Context, req MachineActionsRequest, requireComplete bool) (MachineActionCatalogue, error) {
	machineID := req.Detail.Item.MachineID
	if machineID == "" || req.Detail.EvaluatedAt.IsZero() ||
		req.wants(MachineActionConnect) && req.Connect.MachineID != machineID || req.Lifecycle.MachineID != machineID {
		return MachineActionCatalogue{}, errors.New("operator: machine action source identity is inconsistent")
	}
	catalogue := MachineActionCatalogue{
		SchemaVersion: MachineActionsSchemaVersion,
		EvaluatedAt:   req.Detail.EvaluatedAt.UTC(),
		MachineID:     machineID,
		DisplayName:   req.Lifecycle.DisplayName,
		State:         req.Lifecycle.State,
		Actions:       make([]MachineAction, 0, len(machineActionShapes)),
	}
	verdicts, err := s.machineActionVerdicts(ctx, req, requireComplete)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	policy, err := s.store.MachineExecutionPolicy(machineID)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	for _, kind := range MachineActionKinds() {
		if policy.Mode != "managed" && (kind == MachineActionConnect || kind == MachineActionOpenTerminal || kind == MachineActionDiagnosticNoop || kind == MachineActionDeviceSync || kind == MachineActionCollectDiagnostics || kind == MachineActionChannel) {
			continue
		}
		verdict, present := verdicts[kind]
		shape := machineActionShapes[kind]
		if !req.wants(kind) || !present || !req.Granted.holds(shape.capability) {
			continue
		}
		action := MachineAction{
			Kind: kind, Label: shape.label, Effect: shape.effect,
			Capability: shape.capability, Surface: shape.surface, Confirm: shape.confirm,
			Method: shape.method, Path: shape.path, PreviewPath: shape.previewPath,
			Available: verdict.blocker == "",
		}
		if !action.Available {
			action.Blocker = verdict.blocker
			action.Situation = verdict.situation
			action.NextStep = MachineActionBlockerNextStep(verdict.blocker)
			catalogue.Blocked++
		} else {
			catalogue.Available++
		}
		catalogue.Actions = append(catalogue.Actions, action)
	}
	return catalogue, nil
}

// machineActionVerdict is one action's availability, taken from the preview
// that guards its write path. An empty blocker means that preview said yes.
type machineActionVerdict struct {
	blocker   MachineActionBlocker
	situation string
}

func (s *Service) machineActionVerdicts(ctx context.Context, req MachineActionsRequest, requireComplete bool) (map[MachineActionKind]machineActionVerdict, error) {
	machineID := req.Detail.Item.MachineID
	retired := req.Lifecycle.State == MachineLifecycleStateRetired
	out := map[MachineActionKind]machineActionVerdict{}
	if !retired && req.Detail.IdentityHints.ActiveCount > 1 {
		out[MachineActionIdentityAccept] = machineActionVerdict{}
	}

	// 連線：MachineConnect 自己已經判過有沒有可用的座標。
	out[MachineActionConnect] = machineActionVerdict{}
	if !req.Connect.Available {
		out[MachineActionConnect] = machineActionVerdict{
			blocker:   MachineActionBlockerNoConnectAddress,
			situation: "This device has not reported a bat-server address to connect to.",
		}
	}

	if req.wants(MachineActionOpenTerminal) {
		terminal, includeTerminal, err := s.openTerminalVerdict(req)
		if err != nil {
			return nil, err
		}
		if includeTerminal {
			out[MachineActionOpenTerminal] = terminal
		}
	}

	if req.wants(MachineActionDiagnosticNoop) {
		// 診斷工作單：blocker 只跟機器狀態有關，跟操作員之後填的 timeout 無關，
		// 所以目錄用預設 timeout 問到的答案，對任何合法 timeout 都成立。
		diagnostic, err := s.store.PreviewOperatorDiagnosticNoop(machineID,
			store.OperatorDiagnosticNoopDefaultTimeout)
		if err != nil {
			return nil, fmt.Errorf("operator: machine action diagnostic preview: %w", err)
		}
		out[MachineActionDiagnosticNoop] = machineActionVerdict{}
		for _, blocker := range diagnostic.Blockers {
			verdict, err := diagnosticNoopActionVerdict(blocker, diagnostic.ActiveJobCount)
			if err != nil {
				return nil, err
			}
			out[MachineActionDiagnosticNoop] = verdict
			break
		}
	}

	sync, diagnostics := req.wants(MachineActionDeviceSync), req.wants(MachineActionCollectDiagnostics)
	if sync || diagnostics {
		impacts, err := s.store.ReadOperatorFixedActions(ctx, machineID, sync, diagnostics)
		// Findings need a complete answer for this device. The device page
		// can still display other actions when one projection is unreadable.
		failure := errors.Join(err, impacts.SyncErr, impacts.DiagnosticsErr)
		if failure != nil {
			var rejection *store.OperatorRequestError
			if requireComplete || errors.As(failure, &rejection) {
				return nil, fmt.Errorf("operator: machine action preview: %w", failure)
			}
			log.Printf("operator: machine action preview machine=%q: %v", machineID, failure)
		}
		if err == nil && sync && impacts.SyncErr == nil {
			var verdict machineActionVerdict
			if len(impacts.Sync.Blockers) > 0 {
				verdict, err = deviceSyncActionVerdict(impacts.Sync.Blockers[0], impacts.Sync)
				if err != nil {
					return nil, err
				}
			}
			out[MachineActionDeviceSync] = verdict
		}
		if err == nil && diagnostics && impacts.DiagnosticsErr == nil {
			var verdict machineActionVerdict
			if len(impacts.Diagnostics.Blockers) > 0 {
				verdict, err = collectDiagnosticsActionVerdict(impacts.Diagnostics.Blockers[0], impacts.Diagnostics)
				if err != nil {
					return nil, err
				}
			}
			out[MachineActionCollectDiagnostics] = verdict
		}
	}

	// 重新命名不依 lifecycle 或 agent 狀態：它只改名冊標籤。新名稱本身的格式、
	// 重複與 stale 判定要等操作員填值後，由 rename preview 負責。
	out[MachineActionRename] = machineActionVerdict{}

	// 名冊備註同樣不依 lifecycle 或 agent 狀態；內容與 stale 判定由專用 preview 負責。
	out[MachineActionNotes] = machineActionVerdict{}

	if req.wants(MachineActionChannel) {
		channel, activeJobs, err := s.store.OperatorChannelBlocker(machineID)
		if err != nil {
			return nil, fmt.Errorf("operator: machine action channel: %w", err)
		}
		switch channel {
		case "":
			out[MachineActionChannel] = machineActionVerdict{}
		case store.OperatorCodeMachineRetired:
			out[MachineActionChannel] = machineActionVerdict{
				blocker: MachineActionBlockerRetired, situation: machineRetiredSituation(req.Lifecycle),
			}
		case store.OperatorCodeNeverObserved:
			out[MachineActionChannel] = machineActionVerdict{
				blocker: MachineActionBlockerNeverReported, situation: "This device has never checked in.",
			}
		case store.OperatorCodeMachineActiveJob:
			out[MachineActionChannel] = machineActionVerdict{
				blocker: MachineActionBlockerActiveJobs, situation: activeJobsSituation(activeJobs),
			}
		default:
			return nil, fmt.Errorf("operator: unrecognized channel blocker %q", channel)
		}
	}

	if req.wants(MachineActionRevokeEnrollToken) {
		// The direct command can remove an expired ticket, but it no longer grants access.
		out[MachineActionRevokeEnrollToken] = machineActionVerdict{}
		if preview, err := s.store.PreviewOperatorEnrollTokenRevocation(machineID); err != nil {
			if !errors.Is(err, store.ErrEnrollTokenNotPending) {
				return nil, fmt.Errorf("operator: machine action enrollment token preview: %w", err)
			}
			out[MachineActionRevokeEnrollToken] = machineActionVerdict{
				blocker:   MachineActionBlockerNoPendingToken,
				situation: "This device has no unused enrollment ticket.",
			}
		} else if preview.TokenExpired {
			out[MachineActionRevokeEnrollToken] = machineActionVerdict{
				blocker:   MachineActionBlockerTicketExpired,
				situation: "The enrollment ticket expired at " + preview.TokenExpiresAt.UTC().Format("2006-01-02 15:04") + " and can no longer be used.",
			}
		}
	}

	// 生命週期：兩個方向只有一個是動作，另一個是空操作。目錄只列會改變什麼的
	// 那一個，剩下的交給同一份 preview 判。
	desired := MachineLifecycleStateRetired
	kind := MachineActionRetire
	if retired {
		desired, kind = MachineLifecycleStateActive, MachineActionRestore
	}
	if req.wants(kind) {
		revision := req.Lifecycle.LifecycleRevision
		lifecycle, err := s.store.PreviewOperatorMachineLifecycle(store.OperatorMachineLifecyclePreviewRequest{
			MachineID: machineID, DesiredState: desired, ExpectedRevision: &revision,
		})
		if err != nil {
			return nil, fmt.Errorf("operator: machine action lifecycle preview: %w", err)
		}
		out[kind] = machineActionVerdict{}
		for _, blocker := range lifecycle.Blockers {
			switch blocker {
			case store.MachineLifecycleBlockerNonterminalJobs:
				out[kind] = machineActionVerdict{
					blocker:   MachineActionBlockerActiveJobs,
					situation: activeJobsSituation(lifecycle.ActiveJobCount),
				}
			default:
				return nil, fmt.Errorf("operator: unrecognized machine lifecycle blocker %q", string(blocker))
			}
			break
		}
	}

	if req.wants(MachineActionRotateCredential) || req.wants(MachineActionRevokeCredential) {
		if err := s.credentialActionVerdicts(req, out); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// openTerminalVerdict is omitted unless this caller is the assigned user and
// the machine can hold a terminal. The first matching state blocks it.
func (s *Service) openTerminalVerdict(req MachineActionsRequest) (machineActionVerdict, bool, error) {
	if req.AssignedUserID == "" || req.OperatorTailnetUserID != req.AssignedUserID {
		return machineActionVerdict{}, false, nil
	}
	machineID := req.Detail.Item.MachineID
	osDisplay, unameArch, err := s.store.MachinePlatformIdentity(machineID)
	if err != nil {
		return machineActionVerdict{}, false, fmt.Errorf("operator: machine action terminal platform: %w", err)
	}
	target, err := catalogPlatformFromMachine(store.Machine{OS: osDisplay, Arch: unameArch})
	if err != nil {
		var resolutionErr *appcatalog.ResolutionError
		if errors.As(err, &resolutionErr) {
			return machineActionVerdict{}, false, nil
		}
		return machineActionVerdict{}, false, fmt.Errorf("operator: machine action terminal platform: %w", err)
	}
	if target.OS != agentrelay.TerminalOS {
		return machineActionVerdict{}, false, nil
	}
	if req.Lifecycle.State == MachineLifecycleStateRetired {
		return machineActionVerdict{
			blocker: MachineActionBlockerRetired, situation: machineRetiredSituation(req.Lifecycle),
		}, true, nil
	}
	if !req.TerminalLinked {
		return machineActionVerdict{
			blocker:   MachineActionBlockerTerminalNotLinked,
			situation: "This device's terminal connection is not linked to the Hub.",
		}, true, nil
	}
	count, err := s.store.OpenAgentSessionCount(machineID)
	if err != nil {
		return machineActionVerdict{}, false, fmt.Errorf("operator: machine action terminal open count: %w", err)
	}
	if count >= store.MaxOpenAgentSessionsPerMachine {
		return machineActionVerdict{
			blocker:   MachineActionBlockerTerminalLimitReached,
			situation: "This device has " + reportCount(count, "open terminal") + ", which is the limit.",
		}, true, nil
	}
	return machineActionVerdict{}, true, nil
}

// Job previews show every blocker, using the same situation and next step as
// the device's action catalogue, which shows just the first.
func jobBlockerMessages[B ~string, I any](blockers []B, impact I, describe func(B, I) (machineActionVerdict, error)) []string {
	var messages []string
	for _, blocker := range blockers {
		verdict, err := describe(blocker, impact)
		if err != nil {
			messages = append(messages, "This job is unavailable. Check the device's actions in the console.")
			continue
		}
		messages = append(messages, verdict.situation+" "+MachineActionBlockerNextStep(verdict.blocker))
	}
	return messages
}

func DiagnosticNoopBlockerMessages(blockers []store.OperatorDiagnosticNoopBlocker, activeJobs int64) []string {
	return jobBlockerMessages(blockers, activeJobs, diagnosticNoopActionVerdict)
}

func DeviceSyncBlockerMessages(impact store.OperatorDeviceSyncImpact) []string {
	return jobBlockerMessages(impact.Blockers, impact, deviceSyncActionVerdict)
}

func CollectDiagnosticsBlockerMessages(impact store.OperatorCollectDiagnosticsImpact) []string {
	return jobBlockerMessages(impact.Blockers, impact, collectDiagnosticsActionVerdict)
}

// JobWaitMessages says what a new job on the device waits for before it
// starts.
func JobWaitMessages(wait store.JobWait) []string {
	var out []string
	if wait.NotReportingSince != nil {
		out = append(out, "The device has not checked in since "+wait.NotReportingSince.UTC().Format(time.RFC3339)+
			". The job starts when the device next asks the Hub for work; its timeout counts from that start.")
	}
	if hold := wait.ComplianceHold; hold != nil {
		out = append(out, "Compliance policy "+hold.PolicyID+" is withholding jobs from this device. The job waits until the device complies.")
		for _, result := range hold.Unmet {
			out = append(out, "Unmet: "+result.Detail+".")
		}
	}
	return out
}

func diagnosticNoopActionVerdict(blocker store.OperatorDiagnosticNoopBlocker, activeJobs int64) (machineActionVerdict, error) {
	switch blocker {
	case store.OperatorDiagnosticNoopBlockerRetired:
		return machineActionVerdict{
			blocker: MachineActionBlockerRetired, situation: "This device is retired.",
		}, nil
	case store.OperatorDiagnosticNoopBlockerNeverReported:
		return machineActionVerdict{
			blocker: MachineActionBlockerNeverReported, situation: "This device has never checked in.",
		}, nil
	case store.OperatorDiagnosticNoopBlockerExecutionUnknown:
		return machineActionVerdict{
			blocker:   MachineActionBlockerExecutionUnknown,
			situation: "The Hub does not know yet whether this device's agent runs jobs.",
		}, nil
	case store.OperatorDiagnosticNoopBlockerExecutionDisabled:
		return machineActionVerdict{
			blocker:   MachineActionBlockerExecutionDisabled,
			situation: "Job execution is turned off in this device's agent.",
		}, nil
	case store.OperatorDiagnosticNoopBlockerNonterminalJob:
		return machineActionVerdict{
			blocker: MachineActionBlockerActiveJobs, situation: activeJobsSituation(activeJobs),
		}, nil
	default:
		return machineActionVerdict{},
			fmt.Errorf("operator: unrecognized diagnostic noop blocker %q", string(blocker))
	}
}

func deviceSyncActionVerdict(blocker store.OperatorDeviceSyncBlocker, preview store.OperatorDeviceSyncImpact) (machineActionVerdict, error) {
	switch blocker {
	case store.OperatorDeviceSyncBlockerRetired:
		return machineActionVerdict{
			blocker: MachineActionBlockerRetired, situation: "This device is retired.",
		}, nil
	case store.OperatorDeviceSyncBlockerCapabilityUnconfirmed:
		if preview.LatestCheckinSentAt == nil {
			return machineActionVerdict{
				blocker: MachineActionBlockerNeverReported, situation: "This device has never checked in.",
			}, nil
		}
		return machineActionVerdict{
			blocker:   MachineActionBlockerDeviceSyncUnsupported,
			situation: "This device's agent has not said it can sync on request.",
		}, nil
	case store.OperatorDeviceSyncBlockerExecutionUnknown:
		return machineActionVerdict{
			blocker:   MachineActionBlockerExecutionUnknown,
			situation: "The Hub does not know yet whether this device's agent runs jobs.",
		}, nil
	case store.OperatorDeviceSyncBlockerExecutionDisabled:
		return machineActionVerdict{
			blocker:   MachineActionBlockerExecutionDisabled,
			situation: "Job execution is turned off in this device's agent.",
		}, nil
	case store.OperatorDeviceSyncBlockerNonterminalJob:
		return machineActionVerdict{
			blocker: MachineActionBlockerActiveJobs, situation: activeJobsSituation(preview.ActiveJobCount),
		}, nil
	default:
		return machineActionVerdict{},
			fmt.Errorf("operator: unrecognized device sync blocker %q", string(blocker))
	}
}

func machineRetiredSituation(lifecycle MachineLifecycleReadResult) string {
	if lifecycle.RetiredAt == nil {
		return "This device is retired."
	}
	return "This device was retired on " + lifecycle.RetiredAt.Local().Format("2006-01-02 15:04") + "."
}

func activeJobsSituation(count int64) string {
	return "This device has " + reportCount(int(count), "unfinished job") + "."
}

func collectDiagnosticsActionVerdict(blocker store.OperatorCollectDiagnosticsBlocker,
	preview store.OperatorCollectDiagnosticsImpact,
) (machineActionVerdict, error) {
	switch blocker {
	case store.OperatorCollectDiagnosticsBlockerRetired:
		return machineActionVerdict{
			blocker: MachineActionBlockerRetired, situation: "This device is retired.",
		}, nil
	case store.OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed:
		if preview.LatestCheckinSentAt == nil {
			return machineActionVerdict{
				blocker: MachineActionBlockerNeverReported, situation: "This device has never checked in.",
			}, nil
		}
		return machineActionVerdict{
			blocker:   MachineActionBlockerDiagnosticsUnsupported,
			situation: "This device's agent has not said it can collect diagnostics.",
		}, nil
	case store.OperatorCollectDiagnosticsBlockerExecutionUnknown:
		return machineActionVerdict{
			blocker:   MachineActionBlockerExecutionUnknown,
			situation: "The Hub does not know yet whether this device's agent runs jobs.",
		}, nil
	case store.OperatorCollectDiagnosticsBlockerExecutionDisabled:
		return machineActionVerdict{
			blocker:   MachineActionBlockerExecutionDisabled,
			situation: "Job execution is turned off in this device's agent.",
		}, nil
	case store.OperatorCollectDiagnosticsBlockerNonterminalJob:
		return machineActionVerdict{
			blocker: MachineActionBlockerActiveJobs, situation: activeJobsSituation(preview.ActiveJobCount),
		}, nil
	default:
		return machineActionVerdict{},
			fmt.Errorf("operator: unrecognized collect diagnostics blocker %q", string(blocker))
	}
}
