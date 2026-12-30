package web

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func checkAIReceiptText(t *testing.T, text displayText, ids ...string) {
	t.Helper()
	if text == nil {
		t.Fatalf("missing text for %v", ids)
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		var parts []string
		for _, id := range ids {
			msg := messages[id]
			if msg.en == "" || msg.zhHant == "" || msg.en == msg.zhHant {
				t.Fatalf("missing translation for %s", id)
			}
			parts = append(parts, mustText(t, locale, id))
		}
		want := strings.Join(parts, mustText(t, locale, "list.separator"))
		got := mustTextOf(t, text, locale)
		if got != want {
			t.Errorf("%s %v = %q, want %q", locale, ids, got, want)
		}
	}
}

func checkAIReceiptCell(t *testing.T, cell aiReceiptCell, tone, label, detail string) {
	t.Helper()
	if cell.Tone != tone || cell.Label.ID != label || (cell.Detail == nil) != (detail == "") {
		t.Fatalf("cell = %+v, want %s %s with detail %q", cell, tone, label, detail)
	}
	checkAIReceiptText(t, cell.Label, label)
	if detail != "" {
		checkAIReceiptText(t, cell.Detail, detail)
	}
}

func TestAIPolicyReceiptApplied(t *testing.T) {
	type example struct{ state, code, tone, label, detail string }
	cases := []example{
		{"applied", "", "green", "ai_policy.applied.applied", ""},
		{"pending", "", "grey", "ai_policy.applied.pending", "ai_policy.applied.pending.detail"},
		{"monitor_only", "", "grey", "ai_policy.applied.monitor_only", "ai_policy.delivered.monitor_only.detail"},
		{"helper_not_installed", "", "amber", "ai_policy.applied.helper_not_installed", "ai_policy.applied.helper_not_installed.detail"},
		{"disabled", "", "amber", "ai_policy.applied.disabled", "ai_policy.applied.disabled.detail"},
		{"expired", "", "amber", "ai_policy.applied.expired", "ai_policy.applied.expired.detail"},
		{"rejected", "config_invalid", "red", "ai_policy.applied.rejected", "judge.ai_helper_rejected_config_invalid"},
		{"rejected", "inbox_unsafe", "red", "ai_policy.applied.rejected", "judge.ai_helper_rejected_inbox_unsafe"},
		{"rejected", "unknown", "red", "ai_policy.applied.rejected", ""},
		{"problem", "partial", "amber", "ai_policy.applied.partial", "ai_policy.applied.partial.detail"},
		{"problem", "status_unreadable", "amber", "ai_policy.applied.status_unreadable", "ai_policy.applied.status_unreadable.detail"},
		{"problem", "unknown", "grey", "ai_policy.delivered.unknown", ""},
		{"none", "", "grey", "ai_policy.applied.none", ""},
		{"unknown", "", "grey", "ai_policy.delivered.unknown", ""},
	}
	for _, code := range model.AIPolicyRejectCodes {
		cases = append(cases, example{"rejected", code, "red", "ai_policy.applied.rejected", "judge.ai_helper_rejected_" + code})
	}
	for _, tc := range cases {
		t.Run(tc.state+"/"+tc.code, func(t *testing.T) {
			cell := aiAppliedView(store.AIReceipt{State: tc.state, Error: tc.code})
			checkAIReceiptCell(t, cell, tc.tone, tc.label, tc.detail)
		})
	}
}

func TestAIPolicyReceiptChecked(t *testing.T) {
	for _, tc := range []struct{ state, tone, label, detail string }{
		{"matches", "green", "ai_policy.checked.matches", ""},
		{"pending", "grey", "ai_policy.checked.pending", "ai_policy.checked.pending.detail"},
		{"problem", "amber", "ai_policy.checked.problem", "ai_policy.checked.problem.detail"},
		{"none", "grey", "ai_policy.checked.none", ""},
		{"unknown", "grey", "ai_policy.delivered.unknown", ""},
	} {
		t.Run(tc.state, func(t *testing.T) {
			checkAIReceiptCell(t, aiCheckedView(store.AIReceipt{State: tc.state}), tc.tone, tc.label, tc.detail)
		})
	}
}

func TestAIPolicyReceiptInEffect(t *testing.T) {
	for _, tc := range []struct {
		inEffect                    bool
		delivered, applied, checked string
		tone, label                 string
	}{
		{true, "delivered", "applied", "matches", "green", "in_effect"},
		{true, "none", "monitor_only", "problem", "green", "in_effect"},
		{false, "none", "none", "none", "grey", "no_role"},
		{false, "none", "monitor_only", "problem", "grey", "no_role"},
		{false, "monitor_only", "pending", "pending", "grey", "monitor_only"},
		{false, "delivered", "monitor_only", "pending", "grey", "monitor_only"},
		{false, "rejected", "monitor_only", "problem", "grey", "monitor_only"},
		{false, "rejected", "pending", "pending", "amber", "not_in_effect"},
		{false, "agent_update_required", "pending", "pending", "amber", "not_in_effect"},
		{false, "pending", "rejected", "pending", "amber", "not_in_effect"},
		{false, "pending", "problem", "pending", "amber", "not_in_effect"},
		{false, "pending", "helper_not_installed", "pending", "amber", "not_in_effect"},
		{false, "pending", "disabled", "pending", "amber", "not_in_effect"},
		{false, "pending", "expired", "pending", "amber", "not_in_effect"},
		{false, "pending", "pending", "problem", "amber", "not_in_effect"},
		{false, "pending", "pending", "pending", "grey", "not_in_effect"},
		{false, "unknown", "unknown", "unknown", "grey", "not_in_effect"},
	} {
		t.Run(tc.delivered+"/"+tc.applied+"/"+tc.checked+"/"+tc.label, func(t *testing.T) {
			m := store.AIMachineReport{InEffect: tc.inEffect, Delivered: store.AIReceipt{State: tc.delivered},
				Applied: store.AIReceipt{State: tc.applied}, Checked: store.AIReceipt{State: tc.checked}}
			checkAIReceiptCell(t, aiInEffectView(m), tc.tone, "ai_policy.effect."+tc.label, "")
		})
	}
}

func TestAIPolicyReceiptHelper(t *testing.T) {
	for _, tc := range []struct{ state, tone, label string }{
		{"unreported", "grey", "machine.ai_policy.helper.unreported"},
		{"not_installed", "grey", "machine.ai_policy.helper.not_installed"},
		{"config_unusable", "red", "machine.ai_policy.helper.config_unusable"},
		{"status_unavailable", "amber", "machine.ai_policy.helper.status_unavailable"},
		{"disabled", "amber", "machine.ai_policy.helper.disabled"},
		{"applied", "green", "machine.ai_policy.helper.installed"},
		{"partial", "green", "machine.ai_policy.helper.installed"},
		{"expired", "green", "machine.ai_policy.helper.installed"},
		{"monitor_only", "green", "machine.ai_policy.helper.installed"},
		{"rejected", "green", "machine.ai_policy.helper.installed"},
		{"no_bundle", "green", "machine.ai_policy.helper.installed"},
		{"unknown", "grey", "ai_policy.delivered.unknown"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			v := aiHelperStatusView(store.AIHelperReport{State: tc.state})
			checkAIReceiptCell(t, v.Cell, tc.tone, tc.label, "")
			if v.Version != "" || v.Reported != nil {
				t.Errorf("unexpected helper metadata: %+v", v)
			}
		})
	}
	report := store.AIHelperReport{State: "applied", Version: "1.2.3", ObservedAt: "2026-12-10T13:14:15Z"}
	v := aiHelperStatusView(report)
	if v.Version != report.Version || v.Reported == nil || v.Reported.Time == nil || v.Reported.Time.Format(time.RFC3339) != report.ObservedAt {
		t.Errorf("incorrect helper metadata: %+v", v)
	}
}

func aiReceiptFileRow(t *testing.T, f store.AIFileReport) aiFileStatusRow {
	t.Helper()
	if f.FileID == "" {
		f.FileID = "claude-code/managed-settings"
	}
	rows := aiFileStatusRows(store.AIMachineReport{Files: []store.AIFileReport{f}})
	if len(rows) != 1 || rows[0].FileID != f.FileID {
		t.Fatalf("rows for %s = %+v", f.FileID, rows)
	}
	return rows[0]
}

func TestAIPolicyReceiptFileHelper(t *testing.T) {
	for _, tc := range []struct{ result, tone, label string }{
		{"", "grey", "machine.ai_policy.file.not_reported"},
		{"applied", "green", "machine.ai_policy.file.applied"},
		{"adopted", "green", "machine.ai_policy.file.adopted"},
		{"out_of_date", "amber", "machine.ai_policy.file.out_of_date"},
		{"takeover_required", "amber", "machine.ai_policy.file.takeover_required"},
		{"drifted", "amber", "machine.ai_policy.file.drifted"},
		{"concurrent_change", "amber", "machine.ai_policy.file.concurrent_change"},
		{"removed", "grey", "machine.ai_policy.file.removed"},
		{"clear", "grey", "machine.ai_policy.file.clear"},
		{"symlink", "red", "machine.ai_policy.file.symlink"},
		{"alias", "red", "machine.ai_policy.file.alias"},
		{"not_regular", "red", "machine.ai_policy.file.not_regular"},
		{"too_large", "red", "machine.ai_policy.file.too_large"},
		{"unsafe_permissions", "red", "machine.ai_policy.file.unsafe_permissions"},
		{"unreadable", "red", "machine.ai_policy.file.unreadable"},
		{"parse_failed", "red", "machine.ai_policy.file.parse_failed"},
		{"write_failed", "red", "machine.ai_policy.file.write_failed"},
		{"unknown", "grey", "ai_policy.delivered.unknown"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			row := aiReceiptFileRow(t, store.AIFileReport{Result: tc.result})
			checkAIReceiptCell(t, row.Helper, tc.tone, tc.label, "")
			codex := aiReceiptFileRow(t, store.AIFileReport{FileID: "codex/requirements", Result: tc.result})
			checkAIReceiptCell(t, codex.Helper, "grey", "machine.ai_policy.file.not_written", "")
		})
	}
}

func TestAIPolicyReceiptFileCheck(t *testing.T) {
	for _, tc := range []struct{ path, tone, label string }{
		{"", "grey", "machine.ai_policy.file.not_reported"},
		{"symlink", "red", "machine.ai_policy.file.symlink"},
		{"alias", "red", "machine.ai_policy.file.alias"},
		{"not_regular", "red", "machine.ai_policy.file.not_regular"},
		{"too_large", "red", "machine.ai_policy.file.too_large"},
		{"unsafe_permissions", "red", "machine.ai_policy.file.unsafe_permissions"},
		{"unreadable", "red", "machine.ai_policy.file.unreadable"},
		{"unknown", "grey", "ai_policy.delivered.unknown"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			row := aiReceiptFileRow(t, store.AIFileReport{PathState: tc.path, Content: "matches"})
			checkAIReceiptCell(t, row.Check, tc.tone, tc.label, "")
		})
	}
	for _, tc := range []struct{ content, tone, label string }{
		{"matches", "green", "machine.ai_policy.file.matches"},
		{"drifted", "amber", "machine.ai_policy.file.drifted"},
		{"format_only", "amber", "machine.ai_policy.file.format_only"},
		{"absent", "amber", "machine.ai_policy.file.absent"},
		{"parse_failed", "red", "machine.ai_policy.file.parse_failed"},
		{"not_checked", "grey", "machine.ai_policy.file.not_checked"},
		{"not_enforced", "grey", "machine.ai_policy.file.not_enforced"},
		{"unsupported_syntax", "grey", "machine.ai_policy.file.unsupported_syntax"},
		{"unsupported", "grey", "machine.ai_policy.file.unsupported"},
		{"unknown", "grey", "ai_policy.delivered.unknown"},
	} {
		for _, path := range []string{"regular", "absent"} {
			t.Run(path+"/"+tc.content, func(t *testing.T) {
				row := aiReceiptFileRow(t, store.AIFileReport{PathState: path, Content: tc.content})
				checkAIReceiptCell(t, row.Check, tc.tone, tc.label, "")
			})
		}
	}
}

func TestAIPolicyReceiptFileSecret(t *testing.T) {
	for _, tc := range []struct{ secret, tone, label string }{
		{"", "grey", "machine.ai_policy.file.not_reported"},
		{"none", "green", "machine.ai_policy.secret.none"},
		{"found", "red", "machine.ai_policy.secret.found"},
		{"not_checked", "grey", "machine.ai_policy.file.not_checked"},
		{"failed", "amber", "machine.ai_policy.secret.failed"},
		{"unknown", "grey", "ai_policy.delivered.unknown"},
	} {
		t.Run(tc.secret, func(t *testing.T) {
			row := aiReceiptFileRow(t, store.AIFileReport{Secret: tc.secret})
			checkAIReceiptCell(t, row.Secret, tc.tone, tc.label, "")
		})
	}
}

func TestAIPolicyReceiptFileCategories(t *testing.T) {
	file := store.AIFileReport{
		PathState: "regular", Content: "drifted", Secret: "found",
		Drift:            []string{"value_invalid", "mcp_added", "unknown", "order_changed", "key_missing", "mcp_removed", "telemetry_changed"},
		SecretCategories: []string{"jwt", "none", "private_key", "aws_key", "unknown", "bearer", "token_prefix"},
	}
	row := aiReceiptFileRow(t, file)
	checkAIReceiptText(t, row.Check.Detail, "machine.ai_policy.drift.value_invalid", "machine.ai_policy.drift.mcp_added",
		"machine.ai_policy.drift.order_changed", "machine.ai_policy.drift.key_missing", "machine.ai_policy.drift.mcp_removed",
		"machine.ai_policy.drift.telemetry_changed")
	checkAIReceiptText(t, row.Secret.Detail, "machine.ai_policy.secret.jwt", "machine.ai_policy.secret.private_key",
		"machine.ai_policy.secret.aws_key", "machine.ai_policy.secret.bearer", "machine.ai_policy.secret.token_prefix")
	file.Drift, file.SecretCategories = []string{"jwt"}, []string{"mcp_added"}
	row = aiReceiptFileRow(t, file)
	checkAIReceiptCell(t, row.Check, "amber", "machine.ai_policy.file.drifted", "")
	checkAIReceiptCell(t, row.Secret, "red", "machine.ai_policy.secret.found", "")
}

func TestAIPolicyReceiptFileNext(t *testing.T) {
	const claude = "claude-code/managed-settings"
	file := store.AIFileReport{FileID: claude, PathState: "symlink", Secret: "found"}
	for _, tc := range []struct {
		mode string
		want []string
	}{
		{"managed", []string{"judge.ai_file_symlink", "judge.ai_file_secret"}},
		{"monitor_only", []string{"judge.ai_file_secret"}},
		{"", []string{"judge.ai_file_secret"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			m := store.AIMachineReport{Files: []store.AIFileReport{file}}
			if tc.mode != "" {
				m.Latest = &store.AIPolicyIssue{Execution: tc.mode}
			}
			row := aiFileStatusRows(m)[0]
			if len(row.Next) != len(tc.want) {
				t.Fatalf("next steps = %v, want %v", row.Next, tc.want)
			}
			for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
				label := mustText(t, locale, "ai_role.file.claude_settings")
				for i, id := range tc.want {
					want := mustText(t, locale, id, label)
					got := mustTextOf(t, row.Next[i], locale)
					if got != want || !strings.Contains(got, label) || strings.Contains(got, claude) {
						t.Errorf("%s step %d = %q, want %q", locale, i, got, want)
					}
				}
			}
		})
	}
}

func TestAIPolicyReceiptPages(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 14, 15, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetArtifactsDir(t.TempDir())
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	t.Run("no_devices", func(t *testing.T) {
		devices := sectionOf(t, get(t, s, "/ai-policy"), `id="devices"`, "</table>")
		aiWebContains(t, devices, `<td colspan="7" class="empty">`+messages["ai_policy.devices.empty"].en+"</td>")
	})
	id := enroll(t, st, "receipt-host", now)
	t.Run("no_role", func(t *testing.T) {
		device := get(t, s, "/machines/"+id)
		aiWebContains(t, sectionOf(t, device, `id="ai-policy"`, "</table>"), messages["ai_policy.effect.no_role"].en)
		aiWebExcludes(t, device, `id="ai-policy-files"`, messages["machine.ai_policy.files.caption"].en)
	})
	assignAIWebFixture(t, s, "machine", id, "role:client:1")
	delivery := aiWebCheckin(t, st, id, now, true, nil)
	if delivery == nil {
		t.Fatal("missing policy delivery")
	}
	now = now.Add(time.Minute)
	aiWebCheckin(t, st, id, now, true, &model.AIPolicyReport{State: model.AIPolicyStateActive, Digest: delivery.Digest})
	report, err := st.AIPolicyReport(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Machines) != 1 || report.Machines[0].Latest == nil {
		t.Fatal("missing latest issue")
	}
	issue := report.Machines[0].Latest
	apply := &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: &model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "applied", Enabled: true,
		IssueRevision: issue.Revision, EnvelopeDigest: issue.Digest, CheckedAt: now.Format(time.RFC3339),
		Files: []model.AIHelperFile{
			{FileID: "clawctl/ai-role", Result: "adopted", Authority: "taken_over"},
			{FileID: "claude-code/managed-settings", Result: "applied", Authority: "created"},
		},
	}}
	check := &model.AIFileCheck{Schema: "ai-file-check/v1", RulesetVersion: "ai-file-rules/1",
		IssueRevision: issue.Revision, EnvelopeDigest: issue.Digest}
	for _, fileID := range model.AIFileIDs {
		check.Files = append(check.Files, model.AIFileCheckFile{
			FileID: fileID, PathState: "regular", CheckToken: "ct:0123456789abcdef01234567",
			Content: "matches", Secret: model.AIFileSecret{Status: "none"},
		})
	}
	check.Files[1].Content = "not_enforced"
	for _, scenario := range []string{"matching", "drifted"} {
		t.Run(scenario, func(t *testing.T) {
			drifted := scenario == "drifted"
			if drifted {
				check.Files[0].Content = "drifted"
				check.Files[0].Drift = &model.AIFileDrift{Categories: []string{"mcp_added", "order_changed"}, Count: 2}
				check.Files[0].Secret = model.AIFileSecret{Status: "found", Categories: []string{"private_key"}, Count: 1}
			}
			now = now.Add(time.Minute)
			batch := model.ObservationBatch{MeasuredAt: now.Add(-time.Second), AIPolicyApply: apply, AIFileCheck: check}
			if err := st.RecordObservation(id, batch, now); err != nil {
				t.Fatal(err)
			}
			for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
				t.Run(string(locale), func(t *testing.T) {
					checkAIReceiptPages(t, s, id, locale, now, drifted)
				})
			}
		})
	}
}

func checkAIReceiptPages(t *testing.T, s *Server, id string, locale navigationLocale, reported time.Time, drifted bool) {
	t.Helper()
	admin, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	type sections struct{ metric, devices, policy, files string }
	read := func(granted operatorauth.CapabilityNames) sections {
		t.Helper()
		board := renderWithCapabilitiesInLanguage(t, s, "/ai-policy", granted, string(locale))
		device := renderWithCapabilitiesInLanguage(t, s, "/machines/"+id, granted, string(locale))
		return sections{
			metric:  sectionOf(t, board, `<div class="metric-card">`, `<div class="metric-card">`),
			devices: sectionOf(t, board, `id="devices"`, "</table>"),
			policy:  sectionOf(t, device, `id="ai-policy"`, "</table>"),
			files:   sectionOf(t, device, `id="ai-policy-files"`, "</table>"),
		}
	}
	page := read(admin)
	if read(viewerNames(t)) != page {
		t.Error("viewer and admin see different AI policy evidence")
	}
	text := func(key string) string { return mustText(t, locale, key) }
	badge := func(tone, key string) string {
		return `<span class="st ` + tone + `"><span class="dot ` + tone + `" aria-hidden="true"></span>` + text(key) + "</span>"
	}
	checked, effect, count := badge("green", "ai_policy.checked.matches"), badge("green", "ai_policy.effect.in_effect"), "1"
	if drifted {
		checked = badge("amber", "ai_policy.checked.problem") + `<span class="sub">` + text("ai_policy.checked.problem.detail") + "</span>"
		effect, count = badge("amber", "ai_policy.effect.not_in_effect"), "0"
	}
	aiWebContains(t, page.metric, `class="metric-label">`+text("ai_policy.effect.in_effect")+"</div>",
		`class="metric-value">`+count+"</div>", `class="dot green" aria-hidden="true"></span>`+text("ai_policy.metric.in_effect.note"))
	headers := strings.Split(sectionOf(t, page.devices, "<thead>", "</thead>"), "</th>")
	cells := strings.Split(tableRowFor(t, page.devices, id+"#ai-policy"), "</td>")
	if len(headers) != 8 || len(cells) != 8 {
		t.Fatalf("devices table has %d headers and %d cells, want 7 each", len(headers)-1, len(cells)-1)
	}
	for i, key := range []string{"device", "role", "source", "delivered", "applied", "checked", "in_effect"} {
		aiWebContains(t, headers[i], "<th>"+text("ai_policy.devices."+key))
	}
	for i, receipt := range []struct{ key, value string }{
		{"delivered", badge("green", "ai_policy.delivered.delivered")},
		{"applied", badge("green", "ai_policy.applied.applied")},
		{"checked", checked},
		{"in_effect", effect},
	} {
		aiWebContains(t, cells[i+3], "<td>"+receipt.value)
		aiWebContains(t, page.policy, "<th>"+text("machine.ai_policy."+receipt.key)+"</th><td>"+receipt.value+"</td>")
	}
	helper := sectionOf(t, page.policy, "<th>"+text("machine.ai_policy.helper")+"</th>", "</tr>")
	aiWebContains(t, helper, badge("green", "machine.ai_policy.helper.installed"),
		mustText(t, locale, "machine.ai_policy.helper.version", "1.2.3"),
		text("machine.ai_policy.helper.reported")+" "+reported.Local().Format("2006-01-02 15:04"))

	aiWebContains(t, page.files, text("machine.ai_policy.files")+"</h3>", text("machine.ai_policy.files.caption"))
	for _, column := range []string{"file", "helper", "check", "secret", "next"} {
		aiWebContains(t, page.files, "<th>"+text("machine.ai_policy.files."+column)+"</th>")
	}
	rows := strings.Split(sectionOf(t, page.files, "<tbody>", "</tbody>"), "<tr>")[1:]
	if len(rows) != 3 {
		t.Fatalf("managed files has %d rows, want 3", len(rows))
	}
	for i, file := range []struct{ id, label, result, content string }{
		{"claude-code/managed-settings", "claude_settings", badge("green", "machine.ai_policy.file.applied"), badge("green", "machine.ai_policy.file.matches")},
		{"codex/requirements", "codex_requirements", badge("grey", "machine.ai_policy.file.not_written"), badge("grey", "machine.ai_policy.file.not_enforced")},
		{"clawctl/ai-role", "role_file", badge("green", "machine.ai_policy.file.adopted"), badge("green", "machine.ai_policy.file.matches")},
	} {
		label := text("ai_role.file." + file.label)
		secret, next := badge("green", "machine.ai_policy.secret.none"), ""
		if i == 0 && drifted {
			drift := text("machine.ai_policy.drift.mcp_added") + text("list.separator") + text("machine.ai_policy.drift.order_changed")
			file.content = badge("amber", "machine.ai_policy.file.drifted") + `<span class="sub">` + drift + "</span>"
			secret = badge("red", "machine.ai_policy.secret.found") + `<span class="sub">` + text("machine.ai_policy.secret.private_key") + "</span>"
			next = "<div>" + mustText(t, locale, "judge.ai_file_drifted", label) + "</div>" +
				"<div>" + mustText(t, locale, "judge.ai_file_secret", label) + "</div>"
		}
		aiWebContains(t, rows[i], `<td class="name">`+label+`<span class="sub mono">`+file.id+"</span></td>")
		columns := strings.Split(rows[i], "</td>")
		if len(columns) != 6 {
			t.Fatalf("%s has %d cells, want 5", file.id, len(columns)-1)
		}
		for j, value := range []string{file.result, file.content, secret, next} {
			if got := strings.TrimSpace(columns[j+1]); got != "<td>"+value {
				t.Errorf("%s column %d = %q, want <td>%s", file.id, j+2, got, value)
			}
		}
	}
}
