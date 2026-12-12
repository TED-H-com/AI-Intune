package web

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// A BAT reason reads in English on English pages and in Chinese on
// Traditional Chinese pages: the Hub's English sentence on one, the specific
// catalog reason on the other. A reason stored in Chinese still shows as
// written on Chinese pages.
func TestConnectWhyReadsInThePageLanguage(t *testing.T) {
	running := func(port int, addresses ...string) operator.MachineConnectBATObservation {
		value := &operator.MachineConnectBAT{Running: true, Port: port}
		for _, a := range addresses {
			value.ListenAddrs.Items = append(value.ListenAddrs.Items, operator.EvidenceText{Text: a})
		}
		return operator.MachineConnectBATObservation{Observed: true, Decoded: true, Value: value}
	}
	loopback := model.ConnectWhyNotListening(0)
	if _, why := model.ConnectURL(model.BAT{Running: true, Port: 8443, Bind: "localhost", ListenAddrs: []string{"127.0.0.1"}}, ""); why != "" {
		loopback = why
	}
	for _, tt := range []struct {
		name   string
		result operator.MachineConnectResult
		en, zh string
	}{
		{"no tailscale address",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: model.ConnectWhyNoTailscale}, BAT: running(8443, "0.0.0.0")},
			"this device's Tailscale address is unknown", "不知道這台的 Tailscale 位址"},
		{"nothing listening",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: model.ConnectWhyNotListening(8443)}, BAT: running(8443)},
			"nothing is listening on port 8443 in the kernel socket table", "核心的 socket 表上沒有東西在聽 8443"},
		{"loopback only",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: loopback}, BAT: running(8443, "127.0.0.1")},
			loopback, "bat-server 只綁在 loopback 位址，從別台機器連不進來；要先改成對外綁定或者走 SSH port forward"},
		{"reason stored in Chinese",
			operator.MachineConnectResult{Why: operator.EvidenceText{Text: "不知道這台的 Tailscale 位址"}, BAT: running(8443, "0.0.0.0")},
			"This device has no address to connect to.", "不知道這台的 Tailscale 位址"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text := connectWhyText(tt.result)
			if got, err := text.render(navigationLocaleEnglish); err != nil || got != tt.en {
				t.Errorf("English = %q, %v; want %q", got, err, tt.en)
			}
			if got, err := text.render(navigationLocaleTraditionalChinese); err != nil || got != tt.zh {
				t.Errorf("Traditional Chinese = %q, %v; want %q", got, err, tt.zh)
			}
		})
	}
}

// Every sentence part the judge writes has catalog text, and its English is
// the judge's own template, so an English page reads what the API says.
func TestJudgeSentencesHaveCatalogText(t *testing.T) {
	book := state.Sentences()
	for _, code := range book.Codes() {
		id, ok := judgeSentenceIDs[code]
		if !ok {
			t.Errorf("judge sentence %q has no catalog id", code)
			continue
		}
		if m, ok := messages[id]; !ok || m.en != book.Template(code) {
			t.Errorf("catalog %q English = %q, want the judge's template %q", id, m.en, book.Template(code))
		}
	}
	if len(judgeSentenceIDs) != len(book.Codes()) {
		t.Errorf("judgeSentenceIDs has %d ids for %d judge sentences", len(judgeSentenceIDs), len(book.Codes()))
	}
}

// A judge reason reads in the page's language, durations included.
func TestJudgeReasonReadsInThePageLanguage(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	no := false
	for _, tt := range []struct {
		name   string
		facts  state.Facts
		en, zh string
	}{
		{"silent failure", state.Facts{
			Now: now, EverCheckedIn: true, LastCheckinReceived: now.Add(-5 * time.Second),
			HasObservation: true, LastObservation: now.Add(-time.Minute),
			OpenClawObserved: true, OpenClawPresent: true, OpenClawRunning: true, HasTaskSignal: true,
			LastTaskEnded: now.Add(-21 * time.Hour),
		}, "No task has finished for 21.0 hours (the process is still running)", "已經 21.0 小時沒有任何任務跑完（process 還在）"},
		{"unreachable without linger", state.Facts{
			Now: now, EverCheckedIn: true, LastCheckinReceived: now.Add(-3 * 24 * time.Hour), LingerEnabled: &no,
		}, "Unreachable for 3 days (last check-in 12:00); linger is off, so logging out stops the agent",
			"失聯 3 天（最後一次回報 12:00）；linger 未啟用，登出會停止 agent"},
		{"online", state.Facts{
			Now: now, EverCheckedIn: true, LastCheckinReceived: now.Add(-45 * time.Second),
			HasObservation: true, LastObservation: now.Add(-time.Minute),
		}, "Checked in 45 sec ago", "45 秒前回報"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			j := state.Derive(tt.facts)
			text := judgementReasonText(j.State, j.Reason, tt.facts.LastCheckinReceived, j.Findings)
			if got, err := text.render(navigationLocaleEnglish); err != nil || got != tt.en {
				t.Errorf("English = %q, %v; want %q", got, err, tt.en)
			}
			if got, err := text.render(navigationLocaleTraditionalChinese); err != nil || got != tt.zh {
				t.Errorf("Traditional Chinese = %q, %v; want %q", got, err, tt.zh)
			}
		})
	}
}

// The judge wrote Chinese before it wrote English, and the Hub keeps those
// sentences in state history and canary silent failures. Chinese pages still
// show them as written and English pages show the summary the wording names.
func TestAJudgeSentenceStoredInChineseStillReads(t *testing.T) {
	const stored = "節點剛回報，但 OpenClaw process 不存在"
	if got := shortJudgeReason(stored, "attention.judge"); got != "attention.openclaw_stopped" {
		t.Errorf("shortJudgeReason(stored Chinese) = %q, want attention.openclaw_stopped", got)
	}
	span := operator.MachineStateSpan{State: state.Degraded, Reason: operator.EvidenceText{Text: stored}}
	text := stateSpanReasonText(span)
	if got, err := text.render(navigationLocaleTraditionalChinese); err != nil || got != stored {
		t.Errorf("Traditional Chinese = %q, %v; want the stored sentence", got, err)
	}
	want, _ := navigationLocaleEnglish.text("attention.openclaw_stopped")
	if got, err := text.render(navigationLocaleEnglish); err != nil || got != want {
		t.Errorf("English = %q, %v; want %q", got, err, want)
	}
	if got := silentFailureReasonID("失聯"); got != "deployment.canary_silent.unreachable" {
		t.Errorf("silentFailureReasonID(stored unreachable) = %q", got)
	}
}
