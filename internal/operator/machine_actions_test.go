package operator

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func machineActionsFixture(t *testing.T, name string, jobsEnabled *bool) (*Service, *store.Store, string, time.Time) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	machineID, token, err := st.CreateEnrollTokenFor(name, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: token,
		Hostname: name, OS: "linux", Arch: "amd64", UnixUser: "operator-test",
	}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now.Add(-30 * time.Second),
		AgentVersion: "v-test", AgentStartedAt: now.Add(-time.Hour), AgentSeq: 1,
		JobsEnabled: jobsEnabled,
	}, now.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	return New(st), st, machineID, now
}

func enabledCheckin() *bool { value := true; return &value }

func allGrants() MachineActionGrant { return MachineActionGrant{Operate: true, Admin: true} }

func catalogueOf(t *testing.T, service *Service, machineID string, now time.Time,
	grant MachineActionGrant,
) MachineActionCatalogue {
	t.Helper()
	return catalogueWith(t, service, machineID, now, grant, "", "", false)
}

func catalogueWith(t *testing.T, service *Service, machineID string, now time.Time,
	grant MachineActionGrant, callerID, assignedID string, linked bool,
) MachineActionCatalogue {
	t.Helper()
	detail, err := service.MachineDetail(machineID, now)
	if err != nil {
		t.Fatal(err)
	}
	connect, err := service.MachineConnect(detail)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := service.MachineLifecycle(machineID)
	if err != nil {
		t.Fatal(err)
	}
	catalogue, err := service.MachineActions(MachineActionsRequest{
		Detail: detail, Connect: connect, Lifecycle: lifecycle, Granted: grant,
		OperatorTailnetUserID: callerID, AssignedUserID: assignedID, TerminalLinked: linked,
	})
	if err != nil {
		t.Fatal(err)
	}
	return catalogue
}

func actionIn(t *testing.T, catalogue MachineActionCatalogue, kind MachineActionKind) MachineAction {
	t.Helper()
	for _, action := range catalogue.Actions {
		if action.Kind == kind {
			return action
		}
	}
	t.Fatalf("目錄裡沒有 %s：%+v", kind, catalogue.Actions)
	return MachineAction{}
}

func absentIn(t *testing.T, catalogue MachineActionCatalogue, kind MachineActionKind) {
	t.Helper()
	for _, action := range catalogue.Actions {
		if action.Kind == kind {
			t.Fatalf("目錄不該列出 %s：%+v", kind, action)
		}
	}
}

func TestMachineActionsSchemaVersionIncludesSurface(t *testing.T) {
	if MachineActionsSchemaVersion != 9 {
		t.Fatalf("machine actions schema=%d want=9", MachineActionsSchemaVersion)
	}
	if kinds := MachineActionKinds(); len(kinds) != 14 || kinds[13] != MachineActionIdentityAccept || kinds[1] != MachineActionOpenTerminal ||
		kinds[3] != MachineActionDeviceSync || kinds[4] != MachineActionCollectDiagnostics ||
		kinds[5] != MachineActionRename || kinds[6] != MachineActionNotes {
		t.Fatalf("machine action kinds=%v", kinds)
	}
}

// 開一張真的診斷工作單，讓這台機器留下一張未結束的工作單。
func startDiagnosticJob(t *testing.T, service *Service, machineID string) {
	t.Helper()
	preview, err := service.PreviewDiagnosticNoop(DiagnosticNoopPreviewRequest{
		MachineID: machineID, ExecutionTimeoutSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateDiagnosticNoop(DiagnosticNoopRequest{
		MachineID: machineID, ExecutionTimeoutSeconds: 60,
		ConfirmDisplayName: preview.DisplayName, PreviewDigest: preview.PreviewDigest,
		Reason: "catalogue test", IdempotencyKey: "catalogue-diagnostic",
		Actor: Actor{SourceKind: SourceKindOperatorAPI, AuthSubject: "test"},
	}); err != nil {
		t.Fatal(err)
	}
}

// 「這個操作員碰得到任何一個動作嗎」只能有一個答案：目錄給的那個。子選單用的是
// 這個函式，目錄用的是同一組 shape，所以兩邊不會對同一個 capability 講不同的話。
func TestWhetherAnyActionIsReachableIsTheSameQuestionTheCatalogueAnswers(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "actions-reachable", enabledCheckin())
	for _, grant := range []MachineActionGrant{
		{}, {Operate: true}, {Admin: true}, {Operate: true, Admin: true},
	} {
		catalogue := catalogueOf(t, service, machineID, now, grant)
		if got := MachineActionsReachable(grant); got != (len(catalogue.Actions) > 0) {
			t.Fatalf("grant=%+v 說碰得到=%t，目錄有 %d 項", grant, got, len(catalogue.Actions))
		}
	}
}

func TestEveryActionSaysWhatItIsWhoMayRunItAndWhereItGoes(t *testing.T) {
	kinds := MachineActionKinds()
	if len(kinds) != len(machineActionShapes) {
		t.Fatalf("kinds=%d shapes=%d", len(kinds), len(machineActionShapes))
	}
	seen := map[string]MachineActionKind{}
	for _, kind := range kinds {
		shape := machineActionShapes[kind]
		if shape.label == "" || shape.effect == "" {
			t.Fatalf("%s 少了名字或後果：%+v", kind, shape)
		}
		switch shape.surface {
		case MachineActionSurfaceOperatorAPI:
			if shape.method == "" || shape.path == "" {
				t.Fatalf("%s 的 operator API surface 沒有方法或路徑：%+v", kind, shape)
			}
		case MachineActionSurfaceWeb:
			if shape.method != "" || shape.path != "" || shape.previewPath != "" {
				t.Fatalf("%s 的 web surface 帶了方法或路徑：%+v", kind, shape)
			}
		default:
			t.Fatalf("%s 的 surface 是 %q", kind, shape.surface)
		}
		if MachineActionLabel(kind) != shape.label || MachineActionEffect(kind) != shape.effect {
			t.Fatalf("%s 的對外名稱與 shape 不一致", kind)
		}
		switch shape.capability {
		case MachineActionCapabilityOperate, MachineActionCapabilityAdmin:
		default:
			t.Fatalf("%s 的 capability 是 %q", kind, shape.capability)
		}
		switch shape.confirm {
		case MachineActionConfirmNone, MachineActionConfirmDisplayName:
		default:
			t.Fatalf("%s 的 confirm 是 %q", kind, shape.confirm)
		}
		if shape.surface == MachineActionSurfaceOperatorAPI {
			key := shape.method + " " + shape.path
			if other, dup := seen[key]; dup && !(kind == MachineActionRestore && other == MachineActionRetire) {
				t.Fatalf("%s 與 %s 指到同一條路徑 %s", kind, other, key)
			}
			seen[key] = kind
		}
	}
}

func TestEveryBlockerSaysWhatIsTrueNow(t *testing.T) {
	blockers := []MachineActionBlocker{
		MachineActionBlockerRetired, MachineActionBlockerNeverReported,
		MachineActionBlockerExecutionUnknown, MachineActionBlockerExecutionDisabled,
		MachineActionBlockerActiveJobs, MachineActionBlockerNoPendingToken, MachineActionBlockerTicketExpired,
		MachineActionBlockerNoConnectAddress, MachineActionBlockerTerminalNotLinked,
		MachineActionBlockerTerminalLimitReached, MachineActionBlockerDeviceSyncUnsupported,
		MachineActionBlockerDiagnosticsUnsupported, MachineActionBlockerCredentialUnavailable, MachineActionBlockerCredentialRotationPending,
		MachineActionBlockerCredentialRotationNeedsAgent, MachineActionBlockerMonitorOnly,
	}
	// 只有「操作員得先去清掉」的 blocker 才有下一步；沒東西可撤銷不是待辦事項。
	withoutNextStep := map[MachineActionBlocker]bool{MachineActionBlockerNoPendingToken: true}
	for _, blocker := range blockers {
		next := MachineActionBlockerNextStep(blocker)
		if withoutNextStep[blocker] != (next == "") {
			t.Fatalf("%s 的下一步是 %q", blocker, next)
		}
	}
	if MachineActionBlockerNextStep("no-such-blocker") != "" {
		t.Fatal("不認得的 blocker 不該生出下一步")
	}
}

func TestTheCatalogueOnlyListsWhatThisOperatorMayRun(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "grants", enabledCheckin())
	full := catalogueOf(t, service, machineID, now, allGrants())
	if len(full.Actions) != 11 || full.Available+full.Blocked != len(full.Actions) {
		t.Fatalf("full=%+v", full)
	}
	operateOnly := catalogueOf(t, service, machineID, now, MachineActionGrant{Operate: true})
	for _, action := range operateOnly.Actions {
		if action.Capability != MachineActionCapabilityOperate {
			t.Fatalf("operate-only 看到 %+v", action)
		}
	}
	absentIn(t, operateOnly, MachineActionRetire)
	absentIn(t, operateOnly, MachineActionChannel)
	if len(operateOnly.Actions) != 4 {
		t.Fatalf("operate-only 目錄=%+v", operateOnly.Actions)
	}
	none := catalogueOf(t, service, machineID, now, MachineActionGrant{})
	if len(none.Actions) != 0 || none.Available != 0 || none.Blocked != 0 {
		t.Fatalf("沒有任何 capability 卻看到 %+v", none)
	}
}

func TestTheCatalogueNamesTheMachineItJustRead(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "identity", enabledCheckin())
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	if catalogue.SchemaVersion != MachineActionsSchemaVersion || catalogue.MachineID != machineID ||
		catalogue.DisplayName != "identity" || catalogue.State != MachineLifecycleStateActive ||
		!catalogue.EvaluatedAt.Equal(now) {
		t.Fatalf("catalogue=%+v", catalogue)
	}
}

func TestTheCatalogueRefusesSourcesAboutDifferentMachines(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "coherence-a", enabledCheckin())
	otherService, _, otherID, _ := machineActionsFixture(t, "coherence-b", enabledCheckin())
	detail, err := service.MachineDetail(machineID, now)
	if err != nil {
		t.Fatal(err)
	}
	connect, err := service.MachineConnect(detail)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := service.MachineLifecycle(machineID)
	if err != nil {
		t.Fatal(err)
	}
	otherLifecycle, err := otherService.MachineLifecycle(otherID)
	if err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]MachineActionsRequest{
		"沒有 detail":    {Connect: connect, Lifecycle: lifecycle, Granted: allGrants()},
		"另一台的 connect": {Detail: detail, Connect: MachineConnectResult{MachineID: otherID}, Lifecycle: lifecycle, Granted: allGrants()},
		"另一台的生命週期":     {Detail: detail, Connect: connect, Lifecycle: otherLifecycle, Granted: allGrants()},
	} {
		if _, err := service.MachineActions(req); err == nil {
			t.Fatalf("%s 沒有被拒絕", name)
		}
	}
}

func TestConnectWaitsForAnAddressTheAgentHasNotGivenYet(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "connect-gap", enabledCheckin())
	blocked := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionConnect)
	if blocked.Available || blocked.Blocker != MachineActionBlockerNoConnectAddress ||
		blocked.Situation == "" || blocked.NextStep == "" {
		t.Fatalf("connect=%+v", blocked)
	}
	recordMachineConnectObservation(t, st, machineID, model.Identity{
		Hostname: "connect-gap", OS: "linux", Arch: "amd64", UnixUser: "operator-test",
		TailscaleIP: "100.64.0.21",
	}, model.BAT{Running: true, Port: 4321, ListenAddrs: []string{"100.64.0.21"}},
		now.Add(-2*time.Minute), now.Add(-time.Minute))
	open := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionConnect)
	if !open.Available || open.Blocker != "" || open.Situation != "" || open.NextStep != "" {
		t.Fatalf("connect=%+v", open)
	}
}

func TestARetiredMachineOffersRestoreInsteadOfRetire(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "retire-direction", enabledCheckin())
	active := catalogueOf(t, service, machineID, now, allGrants())
	if retire := actionIn(t, active, MachineActionRetire); !retire.Available {
		t.Fatalf("retire=%+v", retire)
	}
	absentIn(t, active, MachineActionRestore)

	if err := st.RetireMachine(machineID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	retired := catalogueOf(t, service, machineID, now, allGrants())
	if retired.State != MachineLifecycleStateRetired {
		t.Fatalf("state=%q", retired.State)
	}
	restore := actionIn(t, retired, MachineActionRestore)
	if !restore.Available || restore.PreviewPath == "" {
		t.Fatalf("restore=%+v", restore)
	}
	absentIn(t, retired, MachineActionRetire)
}

func TestRetirementClosesChannelAndDiagnosticsAndSaysWhen(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "retire-effects", enabledCheckin())
	retiredAt := time.Now().UTC()
	if err := st.RetireMachine(machineID, retiredAt); err != nil {
		t.Fatal(err)
	}
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	channel := actionIn(t, catalogue, MachineActionChannel)
	if channel.Available || channel.Blocker != MachineActionBlockerRetired ||
		channel.NextStep != MachineActionBlockerNextStep(MachineActionBlockerRetired) {
		t.Fatalf("channel=%+v", channel)
	}
	if want := retiredAt.Local().Format("2006-01-02 15:04"); channel.Situation != "This device was retired on "+want+"." {
		t.Fatalf("channel situation=%q", channel.Situation)
	}
	diagnostic := actionIn(t, catalogue, MachineActionDiagnosticNoop)
	if diagnostic.Available || diagnostic.Blocker != MachineActionBlockerRetired {
		t.Fatalf("diagnostic=%+v", diagnostic)
	}
}

// An unfinished job holds back the drill and a channel change. Retiring
// withdraws a queued device action, so Retire stays available until the device
// claims the job; a claimed job holds Retire back too.
func TestAnUnfinishedJobHoldsBackBothTheDrillAndRetirement(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "active-job", enabledCheckin())
	recordMachineConnectObservation(t, st, machineID, model.Identity{Hostname: "sample-host-1", OS: "linux", Arch: "amd64"}, model.BAT{}, now, now)
	startDiagnosticJob(t, service, machineID)
	blocked := func(catalogue MachineActionCatalogue, kinds ...MachineActionKind) {
		t.Helper()
		for _, kind := range kinds {
			action := actionIn(t, catalogue, kind)
			if action.Available || action.Blocker != MachineActionBlockerActiveJobs ||
				action.Situation != "This device has 1 unfinished job." || action.NextStep == "" {
				t.Fatalf("%s=%+v", kind, action)
			}
		}
	}
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	blocked(catalogue, MachineActionDiagnosticNoop, MachineActionChannel)
	if retire := actionIn(t, catalogue, MachineActionRetire); !retire.Available || retire.Blocker != "" {
		t.Fatalf("retire with a queued diagnostic job=%+v, want available", retire)
	}
	var jobID string
	if err := st.DB().QueryRow(`SELECT job_id FROM jobs WHERE machine_id=?`, machineID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimJob(jobID, machineID, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	blocked(catalogueOf(t, service, machineID, now, allGrants()),
		MachineActionDiagnosticNoop, MachineActionRetire, MachineActionChannel)
}

func TestTheDrillRepeatsItsOwnPreviewsVerdictAtEveryTimeout(t *testing.T) {
	disabled := false
	for _, tc := range []struct {
		name    string
		enabled *bool
		want    MachineActionBlocker
	}{
		{"還不知道 agent 有沒有開執行", nil, MachineActionBlockerExecutionUnknown},
		{"agent 關掉了執行", &disabled, MachineActionBlockerExecutionDisabled},
		{"agent 開著執行", enabledCheckin(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, st, machineID, now := machineActionsFixture(t, "drill", tc.enabled)
			action := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()),
				MachineActionDiagnosticNoop)
			if action.Blocker != tc.want || action.Available != (tc.want == "") {
				t.Fatalf("action=%+v want=%q", action, tc.want)
			}
			// 目錄用預設 timeout 問 preview。合法範圍的兩端都必須給同一個答案，
			// 否則操作員填的秒數會讓目錄跟寫入路徑講出不同的話。
			for _, timeout := range []int{
				store.OperatorDiagnosticNoopMinTimeoutSeconds,
				store.OperatorDiagnosticNoopDefaultTimeout,
				store.OperatorDiagnosticNoopMaxTimeoutSeconds,
			} {
				preview, err := st.PreviewOperatorDiagnosticNoop(machineID, timeout)
				if err != nil {
					t.Fatal(err)
				}
				if action.Available != (len(preview.Blockers) == 0) {
					t.Fatalf("timeout=%d preview blockers=%v 目錄說 available=%t",
						timeout, preview.Blockers, action.Available)
				}
			}
		})
	}
}

func TestNeverReportedTicketRevocationUntilExpiry(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 30, 0, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	machineID, _, err := st.CreateEnrollTokenFor("never-reported", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	service := New(st)
	catalogue := catalogueOf(t, service, machineID, now, allGrants())
	drill := actionIn(t, catalogue, MachineActionDiagnosticNoop)
	if drill.Available || drill.Blocker != MachineActionBlockerNeverReported ||
		drill.Situation != "This device has never checked in." || drill.NextStep == "" {
		t.Fatalf("drill=%+v", drill)
	}
	revoke := actionIn(t, catalogue, MachineActionRevokeEnrollToken)
	if !revoke.Available || revoke.PreviewPath == "" || revoke.Blocker != "" {
		t.Fatalf("revoke=%+v", revoke)
	}

	now = now.Add(5 * time.Minute)
	revoke = actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionRevokeEnrollToken)
	if revoke.Available || revoke.Blocker != MachineActionBlockerTicketExpired ||
		revoke.Situation != "The enrollment ticket expired at 2026-01-02 12:31 and can no longer be used." ||
		revoke.NextStep == "" {
		t.Fatalf("expired ticket: %+v", revoke)
	}
}

func TestARedeemedTicketLeavesNothingToRevoke(t *testing.T) {
	service, _, machineID, now := machineActionsFixture(t, "redeemed", enabledCheckin())
	revoke := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()),
		MachineActionRevokeEnrollToken)
	if revoke.Available || revoke.Blocker != MachineActionBlockerNoPendingToken ||
		revoke.Situation == "" || revoke.NextStep != "" {
		t.Fatalf("revoke=%+v", revoke)
	}
}

func TestTheActionCatalogueSaysTheseExactWords(t *testing.T) {
	wants := []struct {
		kind   MachineActionKind
		label  string
		effect string
	}{
		{MachineActionConnect, "Connect to this device's BAT", "Gets this device's bat-server address and records the action. The device does not change."},
		{MachineActionOpenTerminal, "Open terminal", "Opens a terminal on this device for you to type in. Closing or refreshing the terminal page, or losing the connection, ends whatever runs in it."},
		{MachineActionDiagnosticNoop, "Open a diagnostic job", "Opens a job that changes no settings and runs the whole dispatch and report path."},
		{MachineActionDeviceSync, "Sync device data", "Creates one sync job. When it finishes, the agent collects a full report of the device and sends it. Device settings do not change."},
		{MachineActionCollectDiagnostics, "Collect diagnostics", "Asks the agent for a small, redacted bundle of its version, disk space, job progress and recent log lines. The device's settings do not change."},
		{MachineActionRename, "Rename", "Changes the Hub registry name and name-based expectations. The device ID, the agent, and the device's hostname stay the same."},
		{MachineActionNotes, "Edit registry notes", "Updates the notes in the Hub registry. The device settings and the agent do not change."},
		{MachineActionChannel, "Assign deployment channel", "Changes which deployments this device receives. Jobs already running are not affected."},
		{MachineActionRevokeEnrollToken, "Revoke enrollment ticket", "Invalidates the unused enrollment ticket. The registry entry and issued agent credentials stay unchanged."},
		{MachineActionIdentityAccept, "Accept identity", "Keeps one identity and clears the conflict. A report from another identity brings the conflict back."},
		{MachineActionRetire, "Retire", "Removes the device from the device total and rejects its agent. The registry entry, history, channel, and credentials are kept."},
		{MachineActionRestore, "Restore management", "Returns the device to the device total and accepts its agent again. History from while it was retired is kept."},
		{MachineActionRotateCredential, "Rotate Agent credential", "The Agent gets a new credential at its next check-in and the current one stops working shortly after. The device keeps reporting."},
		{MachineActionRevokeCredential, "Revoke Agent credential", "The Agent is refused from now on. The registry entry and its history stay; enrolling with a new ticket manages the device again."},
	}
	covered := make(map[MachineActionKind]bool, len(wants))
	for _, want := range wants {
		covered[want.kind] = true
		t.Run(string(want.kind), func(t *testing.T) {
			if got := MachineActionLabel(want.kind); got != want.label {
				t.Errorf("動作名稱實際是 %q，期望是 %q", got, want.label)
			}
			if got := MachineActionEffect(want.kind); got != want.effect {
				t.Errorf("動作效果實際是 %q，期望是 %q", got, want.effect)
			}
		})
	}
	for _, kind := range MachineActionKinds() {
		if !covered[kind] {
			t.Errorf("目錄多了一個動作 %q，但沒有人逐字讀過它對操作員說的話", kind)
		}
	}
}

// 這張表是手寫的，新增 blocker 常數時要自己回來加一列。
func TestABlockedActionSaysTheseExactNextSteps(t *testing.T) {
	wants := []struct {
		blocker MachineActionBlocker
		next    string
	}{
		{MachineActionBlockerRetired, "Restore management to bring it back into the device total."},
		{MachineActionBlockerNeverReported, "Wait for its first check-in."},
		{MachineActionBlockerExecutionUnknown, "Wait for the next check-in to report the agent's job setting."},
		{MachineActionBlockerExecutionDisabled, "Turn on job execution in the agent on that device."},
		{MachineActionBlockerActiveJobs, "Wait for the unfinished jobs to end, or resolve them on the Jobs page."},
		{MachineActionBlockerTicketExpired, "A new enrollment ticket creates a new registration."},
		{MachineActionBlockerNoConnectAddress, "Wait for the agent to report the bat-server listening address."},
		{MachineActionBlockerTerminalNotLinked, "Check that the agent and bat-server are running on this device."},
		{MachineActionBlockerTerminalLimitReached, "Close one of the terminal tabs first."},
		{MachineActionBlockerDeviceSyncUnsupported, "Update the agent on that device, then wait for its next check-in."},
		{MachineActionBlockerDiagnosticsUnsupported, "Update the agent on that device, then wait for its next check-in."},
		{MachineActionBlockerCredentialUnavailable, "Enroll the device with a new enrollment ticket."},
		{MachineActionBlockerCredentialRotationPending, "Wait for the Agent's next check-in."},
		{MachineActionBlockerCredentialRotationNeedsAgent, "Update the Agent on this device."},
		{MachineActionBlockerMonitorOnly, "Change its machine profile to Managed."},
	}
	for _, want := range wants {
		t.Run(string(want.blocker), func(t *testing.T) {
			if got := MachineActionBlockerNextStep(want.blocker); got != want.next {
				t.Errorf("blocker 下一步實際是 %q，期望是 %q", got, want.next)
			}
		})
	}

	// 沒東西可撤銷不是待辦事項。
	if got := MachineActionBlockerNextStep(MachineActionBlockerNoPendingToken); got != "" {
		t.Errorf("沒有待Revoke enrollment ticket時，下一步實際是 %q，期望是 %q", got, "")
	}
}

// Sync device data follows the Store's device sync preview: an agent that has
// not confirmed device-sync v1 is blocked with its own reason, a device that
// never checked in says so, and a capable agent with jobs on may run it.
func TestSyncDeviceDataFollowsTheAgentsSyncCapability(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "sync-old-agent", enabledCheckin())
	sync := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionDeviceSync)
	if sync.Available || sync.Blocker != MachineActionBlockerDeviceSyncUnsupported ||
		sync.Situation != "This device's agent has not said it can sync on request." ||
		sync.NextStep != "Update the agent on that device, then wait for its next check-in." ||
		sync.Path != "/v1/operator/machines/{id}/device-sync-jobs" ||
		sync.PreviewPath != "/v1/operator/machines/{id}/device-sync-preview" ||
		sync.Confirm != MachineActionConfirmDisplayName || sync.Capability != MachineActionCapabilityOperate {
		t.Fatalf("old agent sync=%+v", sync)
	}

	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now.Add(-10 * time.Second),
		AgentVersion: "v-test", AgentStartedAt: now.Add(-time.Hour), AgentSeq: 2,
		JobsEnabled: enabledCheckin(), DeviceSyncV1: true,
	}, now.Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	sync = actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionDeviceSync)
	if !sync.Available || sync.Blocker != "" || sync.Situation != "" || sync.NextStep != "" {
		t.Fatalf("capable agent sync=%+v", sync)
	}

	fresh, err := store.Open(filepath.Join(t.TempDir(), "never.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	neverID, _, err := fresh.CreateEnrollTokenFor("sync-never-reported", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	never := actionIn(t, catalogueOf(t, New(fresh), neverID, now, allGrants()), MachineActionDeviceSync)
	if never.Available || never.Blocker != MachineActionBlockerNeverReported ||
		never.Situation != "This device has never checked in." {
		t.Fatalf("never reported sync=%+v", never)
	}
}

// Collect diagnostics follows the Store's diagnostics preview the same way:
// an agent that has not confirmed collect-diagnostics v1 is blocked with its
// own reason, and a capable agent with jobs on may run it.
func TestCollectDiagnosticsFollowsTheAgentsDiagnosticsCapability(t *testing.T) {
	service, st, machineID, now := machineActionsFixture(t, "diagnostics-old-agent", enabledCheckin())
	collect := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionCollectDiagnostics)
	if collect.Available || collect.Blocker != MachineActionBlockerDiagnosticsUnsupported ||
		collect.Situation != "This device's agent has not said it can collect diagnostics." ||
		collect.NextStep != "Update the agent on that device, then wait for its next check-in." ||
		collect.Path != "/v1/operator/machines/{id}/collect-diagnostics-jobs" ||
		collect.PreviewPath != "/v1/operator/machines/{id}/collect-diagnostics-preview" ||
		collect.Confirm != MachineActionConfirmDisplayName || collect.Capability != MachineActionCapabilityOperate {
		t.Fatalf("old agent collect=%+v", collect)
	}

	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now.Add(-10 * time.Second),
		AgentVersion: "v-test", AgentStartedAt: now.Add(-time.Hour), AgentSeq: 2,
		JobsEnabled: enabledCheckin(), CollectDiagnosticsV1: true,
	}, now.Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	collect = actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionCollectDiagnostics)
	if !collect.Available || collect.Blocker != "" || collect.Situation != "" || collect.NextStep != "" {
		t.Fatalf("capable agent collect=%+v", collect)
	}
	// A device that can collect diagnostics but not sync is still blocked for sync.
	sync := actionIn(t, catalogueOf(t, service, machineID, now, allGrants()), MachineActionDeviceSync)
	if sync.Available || sync.Blocker != MachineActionBlockerDeviceSyncUnsupported {
		t.Fatalf("diagnostics-only agent sync=%+v", sync)
	}
}
