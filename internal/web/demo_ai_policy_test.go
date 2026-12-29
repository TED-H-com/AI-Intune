package web

import (
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const demoAIRole = "build-agents"

func (f *demoFleet) seedAIPolicy() {
	aiWebSigner(f.t, f.st)
	role := aipolicy.Role{
		Schema: aipolicy.RoleSchema, Role: demoAIRole,
		Duties: []string{"Run build checks and summarize test failures."},
		Tools:  []string{"claude", "codex"},
		Guidance: aipolicy.Guidance{
			Allowed:          []string{"Read build logs"},
			ApprovalRequired: []string{"Publish build artifacts"},
		},
		Requirements: aipolicy.Requirements{
			MCP:   aipolicy.MCP{Allow: &[]aipolicy.MCPEntry{{ID: "docs", URL: "https://example.com/build-docs"}}},
			Usage: aipolicy.Usage{ClaudeCodeMetrics: true},
		},
	}
	review := f.post("jordan", "/ai-policy/role-preview", url.Values{"draft": {aiRoleDraftText(role)}})
	f.expectRedirect(f.submit("jordan", review, "/ai-policy/roles", url.Values{"confirm_role": {role.Role}}))
	channel := f.device(demoFeaturedDevice).channel
	review = f.post("jordan", "/ai-policy/assignment-preview", aiWebTarget("channel", channel, "role:"+role.Role+":1"))
	f.expectRedirect(f.submit("jordan", review, "/ai-policy/assignments", url.Values{"confirm_scope_id": {channel}}))

	review = f.post("alex", usageAlertsBack+"/preview", url.Values{
		"day_zone": {"UTC"}, "daily_budget_tokens": {"50000"}, "rate_15m_tokens": {"12000"},
		"stall_runs": {"3"}, "stall_failures": {"3"}, "stall_hours": {"6"},
		"reason": {"Track token use during builds"},
	})
	f.expectRedirect(f.submit("alex", review, usageAlertsBack+"/apply", url.Values{"confirm": {"USAGE ALERTS"}}))

	for _, d := range demoDevices {
		if d.channel == channel {
			f.checkin(d, time.Now().UTC())
			f.seedClaudeUsage(d)
		}
	}
}

// Accept the signed issue before echoing its digest on the next heartbeat.
func (f *demoFleet) acceptAIPolicy(d demoDevice, delivery *model.AIPolicyDelivery, at time.Time) {
	key, err := aipolicy.ParsePublicKey(delivery.PublicKey)
	if err != nil {
		f.t.Fatal(err)
	}
	policy, err := aipolicy.OpenBundle(delivery.Bundle, key)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := aipolicy.CheckBundle(&policy, f.machines[d.name], aipolicy.Watermark{}, at); err != nil {
		f.t.Fatal(err)
	}
	if policy.Digest != delivery.Digest || policy.Role == nil || !policy.Role.Requirements.Usage.ClaudeCodeMetrics {
		f.t.Fatalf("%s: expected the signed build role with usage collection", d.name)
	}
	f.policies[d.name] = &policy
}

func (f *demoFleet) observeAI(d demoDevice, b *model.ObservationBatch) {
	b.UsageReceiver = model.UsageReceiverOff
	policy := f.policies[d.name]
	if policy == nil {
		return
	}
	b.UsageReceiver = model.UsageReceiverListening
	if d.name == "build-runner-03" {
		b.AIPolicyApply = &model.AIPolicyApply{Helper: model.AIHelperNotInstalled}
		return
	}
	issue := policy.Envelope
	b.AIPolicyApply = &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: &model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "0.1.0", State: "applied", Enabled: true,
		KeyID: issue.KeyID, MachineID: issue.MachineID, CheckedAt: aipolicy.FormatTime(b.MeasuredAt),
		IssueRevision: issue.IssueRevision, EnvelopeDigest: policy.Digest,
		Files: []model.AIHelperFile{
			{FileID: string(aipolicy.FileClaudeSettings), Result: "applied", Authority: "created"},
			{FileID: string(aipolicy.FileRole), Result: "applied", Authority: "created"},
		},
	}}
	b.AIFileCheck = &model.AIFileCheck{
		Schema: "ai-file-check/v1", RulesetVersion: "ai-file-rules/1",
		IssueRevision: issue.IssueRevision, EnvelopeDigest: policy.Digest,
	}
	for i, id := range model.AIFileIDs {
		b.AIFileCheck.Files = append(b.AIFileCheck.Files, model.AIFileCheckFile{
			FileID: id, PathState: "regular", CheckToken: fmt.Sprintf("ct:%024x", i+1),
			Content: "matches", Secret: model.AIFileSecret{Status: "none"},
		})
	}
}

// Three closed minute windows per session keep the rate measurable even
// across midnight. Only the featured runner crosses the rate threshold.
func (f *demoFleet) seedClaudeUsage(d demoDevice) {
	cached := map[string]int64{demoFeaturedDevice: 4200, "build-runner-02": 2100, "build-runner-03": 950}
	for day := 3; day >= 0; day-- {
		at := f.now.AddDate(0, 0, -day).Truncate(time.Minute)
		batch := model.UsageBatch{Schema: model.UsageBatchSchema, Source: model.UsageSourceClaudeCode, BatchSeq: at.UnixMilli()}
		for minute := 5; minute >= 3; minute-- {
			batch.Records = append(batch.Records, model.UsageWindow{
				WindowStart: at.Add(-time.Duration(minute) * time.Minute).Format(time.RFC3339),
				Model:       "claude-sonnet-4", SessionRef: fmt.Sprintf("hmac:%032x", batch.BatchSeq),
				InputUncached: 620 + int64(day*75), CacheRead: cached[d.name], CacheWrite: 240, Output: int64(90 * minute),
			})
		}
		if _, replay, err := f.st.RecordUsageBatch(f.machines[d.name], batch, at); err != nil || replay {
			f.t.Fatalf("%s usage %s: replay=%t, err=%v", d.name, at, replay, err)
		}
	}
}

func TestDemoAIPolicyAndUsage(t *testing.T) {
	f := newDemoFleet(t)
	pages := f.pages()
	for _, want := range []demoPage{
		{"ai-policy", "/ai-policy", true}, {"ai-role", "/ai-policy/roles/" + demoAIRole, false},
		{"usage", "/reports/usage", true}, {"usage-alerts", "/tenant/usage-alerts", false},
	} {
		if !slices.Contains(pages, want) {
			t.Errorf("missing demo page %+v", want)
		}
	}
	id := f.machines[demoFeaturedDevice]
	for _, lang := range demoLanguages {
		text := func(key string) string { return catalogText(t, lang.tag, key) }
		board := f.page("/ai-policy", lang.tag)
		aiWebContains(t, board, `href="`+aiRolePath(demoAIRole)+`"`, `id="signing"`, "aip1-")
		aiWebContains(t, tableRowFor(t, board, f.machines["build-runner-03"]+"#ai-policy"),
			text("ai_policy.applied.helper_not_installed"))
		device := f.page("/machines/"+id, lang.tag)
		aiWebContains(t, sectionOf(t, device, `id="ai-policy"`, "</table>"), demoAIRole,
			text("ai_policy.delivered.delivered"), text("ai_policy.applied.applied"), text("ai_policy.checked.matches"),
			text("ai_policy.effect.in_effect"), text("machine.ai_policy.helper.installed"))
		aiWebContains(t, sectionOf(t, device, `id="ai-usage"`, "</table>"), text("machine.usage.receiver.listening"),
			text("usage.light.high"))
		usage := f.page("/reports/usage", lang.tag)
		// Four Claude Code sessions per runner, one per day.
		for name, tokens := range map[string]int{demoFeaturedDevice: 66390, "build-runner-02": 41190, "build-runner-03": 27390} {
			rate := "usage.light.below"
			if name == demoFeaturedDevice {
				rate = "usage.light.high"
			}
			row := tableRowFor(t, usage, f.machines[name]+"#ai-usage")
			aiWebContains(t, row, fmt.Sprintf("<td>%d</td><td>4</td>", tokens), text(rate))
		}
	}
}
