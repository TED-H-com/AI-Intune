package web

import "fmt"

// message is one interface string in every supported locale. Arguments use
// fmt verbs, and both locales take the same verbs in the same order.
type message struct {
	en, zhHant string
}

// localizedText is a catalog message and its arguments: text that Go chooses
// and a template renders in the page's language.
type localizedText struct {
	ID   string
	Args []any
}

func localized(id string, args ...any) localizedText {
	return localizedText{ID: id, Args: args}
}

// displayText is text that Go chose and that renders in the page's locale.
type displayText interface {
	render(navigationLocale) (string, error)
}

func (t localizedText) render(locale navigationLocale) (string, error) {
	return locale.text(t.ID, t.Args...)
}

// text returns message id in locale, formatted with args. An argument that is
// display text renders in the same locale first. The zero locale reads
// English.
func (locale navigationLocale) text(id string, args ...any) (string, error) {
	m, ok := messages[id]
	if !ok {
		return "", fmt.Errorf("no interface message %q", id)
	}
	value := m.en
	if locale == navigationLocaleTraditionalChinese {
		value = m.zhHant
	}
	if len(args) == 0 {
		return value, nil
	}
	rendered, err := locale.renderArgs(args)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(value, rendered...), nil
}

func (locale navigationLocale) renderArgs(args []any) ([]any, error) {
	rendered := make([]any, len(args))
	for i, arg := range args {
		text, ok := arg.(displayText)
		if !ok {
			rendered[i] = arg
			continue
		}
		value, err := text.render(locale)
		if err != nil {
			return nil, err
		}
		rendered[i] = value
	}
	return rendered, nil
}

// messages is the catalog templates read through navigationLocaleView.T.
// Keys are stable IDs grouped by page; TestMessageCatalog keeps every key
// complete in both locales and referenced.
var messages = map[string]message{
	// Shell: base.html.
	"shell.skip_to_content":             {"Skip to main content", "跳到主要內容"},
	"shell.brand_home":                  {"AI-Intune admin center home", "AI-Intune 管理中心首頁"},
	"shell.document_title":              {"%s · AI-Intune", "%s · AI-Intune"},
	"shell.brand":                       {"AI-Intune admin center", "AI-Intune 系統管理中心"},
	"shell.boundary.local_mfa_disabled": {"Local account · MFA enforcement disabled", "本機帳號 · 未強制 MFA"},
	"shell.boundary.local_mfa_verified": {"Local account · MFA verified", "本機帳號 · MFA 已驗證"},
	"shell.boundary.tailscale_verified": {"Tailscale verified", "Tailscale 已驗證"},
	"shell.boundary.unverified":         {"Operator not verified", "操作人員未驗證"},
	"shell.operator_attribution":        {"Source device %s; Tailscale user %s", "來源裝置 %s；Tailscale 使用者 %s"},
	"shell.language_switch":             {"Switch the admin center to Traditional Chinese", "將管理中心切換為英文"},
	"shell.nav.primary":                 {"Primary navigation", "主要導覽"},
	"shell.nav.admin_center":            {"Admin center", "管理中心"},
	"shell.nav.dashboard":               {"Dashboard", "儀表板"},
	"shell.nav.devices":                 {"Devices", "裝置"},
	"shell.nav.apps":                    {"Apps", "應用程式"},
	"shell.nav.endpoint_security":       {"Endpoint security", "端點安全性"},
	"shell.nav.agents":                  {"Agents", "代理程式"},
	"shell.nav.attention":               {"Attention / Loops", "待處理事項"},
	"shell.nav.channels":                {"Channels", "通知管道"},
	"shell.nav.secrets":                 {"Secrets", "密鑰管理"},
	"shell.nav.readiness":               {"Readiness", "整備檢查"},
	"shell.nav.signins":                 {"Sign-ins", "登入狀態"},
	"shell.nav.reports":                 {"Reports", "報告"},
	"shell.nav.tenant":                  {"Tenant administration", "租用戶管理"},
	"shell.nav.support":                 {"Troubleshooting + support", "疑難排解 + 支援"},
	"shell.nav.account_security":        {"Account security", "帳號安全性"},
	"shell.nav.sign_out":                {"Sign out", "登出"},
	"shell.disk_banner":                 {"Disk alerts · critical: %d · warnings: %d", "磁碟警示：%d 個重大 · %d 個警告"},
	"shell.disk_banner.review":          {"Review disk alerts", "檢視磁碟警示"},
	"shell.mfa_disabled_warning": {
		"WARNING: MFA enforcement disabled by CLAWCTL_REQUIRE_MFA=0; local admin accounts can sign in with a password only",
		"警告：CLAWCTL_REQUIRE_MFA=0 已停用 MFA 強制；本機管理員帳號只需密碼即可登入",
	},
	"shell.breadcrumb":        {"Breadcrumb", "麵包屑"},
	"shell.breadcrumb.home":   {"AI-Intune admin center", "AI-Intune 管理中心"},
	"shell.build.version":     {"Hub %s", "Hub %s"},
	"shell.build.commit":      {"commit", "提交"},
	"shell.build.information": {"Build information", "建置資訊"},

	// Device enrollment: enrollment.html.
	"enrollment.heading":                   {"Device enrollment", "裝置註冊"},
	"enrollment.summary":                   {"Create enrollment tickets, download agent packages, and bring new devices under management.", "建立註冊票證、下載代理程式安裝套件，並將新裝置加入管理。"},
	"enrollment.page_actions":              {"Page actions", "頁面動作"},
	"enrollment.waiting_to_join":           {"Waiting to join", "等待加入"},
	"enrollment.all_devices":               {"View all devices", "查看所有裝置"},
	"enrollment.bundles.heading":           {"Agent installation packages", "代理程式安裝套件"},
	"enrollment.bundles.platform":          {"Platform", "平台"},
	"enrollment.bundles.architecture":      {"Architecture", "架構"},
	"enrollment.bundles.version":           {"Version", "版本"},
	"enrollment.bundles.size":              {"Size", "大小"},
	"enrollment.bundles.sha256":            {"SHA-256", "SHA-256"},
	"enrollment.bundles.download":          {"Download", "下載"},
	"enrollment.bundles.download_platform": {"Download %s/%s", "下載 %s/%s"},
	"enrollment.limit.heading":             {"Enrollment limit", "註冊上限"},
	"enrollment.limit.unset": {
		"No enrollment limit is set. Registered devices: %d (retired, not counted: %d).",
		"沒有設註冊上限；名冊上 %d 台（已退役 %d 台不算）。",
	},
	"enrollment.limit.at_limit": {
		"Device limit: %d. Registered devices: %d (retired, not counted: %d). New tickets cannot be issued.",
		"上限 %d 台，名冊上已有 %d 台（已退役 %d 台不算）——現在開不了新的票。",
	},
	"enrollment.limit.headroom": {
		"Device limit: %d. Registered devices: %d (retired, not counted: %d). Devices that can still be enrolled: %d.",
		"上限 %d 台，名冊上 %d 台（已退役 %d 台不算），還可以再納管 %d 台。",
	},
	"enrollment.limit.next_step":                {"To enroll another device, retire an unused device or raise the limit.", "要再納管就先退役不用的機器，或把上限調高。"},
	"enrollment.limit.reached":                  {"Enrollment limit reached", "已達註冊上限"},
	"enrollment.limit.max_machines":             {"Maximum devices", "最多納管幾台"},
	"enrollment.limit.max_machines_placeholder": {"Leave blank to keep the current limit", "留空代表不改"},
	"enrollment.limit.reason_placeholder":       {"Why change the limit", "為什麼改上限"},
	"enrollment.limit.preview":                  {"Preview limit impact", "預覽上限影響"},
	"enrollment.limit.clear_reason":             {"Reason for removing the limit", "取消上限的理由"},
	"enrollment.limit.clear_reason_placeholder": {"Why stop limiting the device count", "為什麼不再限制台數"},
	"enrollment.limit.clear_preview":            {"Preview removing the limit", "預覽取消上限"},
	"enrollment.reason":                         {"Reason", "理由"},
	"enrollment.ticket.heading":                 {"Create an enrollment ticket", "建立註冊票證"},
	"enrollment.ticket.validity":                {"An enrollment ticket is valid for 2 hours and works once.", "註冊票證效期 2 小時，只能使用一次。"},
	"enrollment.mode":                           {"Management mode", "管理方式"},
	"enrollment.mode.managed":                   {"Managed: runs approved jobs", "受管理：允許執行核准的作業"},
	"enrollment.mode.monitor_only":              {"Monitor only", "只監控"},
	"enrollment.ticket.name":                    {"Device name", "機器名稱"},
	"enrollment.ticket.name_placeholder":        {"Name of the device to manage", "要納管的機器叫什麼"},
	"enrollment.ticket.reason":                  {"Reason (optional)", "理由（選填）"},
	"enrollment.ticket.reason_placeholder":      {"Why manage this device", "為什麼要納管"},
	"enrollment.ticket.preview":                 {"Preview enrollment ticket impact", "預覽註冊票證影響"},
	"enrollment.tailnet.heading":                {"On the tailnet, not yet managed", "Tailnet 上尚未納管"},
	"enrollment.tailnet.unavailable":            {"Tailnet list unavailable", "無法取得 Tailnet 清單"},
	"enrollment.tailnet.unenrolled":             {"Devices on the tailnet that are not in the registry: %d", "Tailscale 上看得到 %d 台不在名冊裡的機器："},
	"enrollment.tailnet.name":                   {"Tailnet name", "Tailnet 名稱"},
	"enrollment.tailnet.address":                {"Address", "位址"},
	"enrollment.tailnet.os":                     {"OS", "作業系統"},
	"enrollment.tailnet.now":                    {"Now", "現在"},
	"enrollment.tailnet.last_seen":              {"Last seen", "最後看到"},
	"enrollment.tailnet.online":                 {"Online", "在線"},
	"enrollment.tailnet.offline":                {"Offline", "離線"},
	"enrollment.tailnet.registry_name":          {"Registry name (currently %s)", "名冊名稱（目前 %s）"},
	"enrollment.tailnet.preview":                {"Preview the ticket for %s", "預覽 %s 的開票影響"},
	"enrollment.tailnet.all_enrolled":           {"Every device Tailscale shows is in the registry.", "Tailscale 上看得到的機器，名冊裡都有。"},
	"enrollment.tailnet.ignored":                {"Ignored: %d.", "已忽略 %d 台。"},
	"enrollment.tailnet.retired_online":         {"Retired but still online on the tailnet", "已退役但 Tailnet 仍在線"},
	"enrollment.tailnet.sources_disagree":       {"The sources disagree", "兩份資料互相矛盾"},
	"enrollment.tailnet.retired_online_detail":  {"The registry says these devices are retired; Tailscale still sees them:", "名冊說已退役，Tailscale 仍看得到："},
	"enrollment.tailnet.device":                 {"Device", "機器"},
	"enrollment.tailnet.retired_at":             {"Retired at", "退役時間"},
	"enrollment.tailnet.restore_hint":           {"Select a device to preview restoring management.", "點選機器可預覽恢復管理。"},
	"enrollment.back":                           {"Back to device enrollment", "回機器註冊"},
	"enrollment.unavailable":                    {"Enrollment unavailable", "無法註冊"},
	"enrollment.unavailable.loopback": {
		"Agents cannot enroll at CLAWCTL_PUBLIC_URL=%s. Set CLAWCTL_PUBLIC_URL=%s and CLAWCTL_LISTEN=%s, then restart the Hub.",
		"代理程式無法透過 CLAWCTL_PUBLIC_URL=%s 註冊。請設定 CLAWCTL_PUBLIC_URL=%s 與 CLAWCTL_LISTEN=%s，再重新啟動 Hub。",
	},
	"enrollment.unavailable.https": {
		"Agents cannot enroll at CLAWCTL_PUBLIC_URL=%s. Set CLAWCTL_PUBLIC_URL to the Hub's https:// DNS name, such as https://hub.example.com, then restart the Hub.",
		"代理程式無法透過 CLAWCTL_PUBLIC_URL=%s 註冊。請把 CLAWCTL_PUBLIC_URL 設成 Hub 的 https:// DNS 名稱（例如 https://hub.example.com），再重新啟動 Hub。",
	},

	// Enrollment ticket review: enrollment_preview.html.
	"enrollment.preview.heading":         {"Confirm the enrollment ticket for %s", "確認 %s 的註冊票證"},
	"enrollment.preview.before_creation": {"Preview before creation", "建立前預覽"},
	"enrollment.preview.monitor_only": {
		"Monitor only. Receives heartbeats and observations; blocks jobs, scripts, sign-ins, and terminals.",
		"只監控。僅接收心跳與觀測，阻止工作單、腳本、登入與終端。",
	},
	"enrollment.preview.registry_name":     {"Registry name", "名冊名稱"},
	"enrollment.preview.validity":          {"Valid for", "有效時間"},
	"enrollment.preview.expiry":            {"%d hours (expires around %s if you confirm now)", "%d 小時（現在確認的話約在 %s 過期）"},
	"enrollment.preview.no_reason":         {"Not provided", "沒有填"},
	"enrollment.preview.joins_registry":    {"After you confirm, %s joins the registry and counts toward the device total immediately.", "確認後，%s 會立刻寫進名冊並算進分母。"},
	"enrollment.preview.initial_state":     {"Its initial state is Never reported.", "初始狀態為「從未報到」。"},
	"enrollment.preview.cannot_create":     {"This ticket cannot create a registry entry.", "不可建立名冊成員。"},
	"enrollment.preview.token_once":        {"The plaintext token is shown only once after creation.", "明文權杖建立後只顯示一次。"},
	"enrollment.preview.revocation_impact": {"Revoking invalidates the ticket; the registry, the device total, and credentials stay unchanged. To remove the device from the total, retire it.", "撤銷影響：票證失效；名冊、分母與憑證不變。移出分母：退役機器。"},
	"enrollment.preview.confirm":           {"Confirm and create a one-time enrollment ticket", "確認並建立一次性註冊票證"},
	"enrollment.preview.cancel":            {"Cancel and return to device enrollment", "取消，回機器註冊"},

	// Enrollment limit review: enrollment_limit_review.html.
	"enrollment.limit_review.heading":   {"Confirm enrollment limit", "確認註冊上限"},
	"enrollment.limit_review.unchanged": {"No enrollment limit is set now, so submitting changes nothing.", "現在就沒有註冊上限，這次送出不會改變任何事。"},
	"enrollment.limit_review.clear": {
		"Remove the device limit (currently %d). New tickets are no longer limited by device count.",
		"取消上限（現在是 %d 台）；之後開票不再受台數限制。",
	},
	"enrollment.limit_review.over": {
		"Set the device limit to %d. Registered devices: %d. No device is retired, but new tickets cannot be issued until the registry count drops below %d.",
		"上限設成 %d 台，名冊上已有 %d 台——不會退役任何一台，但在退役到 %d 台以下之前開不了新的票。",
	},
	"enrollment.limit_review.headroom": {
		"Set the device limit to %d. Registered devices: %d. Devices that can still be enrolled: %d.",
		"上限設成 %d 台，名冊上 %d 台，之後還可以再納管 %d 台。",
	},
	"enrollment.limit_review.below_registry":        {"This limit is below the current registry count.", "這個上限比名冊上現在的台數小。"},
	"enrollment.limit_review.below_registry_detail": {"It retires no device. New enrollment tickets cannot be issued until the registry count drops below %d.", "它不會退役任何一台機器；在退役到 %d 台以下之前，開不了新的註冊票證。"},
	"enrollment.limit_review.current":               {"Current limit", "現在的上限"},
	"enrollment.limit_review.no_limit":              {"No limit", "沒有上限"},
	"enrollment.limit_review.revision":              {"Changes so far: %d", "改過 %d 次"},
	"enrollment.limit_review.new":                   {"New limit", "改成"},
	"enrollment.limit_review.takes_effect":          {"Takes effect when applied", "套用後生效"},
	"enrollment.limit_review.registry":              {"In the registry", "名冊上"},
	"enrollment.limit_review.retired":               {"Retired, not counted: %d", "已退役 %d 台，不算"},
	"enrollment.limit_review.reason":                {"Reason: ", "理由："},
	"enrollment.limit_review.apply_set":             {"Set the device limit to %d", "把上限設成 %d 台"},
	"enrollment.limit_review.apply_clear":           {"Remove the enrollment limit", "取消註冊上限"},
	"enrollment.limit_review.cancel":                {"Cancel", "取消"},

	// Enrollment ticket: token.html.
	"token.heading":          {"%s enrollment ticket", "%s 的註冊票證"},
	"token.shown_once":       {"This string is shown only once.", "這串字只顯示一次。"},
	"token.download_heading": {"Download the agent package for %s:", "下載 %s 的代理程式安裝套件："},
	"token.keyed_secret": {
		"This file contains a one-time enrollment secret valid until %s. Treat it like a password. It stops working once used or revoked.",
		"這個檔案含有一次性註冊密鑰，有效至 %s。把它當成密碼保管；使用或撤銷後即失效。",
	},
	"token.keyed_download":   {"Download keyed installer (linux/%s)", "下載含金鑰的安裝程式（linux/%s）"},
	"token.generic_packages": {"Generic bootstrap packages:", "通用安裝套件："},
	"token.transfer": {
		"Transfer the package to %s, extract it, and run the installer. Keyed Linux packages include the Hub URL and enrollment token.",
		"把安裝套件傳到 %s，解壓縮後執行安裝程式。含金鑰的 Linux 套件已內含 Hub URL 與註冊權杖。",
	},
	"token.generic_alternative": {"Alternative for a generic package (save the token in a file with mode 0600):", "通用套件的替代方式（把權杖存成權限 0600 的檔案）："},
	"token.linux_installer":     {"The Linux installer configures linger, enrollment, the service, and verifies check-in with the Hub.", "Linux 安裝程式會設定 linger、註冊與服務，並確認已向 Hub 報到。"},
	"token.https_installer":     {"HTTPS connects directly to the Hub. Tailscale is skipped automatically.", "HTTPS 直接連線到 Hub，自動略過 Tailscale。"},
	"token.loopback_installer":  {"Only the Hub's own machine can reach %s. Run the installer there. Tailscale is skipped automatically.", "只有 Hub 所在的機器能連到 %s，請在那台機器上執行安裝程式。自動略過 Tailscale。"},
	"token.tailscale_installer": {
		"For an http://100.x Hub, Linux installs and connects Tailscale. For unattended setup, use --tailscale-auth-key-file FILE (mode 0600).",
		"Hub 是 http://100.x 時，Linux 會安裝並連上 Tailscale。無人值守安裝用 --tailscale-auth-key-file FILE（權限 0600）。",
	},
	"token.unattended": {
		"For unattended generic installation, use --token-file FILE (mode 0600). To move an already enrolled Linux machine, add --reenroll.",
		"通用套件無人值守安裝用 --token-file FILE（權限 0600）。要搬移已註冊的 Linux 機器，加上 --reenroll。",
	},
	"token.replay":                  {"The original ticket was created; its token cannot be shown again.", "原票證已建立；權杖無法再次顯示。"},
	"token.replay_recovery":         {"Revoke the original ticket, retire the registry entry, then enroll again.", "撤銷原票、退役名冊列，再重新註冊。"},
	"token.joined_registry":         {"%s joined the registry.", "%s 已加入名冊。"},
	"token.machine_id":              {"Device ID:", "裝置 ID："},
	"token.state_before_checkin":    {"Until it checks in, its state is Never reported.", "報到前狀態為「從未報到」。"},
	"token.retire":                  {"Retire this device", "退役這台機器"},
	"token.expiry":                  {"This ticket expires in %d hours (%s) and works once.", "這張票 %d 小時後（%s）過期，只能用一次。"},
	"token.revoke_reason.reissue":   {"Revoke the original ticket before reissuing", "補發註冊票證前撤銷原票"},
	"token.revoke_reason.immediate": {"Revoke immediately after issuing", "開票後立刻撤銷"},
	"token.revoke_preview.original": {"Preview revoking the original pending enrollment ticket", "預覽撤銷原本待兌換的註冊票證"},
	"token.revoke_preview.this":     {"Preview revoking this pending enrollment ticket", "預覽撤銷這張待兌換的註冊票證"},
	"token.revoke_scope":            {"Revoking affects only the pending ticket; the registry and agent credentials stay unchanged.", "撤銷只影響待兌換的票證；名冊與代理程式憑證不變。"},

	// Shared list joining.
	"list.separator": {", ", "、"},

	// Action results: action.html.
	"action.retained":                     {"This result is saved. Submitting the same confirmation again does not repeat the action.", "此結果已留存；重新送出相同確認不會再次執行動作。"},
	"action.unchanged":                    {"Nothing changed.", "狀態未變更。"},
	"action.back.diagnostics":             {"Back to diagnostics", "回診斷"},
	"action.back.device":                  {"Back to the device", "回那台機器"},
	"action.back.deployment":              {"Back to the deployment", "回該部署"},
	"action.back.overview":                {"Back to the overview", "回總覽"},
	"action.back.maintenance":             {"Back to maintenance", "回維護"},
	"action.back.previous":                {"Back to the previous page", "回上一個控制面頁面"},
	"action.enroll_preview.failed":        {"Enrollment ticket preview not created", "沒有建立註冊票證預覽"},
	"action.enroll.failed":                {"Enrollment ticket not created", "沒有建立註冊票證"},
	"action.enroll.not_shown":             {"Enrollment ticket not shown", "沒有顯示註冊票證"},
	"action.enroll.not_shown.detail":      {"The Hub could not show this ticket. Check the audit log before you create another.", "Hub 無法顯示這張票證。再建立之前，請先到稽核記錄確認結果。"},
	"action.revoke_preview.failed":        {"Revocation preview not created", "沒有建立待兌換註冊票證的撤銷預覽"},
	"action.revoke.failed":                {"Pending enrollment ticket not revoked", "沒有撤銷待兌換的註冊票證"},
	"action.revoke.done":                  {"Pending enrollment ticket revoked", "已撤銷待兌換的註冊票證"},
	"action.revoke.replayed":              {"Pending enrollment ticket already revoked", "這張待兌換的註冊票證先前已撤銷"},
	"action.revoke.reason":                {"Reason: %s", "理由：%s"},
	"action.revoke.no_reason":             {"Reason: not provided", "理由：未填"},
	"action.revoke.revoked_at":            {"Revoked at %s.", "撤銷時間 %s。"},
	"action.revoke.unexpired":             {"The ticket had not expired when it was revoked.", "票撤銷時未過期。"},
	"action.revoke.expired":               {"The ticket had already expired when it was revoked.", "票撤銷時已過期。"},
	"action.revoke.impact":                {"The registry entry stays, the device total is unchanged, and active agent credentials are not affected.", "名冊列保留；管理分母變化 0；已啟用的代理程式憑證未受影響。"},
	"action.limit_preview.failed":         {"Enrollment limit preview not created", "未建立上限預覽"},
	"action.limit.failed":                 {"Enrollment limit not changed", "未更改上限"},
	"action.limit.updated":                {"Enrollment limit updated", "註冊上限已更新"},
	"action.limit.replayed":               {"This change was already applied. The limit was not changed again.", "這個變更先前已套用；上限沒有再改一次。"},
	"action.limit.form_invalid":           {"The limit in this confirmation is not valid. Preview the change again.", "上限不合法；請重新預覽。"},
	"action.refusal.busy":                 {"The Hub is busy. Try again in a moment.", "Hub 忙碌中，請稍後再試。"},
	"action.refusal.internal":             {"The Hub could not complete this request. Try again.", "Hub 無法完成這個要求，請再試一次。"},
	"action.refusal.display_name":         {"Enter a device name without spaces at the start or end.", "請輸入開頭和結尾都沒有空白的機器名稱。"},
	"action.refusal.preview_stale":        {"The settings changed after your preview. Preview again.", "預覽之後設定已變更，請重新預覽。"},
	"action.refusal.incomplete":           {"This confirmation is incomplete. Preview again.", "這個確認不完整，請重新預覽。"},
	"action.refusal.idempotency_conflict": {"This confirmation was already used for a different request. Preview again.", "這個確認已用於另一個要求，請重新預覽。"},
	"action.refusal.reason":               {"Enter a reason of up to 500 characters, without line breaks or secrets.", "請填寫 500 字以內、不含換行或密鑰的理由。"},
	"action.refusal.limit_reached":        {"The enrollment limit is reached. To enroll another device, retire an unused device or raise the limit.", "名冊已達註冊上限。要再納管就先退役不用的機器，或把上限調高。"},
	"action.refusal.limit_invalid":        {"Enter a whole number from 0 to %d.", "上限必須是 0 到 %d 之間的整數。"},
	"action.refusal.limit_changed":        {"The limit changed after your preview. Preview the change again.", "上限已經被別人改過；請重新預覽。"},
	"action.refusal.machine_not_found":    {"This device is not in the registry.", "名冊裡找不到這台機器。"},
	"action.refusal.no_pending_ticket":    {"This device has no pending enrollment ticket.", "這台機器沒有尚未兌換的註冊票證。"},
	"action.refusal.other":                {"The Hub refused this request (%s).", "Hub 拒絕了這個要求（%s）。"},
	"action.refusal.replayed":             {"You already submitted this confirmation. The Hub repeated its first answer:", "這個確認先前已送出，以下是當時的結果："},

	// Pending ticket revocation preview: revoke_token_preview.html.
	"revoke.heading":                {"Confirm revoking the pending enrollment ticket for %s", "確認撤銷 %s 的待兌換註冊票證"},
	"revoke.before_revoking":        {"Preview before revoking.", "撤銷前預覽。"},
	"revoke.effect":                 {"The pending enrollment ticket stops working. The registry and agent credentials stay unchanged.", "待兌換的註冊票證將失效；名冊與代理程式憑證不變。"},
	"revoke.impact":                 {"Impact to confirm", "待確認的精確影響"},
	"revoke.device":                 {"Device", "機器"},
	"revoke.created_at":             {"Ticket created", "票建立時間"},
	"revoke.expires_at":             {"Ticket expires", "票到期時間"},
	"revoke.expired":                {"Expired, not redeemed", "已過期，但仍未兌換"},
	"revoke.not_expired":            {"Not expired", "尚未過期"},
	"revoke.previewed_at":           {"Previewed at", "預覽時間"},
	"revoke.reason":                 {"Reason", "撤銷理由"},
	"revoke.no_reason":              {"Not provided", "未填"},
	"revoke.registry_entry":         {"Registry entry", "名冊列"},
	"revoke.registry_kept":          {"Kept", "保留"},
	"revoke.registry_removed":       {"Removed", "不保留"},
	"revoke.total_change":           {"Change to the device total", "管理分母變化"},
	"revoke.credentials":            {"Active agent credentials", "已啟用的代理程式憑證"},
	"revoke.credentials_affected":   {"Affected", "會受影響"},
	"revoke.credentials_unaffected": {"Not affected", "不受影響"},
	"revoke.confirm":                {"Revoke only this pending enrollment ticket", "確認只撤銷這張待兌換的註冊票證"},
	"revoke.cancel":                 {"Cancel and return to the device", "取消，回那台機器"},

	// Relative times.
	"time.never":         {"never", "從未"},
	"time.seconds_ago":   {"%d sec ago", "%d 秒前"},
	"time.minutes_ago":   {"%d min ago", "%d 分鐘前"},
	"time.hours_ago":     {"%.1f hours ago", "%.1f 小時前"},
	"time.days_ago":      {"%d days ago", "%d 天前"},
	"time.seconds_ahead": {"in %d sec", "%d 秒後"},
	"time.minutes_ahead": {"in %d min", "%d 分鐘後"},
	"time.hours_ahead":   {"in %.1f hours", "%.1f 小時後"},
	"time.days_ahead":    {"in %d days", "%d 天後"},

	// Device table: machines_index.html.
	"devices.heading":                   {"All devices", "所有裝置"},
	"devices.count":                     {"%d of %d devices match the filters", "符合篩選 %d 台 · 已載入 %d 台"},
	"devices.column.device":             {"Device", "裝置"},
	"devices.column.state":              {"Lifecycle / state", "生命週期／狀態"},
	"devices.column.managed":            {"Managed", "納管"},
	"devices.column.reporting":          {"Reporting", "回報"},
	"devices.column.channel":            {"Channel", "通道"},
	"devices.column.assigned_user":      {"Assigned user", "指派使用者"},
	"devices.column.evidence":           {"Latest evidence received", "Hub 收到的最新證據"},
	"devices.retired":                   {"Retired", "已退役"},
	"devices.unknown":                   {"Unknown", "未知"},
	"devices.yes":                       {"Yes", "是"},
	"devices.no":                        {"No", "否"},
	"devices.channel_revision":          {"Revision %d", "版本 %d"},
	"devices.assigned_user.none":        {"Unassigned", "未指派"},
	"devices.assigned_user.unavailable": {"Unavailable", "無法取得"},
	"devices.unnamed":                   {"Unnamed device", "未命名裝置"},
	"devices.issue.invalid_utf8":        {"The reported name had invalid characters", "回報的名稱含無效字元"},
	"devices.issue.control_replaced":    {"Hidden characters in the name were replaced", "名稱中的隱藏字元已替換"},
	"devices.issue.name_missing":        {"No name was reported", "沒有回報名稱"},
	"devices.issue.name_truncated":      {"The name was shortened", "名稱過長，已截斷"},
	"devices.checkin":                   {"Check-in: %s", "報到：%s"},
	"devices.observation":               {"Observation: %s", "觀測：%s"},
	"devices.empty":                     {"No devices match the filters.", "沒有符合篩選條件的裝置。"},
	"devices.pagination":                {"Device list pages", "裝置清單分頁"},
	"devices.first_page":                {"First page", "回第一頁"},
	"devices.next_page":                 {"Next page", "下一頁"},
	"devices.review_findings":           {"Review findings and next steps", "查看發現與下一步"},

	// Attention reasons: the device table, dashboard and device details.
	"attention.login_expired":               {"%s login expired", "%s 登入已過期"},
	"attention.login_expires_soon":          {"%s login expires soon", "%s 登入即將過期"},
	"attention.request_failed":              {"%s request failed", "%s 請求失敗"},
	"attention.provider_login_expired":      {"Provider login expired", "供應商登入已過期"},
	"attention.provider_login_expires_soon": {"Provider login expires soon", "供應商登入即將過期"},
	"attention.provider_request_failed":     {"Provider request failed", "供應商請求失敗"},
	"attention.memory":                      {"Ran out of memory recently", "近期記憶體不足"},
	"attention.disk":                        {"Disk space low", "磁碟空間不足"},
	"attention.workload":                    {"OpenClaw needs attention", "OpenClaw 需要注意"},
	"attention.workload_advisory":           {"OpenClaw advisory", "OpenClaw 有提醒"},
	"attention.agent":                       {"Agent needs attention", "代理程式需要注意"},
	"attention.clock":                       {"Clock needs attention", "時鐘需要注意"},
	"attention.config":                      {"Configuration needs attention", "設定需要注意"},
	"attention.credential":                  {"Login needs attention", "登入需要注意"},
	"attention.machine":                     {"Device restarting repeatedly", "裝置反覆重新開機"},
	"attention.finding":                     {"Review diagnostic finding", "請查看診斷發現"},
	"attention.judge":                       {"Review the status reason", "請查看狀態原因"},
	"attention.openclaw_stopped":            {"OpenClaw stopped", "OpenClaw 已停止"},
	"attention.openclaw_database":           {"OpenClaw database unreadable", "OpenClaw 資料庫無法讀取"},
	"attention.openclaw_no_tasks":           {"OpenClaw has no completed tasks", "OpenClaw 沒有完成的任務"},
	"attention.openclaw_stalled":            {"OpenClaw tasks stalled", "OpenClaw 任務停滯"},
	"attention.agent_restarting":            {"Agent restarting repeatedly", "代理程式反覆重新啟動"},
	"attention.observation_missing":         {"Agent observation missing", "沒有代理程式觀測"},
	"attention.observation_stale":           {"Agent observation stale", "代理程式觀測已過時"},
	"attention.linger":                      {"User services stop at logout", "使用者服務會在登出時停止"},
	"attention.more":                        {"+%d more", "另有 %d 項"},

	// Device list filters: machines_index.html.
	"devices.filter.label":             {"Device filters", "裝置篩選"},
	"devices.filter.machine_id":        {"Device ID", "裝置 ID"},
	"devices.filter.display_name":      {"Display name (exact)", "顯示名稱（精確）"},
	"devices.filter.lifecycle":         {"Lifecycle", "生命週期"},
	"devices.filter.any":               {"All", "全部"},
	"devices.filter.lifecycle.active":  {"Active", "使用中"},
	"devices.filter.lifecycle.retired": {"Retired", "已退役"},
	"devices.filter.reporting":         {"Reporting status", "回報狀態"},
	"devices.filter.reporting.true":    {"Reporting", "正在回報"},
	"devices.filter.reporting.false":   {"Not reporting", "未回報"},
	"devices.filter.reporting.unknown": {"Unknown or retired", "未知／已退役"},
	"devices.filter.channel":           {"Channel", "通道"},
	"devices.filter.channel.none":      {"Unassigned", "未指派"},
	"devices.filter.channel.canary":    {"Canary", "金絲雀"},
	"devices.filter.channel.stable":    {"Stable", "穩定"},
	"devices.filter.page_size":         {"Per page", "每頁"},
	"devices.filter.apply":             {"Apply", "套用"},
	"devices.filter.clear":             {"Clear", "清除"},
	"devices.filter.states":            {"States (select any)", "狀態（可複選）"},
	"devices.state.online":             {"Online", "在線"},
	"devices.state.degraded":           {"Needs attention", "需要注意"},
	"devices.state.unreachable":        {"Unreachable", "無法連線"},
	"devices.state.never_reported":     {"Never reported", "從未報到"},
	"devices.state.identity_conflict":  {"Identity conflict", "身分衝突"},

	// Dashboard and the device list around the device table: dashboard.html.
	"dashboard.title":           {"Overview", "總覽"},
	"dashboard.heading":         {"Dashboard", "儀表板"},
	"dashboard.summary":         {"Review managed devices, current status, agent activity, and deployments.", "檢視受管理裝置、目前狀態、代理程式活動與部署摘要。"},
	"dashboard.devices.heading": {"Devices", "裝置"},
	"dashboard.devices.summary": {"The registry, current check-ins, and devices that need attention.", "名冊、目前心跳與需要查看的裝置。"},
	"dashboard.page_actions":    {"Page actions", "頁面動作"},
	"dashboard.enroll":          {"Enroll devices", "註冊裝置"},
	"dashboard.refresh":         {"Refresh", "重新整理"},

	"dashboard.kpi.title":             {"Fleet summary", "機隊摘要"},
	"dashboard.kpi.managed":           {"Managed devices", "受管理裝置"},
	"dashboard.kpi.managed_note":      {"Counted in status", "納入狀態評估"},
	"dashboard.kpi.reporting":         {"Reporting", "正在回報"},
	"dashboard.kpi.reporting_all":     {"Every managed device is reporting", "所有受管理裝置皆有回報"},
	"dashboard.kpi.reporting_missing": {"Some devices are not reporting", "有機器沒有回報"},
	"dashboard.kpi.attention":         {"Needs attention", "需要查看"},
	"dashboard.kpi.attention_none":    {"No devices need attention", "沒有機器需要查看"},
	"dashboard.kpi.attention_some":    {"Some managed devices need attention", "受管理裝置中有狀態異常"},
	"dashboard.kpi.findings":          {"Current findings", "目前發現"},
	"dashboard.kpi.findings_none":     {"No findings", "0 筆發現"},
	"dashboard.kpi.findings_some":     {"Includes alerts and items to confirm", "包含警示與待確認項目"},

	"dashboard.context":         {"Status and deployment summary", "狀態與部署摘要"},
	"dashboard.status.heading":  {"Status summary", "狀態判讀"},
	"dashboard.status.registry": {"View the device registry", "檢視機器名冊"},
	"dashboard.headline.registry": {
		"Registered devices: %d. Reporting: %d.",
		"名冊上 %d 台，%d 台正在回報。",
	},
	"dashboard.headline.registry_missing": {
		"Registered devices: %d. Reporting: %d. Not reporting: %s.",
		"名冊上 %d 台，%d 台正在回報。%s。",
	},
	"dashboard.headline.unreachable":    {"%d unreachable", "%d 台失聯"},
	"dashboard.headline.never_reported": {"%d never reported", "%d 台從未報到"},
	"dashboard.headline.conflict_one": {
		"%s has an identity conflict: more than one device uses its device ID, so you cannot tell which device sent its reports.",
		"其中 %s 的身分對不上 —— 同一個 machine_id 被一台以上的機器使用，所以你不知道那些回報來自哪一台。",
	},
	"dashboard.headline.conflict_many": {
		"Devices with an identity conflict: %d. More than one device uses each of their device IDs, so you cannot tell which device sent their reports.",
		"其中 %d 台的身分對不上 —— 同一個 machine_id 被一台以上的機器使用，所以你不知道那些回報來自哪一台。",
	},
	"dashboard.headline.worst":           {"Check %s first: %s", "最該看的是 %s：%s"},
	"dashboard.headline.degraded":        {"Devices that need attention: %d. Start with %s: %s", "%d 台降級，先看 %s：%s"},
	"dashboard.headline.sign_in_again":   {"Sign in again on %s.", "%s 的登入需要重新處理。"},
	"dashboard.headline.empty":           {"No devices are enrolled yet.", "名冊是空的 —— 還沒有任何機器被納管。"},
	"dashboard.headline.findings":        {"All devices are reporting. Findings listed below: %d.", "所有機器都在回報，另有 %d 筆發現列在下方。"},
	"dashboard.headline.no_findings":     {"All devices are reporting, with no findings.", "所有機器都在回報，沒有任何發現。"},
	"dashboard.reason.online":            {"Last check-in %s", "最後回報：%s"},
	"dashboard.reason.unreachable":       {"Unreachable; last check-in %s", "失聯；最後回報：%s"},
	"dashboard.reason.never_reported":    {"Never checked in. It counts toward the device total.", "從未報到；已納入管理分母"},
	"dashboard.reason.identity_conflict": {"More than one device uses this device ID.", "同一個 machine_id 被一台以上的機器使用"},

	"dashboard.deployments.label":    {"Deployment summary", "部署摘要"},
	"dashboard.deployments.heading":  {"Deployments", "部署"},
	"dashboard.deployments.view_all": {"View all", "檢視全部"},
	"dashboard.deployments.counts":   {"Active: %d. Stuck: %d.", "%d 張進行中；%d 張卡住。"},
	"dashboard.deployments.none":     {"No deployments are running.", "沒有部署在跑。"},
	"dashboard.deployments.running":  {"The %s deployment %s is running: %s.", "%s 部署 %s 在跑：%s。"},
	"dashboard.deployments.boundary": {
		"The %s deployment %s is stuck: a safety check stopped it after batch %d (%s).",
		"部署卡住 —— %s %s：安全閘門在批次 %d 後停住（%s）",
	},
	"dashboard.deployments.stuck":                       {"The %s deployment %s is stuck: %s.", "部署卡住 —— %s %s：%s。"},
	"dashboard.deployments.no_event":                    {"%s has had no events for 15 minutes (%s)", "%s 15 分鐘沒事件（%s）"},
	"dashboard.deployments.terminal":                    {"%s %s (%s)", "%s %s（%s）"},
	"dashboard.deployments.outcome.failed":              {"failed", "失敗"},
	"dashboard.deployments.outcome.rejected":            {"was rejected; the device was not changed", "被拒絕，機器沒有改動"},
	"dashboard.deployments.outcome.lease_expired":       {"stopped reporting, so the Hub closed the job", "代理程式沒有回報，Hub 收了這張單"},
	"dashboard.deployments.outcome.manual_intervention": {"needs manual intervention; there is no rollback evidence", "需要人介入，沒有回退證據"},
	"dashboard.deployments.outcome.other":               {"ended without succeeding", "終態未成功"},
	"dashboard.deployments.more":                        {"+%d more", "+%d 台"},
	"dashboard.deployments.no_stuck_targets":            {"the deployment is paused, but no stuck devices are listed", "部署已暫停，但帳本沒有列出 stuck 機器"},
	"dashboard.deployments.unavailable":                 {"Deployment status unavailable.", "讀不到部署帳本，不能判斷有沒有部署卡住。"},

	"dashboard.hub_in_fleet":                {"The Hub runs on %s, a device it monitors.", "Hub 與監控同在 %s。"},
	"dashboard.hub_events.summary":          {"Hub log for the last 24 hours (troubleshooting)", "Hub 這 24 小時對自己的紀錄（疑難排解）"},
	"dashboard.hub_events.audit":            {"View the audit log", "檢視動作紀錄"},
	"dashboard.hub_events.none":             {"No Hub events in the last 24 hours.", "24 小時內 0 筆 Hub 事件。"},
	"dashboard.hub_event.job_lease_expired": {"Job lease expired", "工作單租約過期"},
	"dashboard.hub_event.job_timeout":       {"Job timed out", "工作單逾時"},
	"dashboard.hub_event.boundary_paused":   {"Deployment stopped at a safety check", "部署安全閘門暫停"},
	"dashboard.hub_event.abandoned":         {"Deployment abandoned", "部署已明確放棄"},

	"dashboard.registry.heading":          {"Registry", "名冊"},
	"dashboard.registry.filter":           {"Current filter: %s (%d devices)", "目前篩選：%s（%d 台）"},
	"dashboard.registry.clear_filter":     {"Clear filter", "清除篩選"},
	"dashboard.filter.managed":            {"Registry devices (counted)", "名冊機器（分母內）"},
	"dashboard.registry.device":           {"Device", "機器"},
	"dashboard.registry.state":            {"State", "狀態"},
	"dashboard.registry.assessment":       {"Current assessment", "目前的判斷"},
	"dashboard.registry.last_checkin":     {"Last check-in", "最後回報"},
	"dashboard.registry.last_task":        {"Last task finished", "最近跑完"},
	"dashboard.registry.retired":          {"Retired", "已退場"},
	"dashboard.registry.tailnet_online":   {"But Tailscale shows it online (%s)", "但 Tailscale 說它現在是 online（%s）"},
	"dashboard.registry.agent_silent":     {"; the agent is not reporting to the Hub", "；agent 未回報 Hub"},
	"dashboard.registry.never_checked_in": {"Never reported", "從未回報"},
	"dashboard.registry.task_finished":    {"Finished %s", "%s跑完"},
	"dashboard.registry.no_task_signal":   {"No task activity", "沒有任務訊號"},
	"dashboard.registry.empty_filtered":   {"No devices match the current filter.", "目前篩選沒有符合的機器。"},
	"dashboard.registry.empty":            {"The registry is empty.", "名冊是空的。"},
	"dashboard.registry.enroll":           {"Enroll a device or review tailnet candidates", "註冊新機器或查看 Tailnet 候選"},
	"dashboard.registry.enroll_note":      {"You preview the device total and the one-time secret before anything is created.", "建立前會先預覽分母與一次性 secret 的影響。"},

	"dashboard.retired.heading": {"Retired", "已退役"},
	"dashboard.retired.summary": {
		"Retired devices: %d. They are not counted in the device total, raise no alerts, and are left out of the morning report.",
		"這 %d 台不算分母、不亮燈、不進早報。",
	},
	"dashboard.retired.history":          {"Their data from before retirement is still available.", "可查看退役前的資料。"},
	"dashboard.retired.device":           {"Device", "機器"},
	"dashboard.retired.retired_at":       {"Retired at", "退役時間"},
	"dashboard.retired.former":           {"Name and address before retirement", "當初的名字與位址"},
	"dashboard.retired.sources_disagree": {"The sources disagree: ", "兩邊講的不一樣："},
	"dashboard.retired.still_online":     {"These devices are retired, but the tailnet still shows them online.", "這些機器已退役，但 Tailnet 仍顯示 online。"},
	"dashboard.retired.hostname":         {"(%s)", "（%s）"},
	"dashboard.retired.not_counted":      {"; not counted in the device total", "；不在管理分母"},
	"dashboard.retired.restore":          {"Select a device to preview restoring management.", "點選機器可預覽恢復管理。"},
	"dashboard.retired.none":             {"No retired devices.", "沒有已退役的機器。"},

	"dashboard.findings.heading":  {"All current findings", "目前所有的發現"},
	"dashboard.findings.severity": {"Severity: %s.", "嚴重度：%s。"},
	"dashboard.findings.advisory": {"(does not affect status)", "（不影響狀態）"},
	"dashboard.findings.none":     {"No findings.", "0 筆發現。"},
	"dashboard.severity.critical": {"Critical", "嚴重"},
	"dashboard.severity.warning":  {"Warning", "警告"},
	"dashboard.severity.info":     {"Info", "資訊"},

	"dashboard.tailnet.heading":      {"Devices outside the registry", "機器註冊與名冊之外"},
	"dashboard.tailnet.unavailable":  {"Tailnet list unavailable:", "Tailnet 清單不可用 ——"},
	"dashboard.tailnet.unenrolled":   {"Devices on the tailnet that are not managed yet: %d.", "Tailscale 上看得到 %d 台尚未納管的機器。"},
	"dashboard.tailnet.all_enrolled": {"Every device Tailscale shows is in the registry.", "Tailscale 上看得到的機器，名冊裡都有。"},
	"dashboard.tailnet.review":       {"Review candidates, differences, and enrollment previews", "查看候選機器、差異證據與 enroll 預覽"},

	"dashboard.double_agents.heading": {"More than one agent on a device", "有機器上不只一個 agent"},
	"dashboard.double_agents.run":     {"%d check-ins received (the agent reports starting at %s)", "收到 %d 顆心跳（它自己說 %s 起來）"},
	"dashboard.double_agents.legend": {
		"Red: the agents still overlap. Amber: the overlap has ended. Times are when the Hub received each check-in.",
		"紅點：啟動身分仍重疊；黃點：重疊已結束。時間範圍採 Hub received_at。",
	},
	"dashboard.double_agent.ongoing": {
		"%s: up to %d agents reported at the same time between %s and %s, for %d min in total, and they still do. Version, path, and usage readings can come from either agent.",
		"%s：最多同時有 %d 個 agent 在回報（%s 到 %s 之間），重疊共 %d 分鐘，現在還在發生。版本、路徑與占用的讀數可能來自任何一個 agent。",
	},
	"dashboard.double_agent.ended": {
		"%s: up to %d agents reported at the same time between %s and %s, for %d min in total. The overlap has ended. Version, path, and usage readings from that time can come from either agent.",
		"%s：最多同時有 %d 個 agent 在回報（%s 到 %s 之間），重疊共 %d 分鐘，已經結束。那段時間的版本、路徑與占用讀數可能來自任何一個 agent。",
	},

	"dashboard.dead_signals.heading":         {"Evidence that stopped arriving", "有證據管線已經斷了"},
	"dashboard.dead_signals.separator":       {": ", "："},
	"dashboard.dead_signal":                  {"Empty in all %d records from the last 6 hours. %s", "最近 6 小時的 %d 筆每一筆都是空的。%s"},
	"dashboard.dead_signal.observation_age":  {"The agent is online, but its observation age is not updating.", "agent 在線，但觀測時間未更新。"},
	"dashboard.dead_signal.agent_started_at": {"Agent start times are missing, so restart-loop detection is off.", "缺少 agent 啟動時間，重啟迴圈偵測停用。"},
	"dashboard.dead_signal.clock_skew":       {"Clock offsets are missing, so clock drift detection is off.", "缺少時鐘偏差，時鐘漂移偵測停用。"},
	"dashboard.dead_signal.provider":         {"Ticket usage is missing its provider.", "額度占用缺少供應商。"},
	"dashboard.dead_signal.other":            {"This evidence is not updating.", "這項證據未更新。"},

	"dashboard.tools.heading":              {"Tool versions", "工具版本"},
	"dashboard.tools.tool":                 {"Tool", "工具"},
	"dashboard.tools.incomparable":         {"(cannot compare)", "（比不出來）"},
	"dashboard.tools.no_version":           {"Installed, version unknown", "裝了，問不到版號"},
	"dashboard.tools.absent":               {"Not installed", "沒有"},
	"dashboard.tools.unreported":           {"Never reported", "沒回報過"},
	"dashboard.tools.from_disk":            {"(read from the file)", "（檔案上讀的）"},
	"dashboard.tools.shadowed":             {"Another copy exists", "另有一份"},
	"dashboard.tools.misattributed":        {"Version is not from the running copy", "版號不是跑的那一份"},
	"dashboard.tools.drifted":              {"Tools with version differences: %d.", "%d 個工具有版本差異。"},
	"dashboard.tools.consistent":           {"Tool versions match.", "工具版本一致。"},
	"dashboard.tools.misattributed_count":  {"Cells whose version comes from a copy that is not running: %d.", "其中 %d 格的版號量的是沒在跑的那一份。"},
	"dashboard.tools.newest":               {"Newest means the newest version seen in this fleet, not the newest upstream release.", "「最新」指的是這個機隊裡看到的最新版，不是上游發布的最新版。"},
	"dashboard.tools.software_report":      {"Software inventory", "軟體清查"},
	"dashboard.tools.software_report_note": {" lists every version on every device.", "有每一台每一版的完整清單。"},

	"dashboard.retention.unknown":     {"Observation cleanup status unknown.", "觀測清理狀態未知。"},
	"dashboard.retention.never":       {"Observation data has not been cleaned up yet. The Hub cleans up every 20 hours.", "尚未清理觀測資料；Hub 每 20 小時執行一次。"},
	"dashboard.retention.last":        {"Last cleanup of old data: %s. Rows removed: %d.", "舊資料上一次清理：%s，清掉 %d 列。"},
	"dashboard.restore_drill.unknown": {"Restore drill status unknown.", "還原演練狀態未知。"},
	"dashboard.restore_drill.none":    {"No restore drill on record.", "尚無還原演練紀錄。"},
	"dashboard.restore_drill.overdue": {"Last restore drill: %s (%d days ago). It is overdue; run one every 90 days.", "上一次還原演練：%s（%d 天前；已超過 90 天）。"},
	"dashboard.restore_drill.recent":  {"Last restore drill: %s (%d days ago). Run one every 90 days.", "上一次還原演練：%s（%d 天前；每 90 天一次）。"},
}
