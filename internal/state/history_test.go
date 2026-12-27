package state

import (
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
)

func TestHistoryDurationCoverage(t *testing.T) {
	for code, template := range sentenceTemplates {
		rule := durationRules[code]
		part := phrase.P(code)
		// History also omits the two clock times that have no date.
		changes := code == sayUnreachableAt || code == sayUnreachableSince
		durations := 0
		for i := 0; i < len(template); i++ {
			if template[i] != '%' {
				continue
			}
			i++
			switch template[i] {
			case 's', 'q':
				part.Args = append(part.Args, "sample")
			case 'd':
				part.Args = append(part.Args, 2)
			case 'v':
				durations++
				index := len(part.Args)
				switch rule.args[index] {
				case elapsed, countdown:
					changes = true
				case window, offset:
				default:
					t.Errorf("%s argument %d has no duration class", code, index)
				}
				part.Args = append(part.Args, time.Duration(index+1)*time.Hour)
			}
		}
		if len(rule.args) != durations {
			t.Errorf("%s classifies %d of %d durations", code, len(rule.args), durations)
		}
		before := []phrase.Part{part}
		after := HistoryParts(before)
		if changed := !reflect.DeepEqual(before, after); changed != changes {
			t.Errorf("%s: history change required = %v, got %#v", code, changes, after)
		}
		if !reflect.DeepEqual(after, HistoryParts(after)) {
			t.Errorf("history form of %s changes again", code)
		}
	}
	for code := range durationRules {
		if _, ok := sentenceTemplates[code]; !ok {
			t.Errorf("unexpected duration rule for %s", code)
		}
	}
}

func TestHistoryReasons(t *testing.T) {
	for _, tt := range []struct{ live, want string }{
		{"Checked in 14s ago; the last task finished 3m ago", "Checking in on schedule"},
		{"Checked in 14s ago; the last finished task is dated 3m ahead of now", "Checking in on schedule; the last finished task is dated 3m ahead of now"},
		{"Unreachable for 3m (last check-in 15:04); linger is off, so logging out stops the agent", "Check-ins stopped; linger is off, so logging out stops the agent"},
		{"失聯 3 分鐘（最後一次回報 15:04）", "Check-ins stopped"},
		{"The agent restarted 6 times in an hour; restart cause unknown", "The agent restarted 6 times in an hour; restart cause unknown"},
		{"The agent restarted 6 times in an hour; crash-loop (systemd restarted it once)", "The agent restarted 6 times in an hour; crash-loop (systemd restarted it once)"},
		{"No check-in since 15:04 UTC; marked unreachable at 15:07 UTC; linger is off, so logging out stops the agent", "Check-ins stopped; linger is off, so logging out stops the agent"},
		{"No check-in since 15:04 UTC; unreachable since 15:07 UTC; linger is off, so logging out stops the agent", "Check-ins stopped; linger is off, so logging out stops the agent"},
		{"The agent is online, but its state data has not been updated for 12m", "The agent stayed online, but its state data stopped updating"},
		{"No task has finished for 6.0h (the process is still running)", "Tasks stopped finishing while the process kept running"},
		{"The last task finished 15m ago", "A task finished"},
		{"sample artifact out was updated 3m ago", "sample artifact out was updated"},
		{"sample artifact out has not been updated for 3d (expected within 1.5h) — sample note", "sample artifact out stopped being updated (expected within 1.5h) — sample note"},
		{"sample sign-in expired 3m ago. This kind of ticket lives 8.0h and renews on use; it counts as stuck only if it has not renewed in another 4m (watched for 3d, it renewed itself 2 times)",
			"sample sign-in expired; this kind of ticket lives 8.0h and renews on use (it had renewed itself 2 times)"},
		{"sample sign-in expired 4d ago, in the 5d before it renewed itself 3 times and has now stopped — sign in again",
			"sample sign-in has expired. It renewed itself 3 times before stopping — sign in again"},
		{"sample sign-in expired 4d ago, no renewal in 5d of watching — in that time the same provider's sign-in on sample-host-1 renewed itself 2 times (latest 2m ago), and 3 more devices are renewing too; the sample provider still renews, but this device's session stopped renewing",
			"sample sign-in has expired, no renewal while watched — in that time the same provider's sign-in on sample-host-1 renewed itself 2 times, and 3 more devices are renewing too; the sample provider still renews, but this device's session stopped renewing"},
		{"sample sign-in expires in 15m", "sample sign-in expires soon"},
		{"sample, over the last 4.0h, reported a、b — note", "sample, over the last 4.0h, reported a、b — note"},
		{"This device's clock differs from the Hub by 7m — the times it reports cannot be trusted (liveness is not affected)", "This device's clock differs from the Hub by 7m — the times it reports cannot be trusted (liveness is not affected)"},
		{"sample 的產出物 out 已經 3 天沒更新（期望 1.5 小時 內）—— a：b —— c（d）、e", "sample artifact out stopped being updated (expected within 1.5h) — a：b —— c（d）、e"},
	} {
		t.Run(tt.live, func(t *testing.T) {
			before, ok := ParseSentence(tt.live)
			if !ok {
				t.Fatal("unreadable input")
			}
			after := HistoryParts(before)
			if fresh, _ := ParseSentence(tt.live); !reflect.DeepEqual(before, fresh) {
				t.Error("history mapping modified its input")
			}
			if got := HistoryReason(tt.live); got != tt.want || say(after...) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if parsed, ok := Sentences().Parse(tt.want); !ok || !reflect.DeepEqual(parsed, after) || HistoryReason(tt.want) != tt.want {
				t.Error("history does not read back unchanged")
			}
		})
	}
}

func TestStoredJudgeSentenceRequiresExactSpelling(t *testing.T) {
	for _, text := range []string{
		"節點剛回報，但 OpenClaw process 不存再",
		"失聯 3 分鐘（最後一次回報 15:04)",
		"03 分鐘前回報",
		"60 秒前回報",
		"磁碟 091% 已用",
		"sample 的登入回報不認得的狀態 \"\\x61\"：把這台的 agent 升到跟 Hub 同版",
	} {
		if _, ok := ParseSentence(text); ok || HistoryReason(text) != text {
			t.Errorf("accepted a near miss %q", text)
		}
	}
}

func TestStoredJudgeDurationBounds(t *testing.T) {
	for _, tt := range []struct{ stored, want string }{
		{"0 秒", "0s"}, {"59 秒", "59s"}, {"1 分鐘", "1m"}, {"59 分鐘", "59m"},
		{"1.0 小時", "1.0h"}, {"47.9 小時", "47.9h"}, {"48.0 小時", "48.0h"}, {"2 天", "2d"},
	} {
		text := "最近一次跑完的時間比現在晚 " + tt.stored
		got, ok := ParseSentence(text)
		if !ok || say(got...) != "The last finished task is dated "+tt.want+" ahead of now" {
			t.Errorf("could not round-trip %q", text)
		}
	}
}
