package state

import (
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
)

// The judge before 23d31e80 used these spellings and the same argument
// order. Keep its punctuation and spaces for exact reads of stored evidence.
var legacyTemplates = map[phrase.Code]string{
	sayOpenClawUnobserved:  "還沒收到這台的 OpenClaw 觀測",
	sayOpenClawAbsent:      "這台沒有裝 OpenClaw",
	sayOpenClawScanOff:     "OpenClaw 的 process 偵測是關的：%s",
	sayOpenClawScanUnknown: "OpenClaw 的 process 偵測沒有回報這一輪的結果：把這台的 agent 升到跟 Hub 同版",
	sayOpenClawStopped:     "節點剛回報，但 OpenClaw process 不存在",
	sayOpenClawDatabase:    "OpenClaw 的狀態資料庫讀不到內容：%s",
	sayOpenClawNoTasks:     "裝了 OpenClaw，但找不到任何任務執行紀錄 —— 它從來沒跑完過任何東西",
	sayOpenClawStalled:     "已經 %v沒有任何任務跑完（process 還在）",
	sayTaskAhead:           "最近一次跑完的時間比現在晚 %v",
	sayTaskAgo:             "最近一次跑完是 %v前",

	sayArtifactUnmeasured: "%s 的產出物 %s 尚無量測",
	sayArtifactUnreadable: "%s 的產出物 %s 看不到：%s",
	sayArtifactMissing:    "%s 應該產出 %s，而那個檔案不存在 —— %s",
	sayArtifactNoTime:     "%s 的產出物 %s 存在，但拿不到它的時間",
	sayArtifactStale:      "%s 的產出物 %s 已經 %v沒更新（期望 %v 內）—— %s",
	sayArtifactAhead:      "%s 的產出物 %s 的更新時間比現在晚 %v",
	sayArtifactFresh:      "%s 的產出物 %s 在 %v前更新",

	sayEventsUnreadable:     "%s 的事件流 %s 讀不到：%s",
	sayEventsReported:       "%s 在過去 %v內回報了 %s —— %s",
	sayEventsQuiet:          "%s 在過去 %v內沒有回報 %s",
	sayEventsUndeclared:     "%s 的未宣告事件：%s",
	sayEventsUndeclaredMore: "，另外還有 %d 種沒列出來",
	sayEventsMalformed:      "%s 的事件流有 %d 行無法解析",

	historyIdentityShared:   "多台機器使用同一個身分",
	historyIdentityConflict: "身分衝突：同一個 machine_id 被一台以上的機器使用，兩列都保留",

	sayNeverCheckedIn:    "在名冊上但從來沒有成功 check-in 過",
	sayNeverReported:     "從未報到；已納入管理分母",
	sayUnreachable:       "失聯 %v（最後一次回報 %s）",
	sayUnreachableLinger: "；linger 未啟用，登出會停止 agent",
	sayLingerOff:         "未啟用 linger：使用者登出時 systemd --user unit 會被停掉",

	sayAgentRestartsManual: "Agent 一小時內重啟 %d 次；systemd restart count=0",
	sayAgentCrashLoop:      "Agent 一小時內重啟 %d 次；crash-loop",
	sayAgentSystemdRestart: "（systemd 已經替它重新拉起來 %d 次）",
	sayMachineReboots:      "這台機器一小時內重開機 %d 次",
	sayObservationStale:    "Agent 在線，但狀態資料已經 %v沒更新",
	sayObservationMissing:  "已報到，但還沒有送過完整觀測",
	sayDiskLow:             "磁碟只剩 %s（%d%% 已用）—— 寫入隨時會開始失敗",
	sayDiskCritical:        "磁碟 %d%% 已用，只剩 %s",
	sayDiskWarning:         "磁碟 %d%% 已用",

	sayCredentialExpiryAhead:         "%s 的登入的過期時間比現在晚 %v",
	sayCredentialGrace:               "%s 的登入 %v前過期。這種票壽命 %v、用到才續，再 %v沒續回來才算卡住",
	sayCredentialGraceWatched:        "（看了 %v，它自己續了 %d 次）",
	sayCredentialExpired:             "%s 的登入已過期",
	sayCredentialExpiredAgo:          "%s 的登入在 %v前就過期了",
	sayCredentialStopped:             "，之前 %v內它自己續過 %d 次，現在停了",
	sayCredentialNeverRenewed:        "，看了 %v沒續過一次",
	sayCredentialPeer:                " —— 同一家的登入這段時間在 %s 上自己續了 %d 次",
	sayCredentialPeerAhead:           "（更新時間比現在晚 %v）",
	sayCredentialPeerRecent:          "（最近 %v前）",
	sayCredentialPeerOthers:          "，另外 %d 台也在續",
	sayCredentialPeerTail:            "；%s provider 仍更新，這台的 session 已停止續期",
	sayCredentialSignInAgain:         " —— 要重新登入",
	sayCredentialExpiresSoon:         "%s 的登入即將過期",
	sayCredentialExpiresIn:           "%s 的登入 %v後過期",
	sayCredentialFailed:              "%s 最近一次真實請求失敗",
	sayCredentialInvalid:             "%s credential invalid: %s",
	sayCredentialUnparseable:         "%s credential unparseable: %s",
	sayCredentialUnparseableNoExpiry: "%s credential unparseable: 讀不到過期時間",
	sayCredentialUnknown:             "%s 的登入狀態未知：%s",
	sayCredentialNoExpiry:            "%s 的登入狀態未知：讀不到過期時間",
	sayCredentialUnreported:          "%s 的登入沒有回報狀態：把這台的 agent 升到跟 Hub 同版",
	sayCredentialUnrecognized:        "%s 的登入回報不認得的狀態 %q：把這台的 agent 升到跟 Hub 同版",
	sayClockSkew:                     "這台的時鐘跟 Hub 差 %v —— 它自己回報的時間不可信（存活判斷不受影響）",
	sayOOMKills:                      "Recent OOM kills: review machine memory evidence",
	sayOnline:                        "%v前回報",
	sayOnlineTaskAhead:               "；最近一次跑完的時間比現在晚 %v",
	sayOnlineTaskAgo:                 "；最近一次跑完是 %v前",
}

var legacySentences = phrase.NewBook(legacyTemplates, judgeShapes(false), phrase.Durations{
	Format:  legacyHumanDur,
	Pattern: legacyDurationPattern,
	Parse:   parseLegacyHumanDur,
})

const legacyDurationPattern = `[0-9]+ 秒|[0-9]+ 分鐘|[0-9]+\.[0-9] 小時|[0-9]+ 天`

// The two formats share the thresholds and precision of HumanDur.
var legacyUnits = map[string]string{"秒": "s", "分鐘": "m", "小時": "h", "天": "d"}

func legacyHumanDur(d time.Duration) string {
	text := HumanDur(d)
	for unit, suffix := range legacyUnits {
		if number, ok := strings.CutSuffix(text, suffix); ok {
			return number + " " + unit
		}
	}
	panic("unknown judge duration unit")
}

func parseLegacyHumanDur(text string) (time.Duration, bool) {
	number, unit, _ := strings.Cut(text, " ")
	return parseHumanDur(number + legacyUnits[unit])
}
