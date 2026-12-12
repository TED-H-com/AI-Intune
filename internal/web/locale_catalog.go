package web

import "fmt"

// message is one interface string in every supported locale. Arguments use
// fmt verbs, and both locales take the same verbs in the same order.
type message struct {
	en, zhHant string
}

// text returns message id in locale, formatted with args. The zero locale
// reads English.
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
	return fmt.Sprintf(value, args...), nil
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
}
