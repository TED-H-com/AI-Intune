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
			loopback, "bat-server 只綁在本機回送位址，從別台機器連不進來；要先改成對外綁定或者走 SSH 連接埠轉送"},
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
		if m, ok := messages[id]; !ok || m.en != book.Template(code) || m.zhHant == "" {
			t.Errorf("catalog %q = %+v, want Traditional Chinese and English %q", id, m, book.Template(code))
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
	disk := func(free int64) state.Facts {
		return state.Facts{
			Now: now, EverCheckedIn: true, LastCheckinReceived: now,
			HasObservation: true, LastObservation: now,
			DiskFreeBytes: free, DiskTotalBytes: 100 << 30,
		}
	}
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
		}, "No task has finished for 21.0 hours (the process is still running)", "已經 21.0 小時沒有任何任務跑完（處理程序還在）"},
		{"unreachable without linger", state.Facts{
			Now: now, EverCheckedIn: true, LastCheckinReceived: now.Add(-3 * 24 * time.Hour), LingerEnabled: &no,
		}, "No check-in since 12:00 UTC; marked unreachable at 12:03 UTC; linger is off, so logging out stops the agent",
			"自 12:00 UTC 起沒有報到；12:03 UTC 判定失聯；linger 未啟用，登出會停止 Agent"},
		{"disk low", disk(99_500_000), "Only 94.9 MiB of disk free — writes can start failing at any time", "磁碟只剩 94.9 MiB 可用——寫入隨時可能失敗"},
		{"disk critical", disk(1 << 30), "Only 1% of disk free (1.0 GiB)", "磁碟只剩 1% 可用（1.0 GiB）"},
		{"disk warning", disk(10 << 30), "Only 10% of disk free", "磁碟只剩 10% 可用"},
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

// Both languages use the full catalog sentence for a recognized reason.
func TestAJudgeSentenceStoredInChineseStillReads(t *testing.T) {
	const stored = "節點剛回報，但 OpenClaw process 不存在"
	if got := shortJudgeReason(stored, "attention.judge"); got != "attention.openclaw_stopped" {
		t.Errorf("shortJudgeReason(stored Chinese) = %q, want attention.openclaw_stopped", got)
	}
	span := operator.MachineStateSpan{State: state.Degraded, Reason: operator.EvidenceText{Text: stored}}
	text := stateSpanReasonText(span)
	if got, err := text.render(navigationLocaleTraditionalChinese); err != nil || got != "節點剛回報，但 OpenClaw 處理程序不存在" {
		t.Errorf("Traditional Chinese = %q, %v; want the catalog sentence", got, err)
	}
	want, _ := navigationLocaleEnglish.text("judge.openclaw_stopped")
	if got, err := text.render(navigationLocaleEnglish); err != nil || got != want {
		t.Errorf("English = %q, %v; want %q", got, err, want)
	}
}

func TestHistoryReasonKeepsEvidenceAndAttention(t *testing.T) {
	for _, tt := range []struct{ stored, en, zh, summary string }{
		{"sample 的產出物 out 已經 3 天沒更新（期望 1.5 小時 內）—— a：b —— c（d）、e",
			"sample artifact out stopped being updated (expected within 1.5 hours) — a：b —— c（d）、e",
			"sample 的產出物 out 停止更新（期望 1.5 小時 內更新）—— a：b —— c（d）、e", "attention.artifact_stale"},
		{"Agent 在線，但狀態資料已經 3 分鐘沒更新",
			"The agent stayed online, but its state data stopped updating", "Agent 仍在線，但狀態資料停止更新", "attention.observation_stale"},
		{"已經 1.5 小時沒有任何任務跑完（process 還在）",
			"Tasks stopped finishing while the process kept running", "不再有任務跑完（處理程序還在）", "attention.openclaw_stalled"},
		{"sample 的登入已過期，之前 4 天內它自己續過 2 次，現在停了 —— 要重新登入",
			"sample sign-in has expired. It renewed itself 2 times before stopping — sign in again",
			"sample 的登入已過期，自行續期 2 次後停止 —— 要重新登入", "attention.judge"},
		{"節點剛回報，但 OpenClaw process 不存再",
			"Review the status reason", "節點剛回報，但 OpenClaw process 不存再", "attention.judge"},
	} {
		t.Run(tt.stored, func(t *testing.T) {
			span := operator.MachineStateSpan{State: state.Degraded, Reason: operator.EvidenceText{Text: tt.stored}}
			text := stateSpanReasonText(span)
			if got := mustTextOf(t, text, navigationLocaleEnglish); got != tt.en {
				t.Errorf("English = %q, want %q", got, tt.en)
			}
			if got := mustTextOf(t, text, navigationLocaleTraditionalChinese); got != tt.zh {
				t.Errorf("Traditional Chinese = %q, want %q", got, tt.zh)
			}
			for _, reason := range []string{tt.stored, state.HistoryReason(tt.stored)} {
				if got := shortJudgeReason(reason, "attention.judge"); got != tt.summary {
					t.Errorf("summary = %q, want %q", got, tt.summary)
				}
			}
		})
	}
}
