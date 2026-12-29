package web

import (
	"errors"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func actionsPanel(body string) string {
	i := strings.Index(body, `id="actions"`)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	if j := strings.Index(rest, "</p>"); j > 0 {
		return rest[:j]
	}
	return rest
}

var machineActionHrefPattern = regexp.MustCompile(`href="([^"]+)"`)

// listsAction 只看目錄第一欄那個格子，不看整段文字：blocker 的句子裡也會出現
// 「退役」「恢復管理」這些詞。它認得兩種語言的名稱。
func listsAction(panel string, kind operator.MachineActionKind) bool {
	english, _ := navigationLocaleEnglish.text(machineActionTextIDs[kind].label)
	chinese, _ := navigationLocaleTraditionalChinese.text(machineActionTextIDs[kind].label)
	for _, label := range []string{chinese, html.EscapeString(english)} {
		if strings.Contains(panel, ">"+label+"</a>") || strings.Contains(panel, "<td>"+label+"</td>") {
			return true
		}
	}
	return false
}

// 目錄說得出口的每一件事，操作員都必須在同一頁按得到。一個指向不存在段落的
// 連結，等於目錄列了一個做不到的動作。
func TestEveryAvailableActionLinksToSomewhereOnThisPage(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	body := get(t, s, "/machines/"+id)
	panel := actionsPanel(body)
	if panel == "" {
		t.Fatalf("單機頁沒有動作那一節：\n%s", tail(body, 400))
	}
	targets := machineActionHrefPattern.FindAllStringSubmatch(panel, -1)
	if len(targets) == 0 {
		t.Fatalf("動作目錄沒有任何可按的連結：\n%s", panel)
	}
	for _, match := range targets {
		target, err := url.Parse(html.UnescapeString(match[1]))
		if err != nil || target.RequestURI() != "/machines/"+id+"?section=actions" || !strings.HasPrefix(target.Fragment, "action-") {
			t.Errorf("action link %q must select this device's Actions section", match[1])
			continue
		}
		destination := getInLanguage(t, s, target.RequestURI(), "en")
		if !strings.Contains(destination, `aria-current="location">Actions</a>`) ||
			!strings.Contains(destination, `id="`+target.Fragment+`"`) {
			t.Errorf("action link %q did not reach its panel in Actions", match[1])
		}
	}
	for _, kind := range operator.MachineActionKinds() {
		if machineActionAnchors[kind] == "" {
			t.Fatalf("%s 沒有對應到單機頁上的任何段落", kind)
		}
	}
}

func TestTheActionCatalogueNamesEveryActionItsStateAndItsEffect(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	panel := actionsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	for _, kind := range []operator.MachineActionKind{
		operator.MachineActionConnect, operator.MachineActionDiagnosticNoop,
		operator.MachineActionRename, operator.MachineActionNotes,
		operator.MachineActionChannel, operator.MachineActionRevokeEnrollToken,
		operator.MachineActionRetire,
	} {
		ids := machineActionTextIDs[kind]
		if !strings.Contains(panel, mustTextOf(t, localized(ids.label), navigationLocaleTraditionalChinese)) ||
			!strings.Contains(panel, mustTextOf(t, localized(ids.effect), navigationLocaleTraditionalChinese)) {
			t.Fatalf("目錄少了 %s 的名稱或後果：\n%s", kind, panel)
		}
	}
	if listsAction(panel, operator.MachineActionRestore) {
		t.Fatalf("服役中的機器不該列出恢復管理：\n%s", panel)
	}
	if !strings.Contains(panel, `<span class="st green">可用</span>`) ||
		!strings.Contains(panel, `<span class="st amber">被擋</span>`) {
		t.Fatalf("目錄沒有分出可用與被擋：\n%s", panel)
	}
	if !strings.Contains(panel, "現在可用 8 項，被擋 3 項。") {
		t.Fatalf("目錄沒有講出可用與被擋的張數：\n%s", panel)
	}
}

func TestABlockedActionSaysWhatIsTrueNowAndWhatToDoNext(t *testing.T) {
	s, st := newServer(t)
	// 只註冊、從沒回報過的機器：連不上、做不了診斷，票也早就兌換掉了。
	id := enroll(t, st, "quiet1", time.Now().UTC().Add(-time.Hour))
	panel := actionsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	want := "這台沒有還沒兌換的註冊票。"
	if !strings.Contains(panel, want) {
		t.Fatalf("被擋的撤票沒有說明現況：\n%s", panel)
	}
	next := mustTextOf(t, localized(machineActionBlockerTextIDs[operator.MachineActionBlockerNoConnectAddress].nextStep), navigationLocaleTraditionalChinese)
	if !strings.Contains(panel, "這台還沒給出可以連過去的 bat-server 位址。"+next) {
		t.Fatalf("被擋的連線沒有把下一步接在現況後面：\n%s", panel)
	}
	drill := mustTextOf(t, localized(machineActionBlockerTextIDs[operator.MachineActionBlockerNeverReported].nextStep), navigationLocaleTraditionalChinese)
	if !strings.Contains(panel, "這台從來沒有報到過。"+drill) {
		t.Fatalf("被擋的診斷沒有把下一步接在現況後面：\n%s", panel)
	}
	if strings.Contains(panel, `#action-connect"`) ||
		strings.Contains(panel, `#action-diagnostic"`) {
		t.Fatalf("被擋的動作不該是可按的連結：\n%s", panel)
	}
	if !strings.Contains(panel, "現在可用 5 項，被擋 6 項。") {
		t.Fatalf("張數不對：\n%s", panel)
	}
}

func TestARetiredMachineIsOfferedRestoreNotRetirement(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	if err := st.RetireMachine(id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	body := getInLanguage(t, s, "/machines/"+id, "zh-Hant")
	panel := actionsPanel(body)
	if !listsAction(panel, operator.MachineActionRestore) || listsAction(panel, operator.MachineActionRetire) {
		t.Fatalf("退役後的目錄=%s", panel)
	}
	if !strings.Contains(panel, `href="/machines/`+id+`?section=actions#action-lifecycle"`) ||
		!strings.Contains(body, `id="action-lifecycle"`) {
		t.Fatalf("恢復管理沒有連到生命週期那一段：\n%s", panel)
	}
	if !strings.Contains(panel, mustTextOf(t, localized(machineActionBlockerTextIDs[operator.MachineActionBlockerRetired].nextStep), navigationLocaleTraditionalChinese)) {
		t.Fatalf("退役擋住的動作沒有講出下一步：\n%s", panel)
	}
}

func TestAViewOnlyOperatorHasNoActionSectionAtAll(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	body := renderWithCapabilities(t, s, "/machines/"+id,
		operatorauth.CapabilityNames{View: names.View})
	if strings.Contains(body, `id="actions"`) || strings.Contains(body, "#actions") {
		t.Fatalf("view-only 還是看到了動作那一節或它的選單項")
	}
	if !strings.Contains(body, "#monitor") {
		t.Fatalf("view-only 的子選單整個不見了：\n%s", tail(body, 400))
	}
	operateBody := renderWithCapabilities(t, s, "/machines/"+id,
		operatorauth.CapabilityNames{View: names.View, Operate: names.Operate})
	panel := actionsPanel(operateBody)
	if !listsAction(panel, operator.MachineActionDiagnosticNoop) ||
		listsAction(panel, operator.MachineActionRetire) {
		t.Fatalf("operate-only 的目錄=%s", panel)
	}
}

func TestTheDiagnosticDrillCanBeStartedFromTheMachineItself(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	body := get(t, s, "/machines/"+id)
	if !strings.Contains(body, `action="/machines/`+id+`/diagnostic-noop-preview"`) ||
		!strings.Contains(body, `id="action-diagnostic"`) {
		t.Fatalf("單機頁上沒有診斷表單：\n%s", tail(body, 600))
	}
	if !strings.Contains(body, `name="timeout"`) || !strings.Contains(body, `name="reason"`) {
		t.Fatalf("診斷表單少了逾時或理由欄位")
	}
}

func TestTheCataloguePageAgreesWithTheServiceItProjects(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	now := time.Now().UTC()
	detail, err := s.operator.MachineDetail(id, now)
	if err != nil {
		t.Fatal(err)
	}
	connect, err := s.operator.MachineConnect(detail)
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, err := s.operator.MachineLifecycle(id)
	if err != nil {
		t.Fatal(err)
	}
	catalogue, err := s.operator.MachineActions(operator.MachineActionsRequest{
		Detail: detail, Connect: connect, Lifecycle: lifecycle,
		Granted: operator.MachineActionGrant{Operate: true, Admin: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	view := machineActionsViewFrom(catalogue, operator.MachineActionGrant{Operate: true, Admin: true})
	if view == nil || len(view.Rows) != len(catalogue.Actions) {
		t.Fatalf("view=%+v", view)
	}
	panel := actionsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	for _, row := range view.Rows {
		if row.Available && !strings.Contains(panel, `href="/machines/`+id+`?section=actions#`+row.Anchor+`"`) {
			t.Fatalf("%s 在服務裡可用，畫面卻沒給連結：\n%s", row.Kind, panel)
		}
		if !row.Available && !strings.Contains(panel, mustTextOf(t, row.SituationText, navigationLocaleTraditionalChinese)) {
			t.Fatalf("%s 被擋，畫面沒說現況：\n%s", row.Kind, panel)
		}
	}
	if machineActionsViewFrom(operator.MachineActionCatalogue{
		MachineID: id, State: store.MachineLifecycleActive,
	}, operator.MachineActionGrant{}) != nil {
		t.Fatal("只有檢視權限時不應顯示動作目錄")
	}
}

func TestMonitorOnlyActionsWithoutAdmin(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	if _, err := st.DB().Exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", id); err != nil {
		t.Fatal(err)
	}
	grants := operatorauth.CapabilityNames{View: "view", Operate: "operate"}
	for _, language := range []string{"en", "zh-Hant"} {
		body := renderWithCapabilitiesInLanguage(t, s, "/machines/"+id+"?section=actions", grants, language)
		if !strings.Contains(actionsTable(body), mustText(t, navigationLocale(language), "machine.actions.empty")) {
			t.Errorf("%s missing empty Actions table", language)
		}
	}
}

func TestChannelActionMatchesWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		blocker operator.MachineActionBlocker
		code    string
	}{
		{"unobserved", operator.MachineActionBlockerNeverReported, store.OperatorCodeNeverObserved},
		{"busy", operator.MachineActionBlockerActiveJobs, store.OperatorCodeMachineActiveJob},
		{"retired", operator.MachineActionBlockerRetired, store.OperatorCodeMachineRetired},
		{"reporting", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, st := newServer(t)
			const name = "sample-host-1"
			var id string
			if tc.name == "unobserved" {
				id = enroll(t, st, name, st.Now().Add(-time.Hour))
			} else {
				id = onlineMachine(t, st, name)
			}
			switch tc.name {
			case "busy":
				createWebJob(t, st, id, false)
			case "retired":
				if err := st.RetireMachine(id, st.Now()); err != nil {
					t.Fatal(err)
				}
			}
			grant := operator.MachineActionGrant{Admin: true, Operate: true}
			catalogue, err := s.operator.FindingCatalogue(t.Context(), id, operator.FindingActionContext{Now: st.Now(), Granted: grant}, nil)
			if err != nil {
				t.Fatal(err)
			}
			row := machineActionsViewFrom(catalogue, grant).Row(operator.MachineActionChannel)
			if row == nil {
				t.Fatal("missing channel action")
			}
			if row.Blocker != tc.blocker || row.Available != (tc.blocker == "") {
				t.Errorf("channel blocker %q, available %t, want %q", row.Blocker, row.Available, tc.blocker)
			}
			for _, lang := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
				body := getInLanguage(t, s, "/machines/"+id+"?section=actions", string(lang))
				_, rest, found := strings.Cut(body, `id="action-channel"`)
				panel, _, _ := strings.Cut(rest, "</div>")
				if !found || strings.Contains(panel, `action="/machines/`+id+`/channel"`) != (tc.blocker == "") {
					t.Errorf("%s unexpected channel form for %q", lang, tc.blocker)
				}
				if tc.blocker != "" && row.Blocker == tc.blocker {
					for _, word := range []displayText{row.SituationText, row.NextStepText} {
						if word == nil || !strings.Contains(panel, html.EscapeString(mustTextOf(t, word, lang))) {
							t.Errorf("%s missing channel blocker text for %q", lang, tc.blocker)
						}
					}
				}
			}
			before, err := s.operator.MachineChannel(id)
			if err != nil {
				t.Fatal(err)
			}
			req := operator.MachineChannelRequest{MachineID: id, Channel: "stable", ExpectedRevision: &before.Revision, ConfirmDisplayName: name, IdempotencyKey: "change-channel"}
			result, err := s.operator.ChangeMachineChannel(req)
			var refusal *store.OperatorRequestError
			if tc.code != "" {
				if !errors.As(err, &refusal) || refusal.Code != tc.code {
					t.Fatalf("channel write %v want %s", err, tc.code)
				}
			} else if err != nil || result.Channel != req.Channel || result.Revision != before.Revision+1 {
				t.Fatalf("channel write %+v: %v", result, err)
			}
			if tc.name == "busy" {
				req.Channel, req.IdempotencyKey = before.Channel, "same-channel"
				result, err = s.operator.ChangeMachineChannel(req)
				if err != nil || result.Revision != before.Revision || result.Channel != before.Channel {
					t.Fatalf("same channel %+v: %v", result, err)
				}
			}
		})
	}
}
