package web

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// These are complete sentences, including each optional part the judge wrote.
// Keep them independent of the reader's templates so a lost spelling fails here.
func TestStoredJudgeSentencesInBothLanguages(t *testing.T) {
	p := phrase.P
	minutes, hours := 3*time.Minute, 90*time.Minute
	for _, tt := range []struct {
		stored string
		want   []phrase.Part
	}{
		{"還沒收到這台的 OpenClaw 觀測", []phrase.Part{p("openclaw_unobserved")}},
		{"這台沒有裝 OpenClaw", []phrase.Part{p("openclaw_absent")}},
		{"OpenClaw 的 process 偵測是關的：restricted", []phrase.Part{p("openclaw_scan_off", "restricted")}},
		{"OpenClaw 的 process 偵測沒有回報這一輪的結果：把這台的 agent 升到跟 Hub 同版", []phrase.Part{p("openclaw_scan_unknown")}},
		{"節點剛回報，但 OpenClaw process 不存在", []phrase.Part{p("openclaw_stopped")}},
		{"OpenClaw 的狀態資料庫讀不到內容：a：b —— c（d）、e", []phrase.Part{p("openclaw_database", "a：b —— c（d）、e")}},
		{"裝了 OpenClaw，但找不到任何任務執行紀錄 —— 它從來沒跑完過任何東西", []phrase.Part{p("openclaw_no_tasks")}},
		{"已經 1.5 小時沒有任何任務跑完（process 還在）", []phrase.Part{p("openclaw_stalled", hours)}},
		{"最近一次跑完的時間比現在晚 3 分鐘", []phrase.Part{p("task_ahead", minutes)}},
		{"最近一次跑完是 3 分鐘前", []phrase.Part{p("task_ago", minutes)}},
		{"sample 的產出物 out 尚無量測", []phrase.Part{p("artifact_unmeasured", "sample", "out")}},
		{"sample 的產出物 out 看不到：a：b", []phrase.Part{p("artifact_unreadable", "sample", "out", "a：b")}},
		{"sample 應該產出 out，而那個檔案不存在 —— a —— b", []phrase.Part{p("artifact_missing", "sample", "out", "a —— b")}},
		{"sample 的產出物 out 存在，但拿不到它的時間", []phrase.Part{p("artifact_no_time", "sample", "out")}},
		{"sample 的產出物 out 已經 1.5 小時沒更新（期望 3 分鐘 內）—— a（b）", []phrase.Part{p("artifact_stale", "sample", "out", hours, minutes, "a（b）")}},
		{"sample 的產出物 out 的更新時間比現在晚 3 分鐘", []phrase.Part{p("artifact_ahead", "sample", "out", minutes)}},
		{"sample 的產出物 out 在 3 分鐘前更新", []phrase.Part{p("artifact_fresh", "sample", "out", minutes)}},
		{"sample 的事件流 out 讀不到：denied", []phrase.Part{p("events_unreadable", "sample", "out", "denied")}},
		{"sample 在過去 3 分鐘內回報了 a ×3、b ×2 —— c —— d", []phrase.Part{p("events_reported", "sample", minutes, "a ×3、b ×2", "c —— d")}},
		{"sample 在過去 3 分鐘內沒有回報 a、b", []phrase.Part{p("events_quiet", "sample", minutes, "a、b")}},
		{"sample 的未宣告事件：a ×3、b ×2，另外還有 1 種沒列出來", []phrase.Part{p("events_undeclared", "sample", "a ×3、b ×2"), p("events_undeclared_more", 1)}},
		{"sample 的事件流有 3 行無法解析", []phrase.Part{p("events_malformed", "sample", 3)}},
		{"sample event stream has 1 line that cannot be parsed", []phrase.Part{p("events_malformed_one", "sample")}},
		{"sample event stream has 1 lines that cannot be parsed", []phrase.Part{p("events_malformed", "sample", 1)}},
		{"多台機器使用同一個身分", []phrase.Part{p("history_identity_shared")}},
		{"身分衝突：同一個 machine_id 被一台以上的機器使用，兩列都保留", []phrase.Part{p("history_identity_conflict")}},
		{"在名冊上但從來沒有成功 check-in 過", []phrase.Part{p("never_checked_in")}},
		{"從未報到；已納入管理分母", []phrase.Part{p("never_reported")}},
		{"Unreachable for 3m (last check-in 15:04); linger is off, so logging out stops the agent", []phrase.Part{p("unreachable", minutes, "15:04"), p("unreachable_linger")}},
		{"失聯 3 分鐘（最後一次回報 15:04）；linger 未啟用，登出會停止 agent", []phrase.Part{p("unreachable", minutes, "15:04"), p("unreachable_linger")}},
		{"No check-in since 15:04 UTC; marked unreachable at 15:07 UTC", []phrase.Part{p("unreachable_at", "15:04 UTC", "15:07 UTC")}},
		{"No check-in since 15:04 UTC; marked unreachable at 15:07 UTC; linger is off, so logging out stops the agent", []phrase.Part{p("unreachable_at", "15:04 UTC", "15:07 UTC"), p("unreachable_linger")}},
		{"No check-in since 15:04 UTC; unreachable since 15:07 UTC", []phrase.Part{p("unreachable_since", "15:04 UTC", "15:07 UTC")}},
		{"未啟用 linger：使用者登出時 systemd --user unit 會被停掉", []phrase.Part{p("linger_off")}},
		{"Agent 一小時內重啟 3 次；systemd restart count=0", []phrase.Part{p("agent_restarts_manual", 3)}},
		{"The agent restarted 6 times in an hour; restart cause unknown", []phrase.Part{p("agent_restarts_unknown", 6)}},
		{"The agent restarted 6 times in an hour; crash-loop", []phrase.Part{p("agent_crash_loop", 6)}},
		{"The agent restarted 6 times in an hour; crash-loop (systemd restarted it once)", []phrase.Part{p("agent_crash_loop", 6), p("agent_systemd_once")}},
		{"The agent restarted 6 times in an hour; crash-loop (systemd restarted it 1 times)", []phrase.Part{p("agent_crash_loop", 6), p("agent_systemd_restarts", 1)}},
		{"Agent 一小時內重啟 3 次；crash-loop（systemd 已經替它重新拉起來 1 次）", []phrase.Part{p("agent_crash_loop", 3), p("agent_systemd_restarts", 1)}},
		{"Agent 一小時內重啟 3 次；crash-loop（systemd 已經替它重新拉起來 2 次）", []phrase.Part{p("agent_crash_loop", 3), p("agent_systemd_restarts", 2)}},
		{"這台機器一小時內重開機 3 次", []phrase.Part{p("machine_reboots", 3)}},
		{"Agent 在線，但狀態資料已經 3 分鐘沒更新", []phrase.Part{p("observation_stale", minutes)}},
		{"已報到，但還沒有送過完整觀測", []phrase.Part{p("observation_missing")}},
		{"Only 1.0 GB of disk left (99% used) — writes can start failing at any time", []phrase.Part{p("disk_low", "1.0 GB", 99)}},
		{"Disk 97% used, only 3.0 GB left", []phrase.Part{p("disk_critical", 97, "3.0 GB")}},
		{"Disk 91% used", []phrase.Part{p("disk_warning", 91)}},
		{"磁碟只剩 1.0 GB（99% 已用）—— 寫入隨時會開始失敗", []phrase.Part{p("disk_low", "1.0 GB", 99)}},
		{"磁碟 97% 已用，只剩 3.0 GB", []phrase.Part{p("disk_critical", 97, "3.0 GB")}},
		{"磁碟 91% 已用", []phrase.Part{p("disk_warning", 91)}},
		{"Only 94.9 MiB of disk free — writes can start failing at any time", []phrase.Part{p("disk_free_low", "94.9 MiB")}},
		{"Only 1% of disk free (1.0 GiB)", []phrase.Part{p("disk_free_critical", 1, "1.0 GiB")}},
		{"Only 9% of disk free", []phrase.Part{p("disk_free_warning", 9)}},
		{"sample sign-in expired 3m ago. This kind of ticket lives 1.5h and renews on use; it counts as stuck only if it has not renewed in another 5m (watched for 4d, it renewed itself once)",
			[]phrase.Part{p("credential_grace", "sample", minutes, hours, 5*time.Minute), p("credential_grace_once", 96*time.Hour)}},
		{"sample sign-in expired 3m ago. This kind of ticket lives 1.5h and renews on use; it counts as stuck only if it has not renewed in another 5m (watched for 4d, it renewed itself 1 times)",
			[]phrase.Part{p("credential_grace", "sample", minutes, hours, 5*time.Minute), p("credential_grace_watched", 96*time.Hour, 1)}},
		{"sample sign-in expired; this kind of ticket lives 1.5h and renews on use (it had renewed itself once)",
			[]phrase.Part{p("history_credential_grace", "sample", hours), p("history_credential_grace_once")}},
		{"sample sign-in expired; this kind of ticket lives 1.5h and renews on use (it had renewed itself 1 times)",
			[]phrase.Part{p("history_credential_grace", "sample", hours), p("history_credential_grace_watched", 1)}},
		{"sample sign-in has expired, in the 4d before it renewed itself once and has now stopped — in that time the same provider's sign-in on alpha renewed itself once, and 1 more device is renewing too; the sample provider still renews, but this device's session stopped renewing",
			[]phrase.Part{p("credential_expired", "sample"), p("credential_stopped_once", 96*time.Hour), p("credential_peer_once", "alpha"), p("credential_peer_other"), p("credential_peer_tail", "sample")}},
		{"sample sign-in has expired, in the 4d before it renewed itself 1 times and has now stopped — in that time the same provider's sign-in on alpha renewed itself 1 times, and 1 more devices are renewing too; the sample provider still renews, but this device's session stopped renewing",
			[]phrase.Part{p("credential_expired", "sample"), p("credential_renewals_stopped", 96*time.Hour, 1), p("credential_peer", "alpha", 1), p("credential_peer_others", 1), p("credential_peer_tail", "sample")}},
		{"sample sign-in has expired. It renewed itself once before stopping — sign in again",
			[]phrase.Part{p("credential_expired", "sample"), p("history_credential_stopped_once"), p("credential_sign_in_again")}},
		{"sample sign-in has expired. It renewed itself 1 times before stopping — sign in again",
			[]phrase.Part{p("credential_expired", "sample"), p("history_credential_renewals_stopped", 1), p("credential_sign_in_again")}},
		{"sample 的登入的過期時間比現在晚 3 分鐘", []phrase.Part{p("credential_expiry_ahead", "sample", minutes)}},
		{"sample 的登入 3 分鐘前過期。這種票壽命 1.5 小時、用到才續，再 5 分鐘沒續回來才算卡住（看了 4 天，它自己續了 2 次）",
			[]phrase.Part{p("credential_grace", "sample", minutes, hours, 5*time.Minute), p("credential_grace_watched", 96*time.Hour, 2)}},
		{"sample 的登入已過期，之前 4 天內它自己續過 2 次，現在停了 —— 要重新登入",
			[]phrase.Part{p("credential_expired", "sample"), p("credential_renewals_stopped", 96*time.Hour, 2), p("credential_sign_in_again")}},
		{"sample 的登入在 3 分鐘前就過期了，看了 4 天沒續過一次 —— 同一家的登入這段時間在 sample-host-1 上自己續了 2 次（最近 3 分鐘前），另外 1 台也在續；sample provider 仍更新，這台的 session 已停止續期",
			[]phrase.Part{p("credential_expired_ago", "sample", minutes), p("credential_never_renewed", 96*time.Hour), p("credential_peer", "sample-host-1", 2), p("credential_peer_recent", minutes), p("credential_peer_others", 1), p("credential_peer_tail", "sample")}},
		{"sample 的登入已過期 —— 同一家的登入這段時間在 sample-host-1 上自己續了 2 次（更新時間比現在晚 3 分鐘）；sample provider 仍更新，這台的 session 已停止續期",
			[]phrase.Part{p("credential_expired", "sample"), p("credential_peer", "sample-host-1", 2), p("credential_peer_ahead", minutes), p("credential_peer_tail", "sample")}},
		{"sample 的登入即將過期", []phrase.Part{p("credential_expires_soon", "sample")}},
		{"sample 的登入 3 分鐘後過期", []phrase.Part{p("credential_expires_in", "sample", minutes)}},
		{"sample 最近一次真實請求失敗", []phrase.Part{p("credential_failed", "sample")}},
		{"sample credential invalid: note", []phrase.Part{p("credential_invalid", "sample", "note")}},
		{"sample saved sign-in invalid: note", []phrase.Part{p("credential_saved_signin_invalid", "sample", "note")}},
		{"sample credential unparseable: note", []phrase.Part{p("credential_unparseable", "sample", "note")}},
		// This old default also matches the current book's free-text note.
		{"sample credential unparseable: 讀不到過期時間", []phrase.Part{p("credential_unparseable", "sample", "讀不到過期時間")}},
		{"sample 的登入狀態未知：note", []phrase.Part{p("credential_unknown", "sample", "note")}},
		{"sample 的登入狀態未知：讀不到過期時間", []phrase.Part{p("credential_no_expiry", "sample")}},
		{"sample 的登入沒有回報狀態：把這台的 agent 升到跟 Hub 同版", []phrase.Part{p("credential_unreported", "sample")}},
		{"sample 的登入回報不認得的狀態 \"other\"：把這台的 agent 升到跟 Hub 同版", []phrase.Part{p("credential_unrecognized", "sample", "other")}},
		{"這台的時鐘跟 Hub 差 3 分鐘 —— 它自己回報的時間不可信（存活判斷不受影響）", []phrase.Part{p("clock_skew", minutes)}},
		{"Recent OOM kills: review machine memory evidence", []phrase.Part{p("oom_kills")}},
		{"14 秒前回報；最近一次跑完的時間比現在晚 3 分鐘", []phrase.Part{p("online", 14*time.Second), p("online_task_ahead", minutes)}},
		{"14 秒前回報；最近一次跑完是 3 分鐘前", []phrase.Part{p("online", 14*time.Second), p("online_task_ago", minutes)}},
	} {
		t.Run(string(tt.want[0].Code), func(t *testing.T) {
			got, ok := state.ParseSentence(tt.stored)
			if !ok || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("read %#v, want %#v", got, tt.want)
			}
			for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
				var want strings.Builder
				for _, part := range tt.want {
					args := append([]any(nil), part.Args...)
					for i, arg := range args {
						if d, ok := arg.(time.Duration); ok {
							args[i] = durationText(d)
						}
					}
					want.WriteString(mustText(t, locale, "judge."+string(part.Code), args...))
				}
				text := judgeText{tt.stored, localized("attention.judge")}
				if got := mustTextOf(t, text, locale); got != want.String() {
					t.Errorf("got %q, want %q", got, want.String())
				}
			}
		})
	}
}
