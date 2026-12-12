package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

type navigationLocale string

const (
	navigationLocaleTraditionalChinese navigationLocale = "zh-Hant"
	navigationLocaleEnglish            navigationLocale = "en"
	navigationLocaleCookie                              = "clawctl_navigation_locale"
	navigationLocaleCookieMaxAge                        = 365 * 24 * 60 * 60
	navigationReturnTargetMaxBytes                      = 4096
	// The longest valid switch form: the longer locale and a maximum-length
	// return_to with every byte percent-encoded.
	navigationLanguageFormMaxBytes = len("locale=zh-Hant&return_to=") + 3*navigationReturnTargetMaxBytes
)

// localizedTemplates are the page templates whose every visible string comes
// from the message catalog, so their main region follows the request locale.
var localizedTemplates = map[string]bool{
	"action.html":                    true,
	"checks.html":                    true,
	"apps.html":                      true,
	"artifact_detail.html":           true,
	"artifact_fetch_operation.html":  true,
	"artifact_fetch_review.html":     true,
	"catalog_review.html":            true,
	"dashboard.html":                 true,
	"deployments.html":               true,
	"deployment.html":                true,
	"deployment_create_review.html":  true,
	"deployment_action_review.html":  true,
	"disk_clean.html":                true,
	"disk_clean_profile_review.html": true,
	"disk_clean_canary_review.html":  true,
	"disk_clean_dry_run_review.html": true,
	"disk_clean_rollout_review.html": true,
	"enrollment.html":                true,
	"enrollment_preview.html":        true,
	"enrollment_limit_review.html":   true,
	"machine.html":                   true,
	"revoke_token_preview.html":      true,
	"token.html":                     true,
	"verifiers.html":                 true,
	"verifier.html":                  true,
	"verifier_register_review.html":  true,
	"verifier_revoke_review.html":    true,
	"verifier_credential.html":       true,

	"disk_approvals.html":   true,
	"disk_machine.html":     true,
	"execution_policy.html": true,
	"signins.html":          true,
	"tickets.html":          true,

	"compliance.html":                      true,
	"compliance_policy_review.html":        true,
	"compliance_assignment_review.html":    true,
	"configuration.html":                   true,
	"configuration_policy_review.html":     true,
	"configuration_assignment_review.html": true,

	"schedules.html":        true,
	"schedule_detail.html":  true,
	"schedule_form.html":    true,
	"schedule_preview.html": true,
	"check_schedules.html":  true,
	"offline_alerts.html":   true,

	"reports.html":                             true,
	"enrollment_report.html":                   true,
	"install_report.html":                      true,
	"software_report.html":                     true,
	"profile_report.html":                      true,
	"audit.html":                               true,
	"changes.html":                             true,
	"machine_timeline.html":                    true,
	"machine_data.html":                        true,
	"data_disclosure.html":                     true,
	"maintenance.html":                         true,
	"maintenance_prune_review.html":            true,
	"maintenance_restore_drill_review.html":    true,
	"maintenance_restore_drill_operation.html": true,
	"updates.html":                             true,
	"join.html":                                true,
	"lifecycle.html":                           true,
	"lifecycle_preview.html":                   true,
	"machine_assigned_user_review.html":        true,
	"machine_notes_review.html":                true,
	"machine_rename_review.html":               true,
	"tailnet.html":                             true,
	"tailnet_ignore_review.html":               true,
	"verifier_assignment_review.html":          true,

	"jobs.html":                    true,
	"job.html":                     true,
	"diagnostics.html":             true,
	"diagnostic_noop_preview.html": true,
}

// englishTemplates are the page templates written only in English. Their main
// region declares lang="en" in either locale. Every page in neither registry
// is written in Traditional Chinese and declares lang="zh-Hant".
var englishTemplates = map[string]bool{
	"certificates.html":         true,
	"channels.html":             true,
	"disk_action.html":          true,
	"disk_alerts.html":          true,
	"disk_approval_review.html": true,
	"disk_policies.html":        true,
	"disk_policy_review.html":   true,
	"disk_quarantine.html":      true,
	"disk_report.html":          true,
	"host_profile.html":         true,
	"loops.html":                true,
	"machine_bot.html":          true,
	"readiness.html":            true,
	"secrets.html":              true,
}

// navigationLocaleView is the request's locale as templates see it. The zero
// value renders English, so a template executed without a request still
// resolves every message.
type navigationLocaleView struct {
	locale         navigationLocale
	title          localizedText
	Tag            string
	ContentTag     string
	pageTitle      string
	ToggleLocale   string
	ToggleReturnTo string
	ToggleLabel    string
}

// T returns catalog message id in this locale, formatted with args. An
// unknown id is an error, so the template stops instead of rendering a blank.
func (v navigationLocaleView) T(id string, args ...any) (string, error) {
	return v.locale.text(id, args...)
}

// Text renders text that Go chose in this locale.
func (v navigationLocaleView) Text(text displayText) (string, error) {
	return text.render(v.locale)
}

// Join renders each message and joins them with this locale's list separator.
func (v navigationLocaleView) Join(items []localizedText) (string, error) {
	list := make(localizedList, len(items))
	for i, item := range items {
		list[i] = item
	}
	return list.render(v.locale)
}

// localizedList renders its items joined by the locale's list separator. An
// item that is display text renders in the same locale; any other item is
// data and renders as it is.
type localizedList []any

func (l localizedList) render(locale navigationLocale) (string, error) {
	separator, err := locale.text("list.separator")
	if err != nil {
		return "", err
	}
	parts, err := locale.renderArgs(l)
	if err != nil {
		return "", err
	}
	strs := make([]string, len(parts))
	for i, part := range parts {
		strs[i] = fmt.Sprint(part)
	}
	return strings.Join(strs, separator), nil
}

// Content is this view in the main region's language: the request locale on
// a localized page, and the language a page not yet localized is written in.
func (v navigationLocaleView) Content() navigationLocaleView {
	v.locale = navigationLocale(v.ContentTag)
	return v
}

// Title is the page title: the catalog title of a localized page, or the
// navigation table's translation of a page's Traditional Chinese title.
func (v navigationLocaleView) Title() (string, error) {
	if v.title.ID == "" {
		return v.pageTitle, nil
	}
	return v.Text(v.title)
}

// navigationLocaleFromRequest picks the page locale: an explicit cookie choice,
// then the browser's Accept-Language, then English.
func navigationLocaleFromRequest(r *http.Request) navigationLocale {
	if r == nil {
		return navigationLocaleEnglish
	}
	if cookie, err := r.Cookie(navigationLocaleCookie); err == nil {
		if locale, ok := parseNavigationLocale(cookie.Value); ok {
			return locale
		}
	}
	return acceptLanguageLocale(r.Header.Values("Accept-Language"))
}

// acceptLanguageLocale returns the supported locale with the highest quality.
// Traditional Chinese tags (zh-Hant, zh-TW, zh-HK, zh-MO) select zh-Hant and
// English tags select en. Other tags, Simplified Chinese included, are skipped,
// and English is the answer when nothing supported remains.
func acceptLanguageLocale(headers []string) navigationLocale {
	best, bestQuality := navigationLocaleEnglish, 0.0
	for _, header := range headers {
		for _, entry := range strings.Split(header, ",") {
			tag, params, _ := strings.Cut(strings.TrimSpace(entry), ";")
			locale, ok := languageTagLocale(strings.TrimSpace(tag))
			if !ok {
				continue
			}
			quality, ok := acceptLanguageQuality(params)
			if ok && quality > bestQuality {
				best, bestQuality = locale, quality
			}
		}
	}
	return best
}

func languageTagLocale(tag string) (navigationLocale, bool) {
	subtags := strings.Split(strings.ToLower(tag), "-")
	switch subtags[0] {
	case "en":
		return navigationLocaleEnglish, true
	case "zh":
		for _, subtag := range subtags[1:] {
			switch subtag {
			case "hans":
				return "", false
			case "hant", "tw", "hk", "mo":
				return navigationLocaleTraditionalChinese, true
			}
		}
	}
	return "", false
}

// acceptLanguageQuality reads the q parameter; a missing q is 1 and an
// unparseable one disqualifies the entry.
func acceptLanguageQuality(params string) (float64, bool) {
	for _, param := range strings.Split(params, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(param), "=")
		if !strings.EqualFold(strings.TrimSpace(name), "q") {
			continue
		}
		quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return quality, err == nil && quality >= 0 && quality <= 1
	}
	return 1, true
}

func parseNavigationLocale(raw string) (navigationLocale, bool) {
	switch navigationLocale(raw) {
	case navigationLocaleTraditionalChinese:
		return navigationLocaleTraditionalChinese, true
	case navigationLocaleEnglish:
		return navigationLocaleEnglish, true
	default:
		return "", false
	}
}

func navigationLocaleFor(r *http.Request, name, title string, titleText localizedText) navigationLocaleView {
	locale := navigationLocaleFromRequest(r)
	requestURI := "/"
	if r != nil && r.URL != nil && strings.HasPrefix(r.URL.RequestURI(), "/") {
		requestURI = r.URL.RequestURI()
	}
	view := navigationLocaleView{
		locale: locale, title: titleText, Tag: string(locale), ContentTag: string(navigationLocaleTraditionalChinese),
		pageTitle: traditionalNavigationText(title), ToggleReturnTo: requestURI,
		ToggleLocale: string(navigationLocaleEnglish), ToggleLabel: "English",
	}
	if locale == navigationLocaleEnglish {
		view.pageTitle = englishNavigationText(title)
		view.ToggleLocale, view.ToggleLabel = string(navigationLocaleTraditionalChinese), "繁體中文"
	}
	switch {
	case localizedTemplates[name]:
		view.ContentTag = view.Tag
	case englishTemplates[name]:
		view.ContentTag = string(navigationLocaleEnglish)
	}
	return view
}

var englishNavigationTexts = map[string]string{
	"總覽":                    "Overview",
	"裝置":                    "Devices",
	"裝置註冊":                  "Device enrollment",
	"裝置組態":                  "Device configuration",
	"裝置合規性":                 "Device compliance",
	"診斷":                    "Diagnostics",
	"代理程式活動":                "Agent activity",
	"應用程式":                  "Apps",
	"部署":                    "Deployments",
	"新增部署":                  "New deployment",
	"更新":                    "Updates",
	"報告":                    "Reports",
	"變更":                    "Changes",
	"票證使用量":                 "Ticket usage",
	"註冊報告":                  "Enrollment report",
	"軟體清查":                  "Software inventory",
	"每機安裝狀態":                "Per-device installation status",
	"發佈與指派":                 "Published and assigned",
	"稽核記錄":                  "Audit log",
	"維護":                    "Maintenance",
	"還原演練":                  "Restore drill",
	"資料揭露":                  "Data disclosure",
	"確認建立 deployment":       "Confirm deployment creation",
	"確認繼續":                  "Confirm continuation",
	"確認部署動作":                "Confirm deployment action",
	"確認永久清理":                "Confirm permanent cleanup",
	"確認還原演練":                "Confirm restore drill",
	"確認派工":                  "Confirm assignment",
	"確認設定原則":                "Confirm configuration policy",
	"確認設定指派":                "Confirm configuration assignment",
	"確認合規性原則":               "Confirm compliance policy",
	"確認合規性指派":               "Confirm compliance assignment",
	"確認 Store package":      "Confirm Store package",
	"確認 Profile":            "Confirm profile",
	"確認 Profile Assignment": "Confirm profile assignment",
	"Default AI CLIs 已發布":   "Default AI CLIs published",
	"資料清理完成":                "Data cleanup completed",

	"裝置子選單":         "Devices navigation",
	"裝置詳細資料子選單":     "Device details navigation",
	"更新子選單":         "Updates navigation",
	"代理程式子選單":       "Agents navigation",
	"代理程式活動詳細資料子選單": "Agent activity details navigation",
	"疑難排解子選單":       "Troubleshooting navigation",
	"應用子選單":         "Apps navigation",
	"部署子選單":         "Deployments navigation",
	"部署詳細資料子選單":     "Deployment details navigation",
	"報告子選單":         "Reports navigation",
	"租用戶子選單":        "Tenant administration navigation",
	"代理程式":          "Agents",
	"疑難排解 + 支援":     "Troubleshooting + support",
	"租用戶管理":         "Tenant administration",
	"概觀":            "Overview",
	"所有裝置":          "All devices",
	"監視":            "Monitor",
	"註冊裝置":          "Enroll devices",
	"組態":            "Configuration",
	"合規性":           "Compliance",
	"名冊整理":          "Registry cleanup",
	"已退役":           "Retired",
	"裝置診斷":          "Device diagnostics",
	"活動":            "Activity",
	"設定檔":           "Profiles",
	"所有活動":          "All activity",
	"期望狀態":          "Desired state",
	"事件":            "Events",
	"驗證證據":          "Verification evidence",
	"屬性":            "Properties",
	"應用與憑證":         "Apps and credentials",
	"工作單":           "Jobs",
	"動作":            "Actions",
	"事件時間軸":         "Event timeline",
	"資料":            "Data",
	"應用程式目錄":        "App catalog",
	"指派":            "Assignments",
	"安裝套件":          "Installation packages",
	"套件擷取":          "Package fetches",
	"作業":            "Operations",
	"全部":            "All",
	"進行中":           "Active",
	"已暫停 / 卡住":      "Paused / stuck",
	"已完成":           "Finished",
	"監視與卡住":         "Monitoring and stuck",
	"目標與工作單":        "Targets and jobs",
	"設定":            "Settings",
	"更新概觀":          "Update overview",
	"報告總覽":          "Reports overview",
	"註冊":            "Enrollment",
	"安裝狀態":          "Installation status",
	"Checks / 檢查":   "Checks",
	"離線通知":          "Offline alerts",
	"確認 Tailnet 規則": "Confirm Tailnet rule",
	"確認指派使用者":       "Confirm assigned user",
	// Action results, the titles of the pages a form submission returns.
	"使用者不在名冊":                                        "User not in the roster",
	"來源不可用":                                          "Source unavailable",
	"已 abandon deployment":                           "Deployment abandoned",
	"已 continue deployment":                          "Deployment continued",
	"已 retry deployment":                             "Deployment retried",
	"已 skip failed batch":                            "Failed batch skipped",
	"已 skip_failed_batch deployment":                 "Failed batch skipped",
	"已建立 deployment":                                 "Deployment created",
	"已確認原本的 deployment abandon 結果（replay）":           "Deployment already abandoned",
	"已確認原本的 deployment continue 結果（replay）":          "Deployment already continued",
	"已確認原本的 deployment create 結果（replay）":            "Deployment already created",
	"已確認原本的 deployment retry 結果（replay）":             "Deployment already retried",
	"已確認原本的 deployment skip_failed_batch 結果（replay）": "Failed batch already skipped",
	"已確認原本的 skip failed batch 結果（replay）":            "Failed batch already skipped",
	"找不到機器":                                          "Device not found",
	"指派未完成":                                          "Assignment not completed",
	"指派版本已變更":                                        "Assignment revision changed",
	"未建立 Tailnet 規則預覽":                               "Tailnet rule preview not created",
	"未建立合規性原則預覽":                                     "Compliance policy preview not created",
	"未建立指派預覽":                                        "Assignment preview not created",
	"未建立清理預覽":                                        "Cleanup preview not created",
	"未建立演練預覽":                                        "Restore drill preview not created",
	"未建立設定原則預覽":                                      "Configuration policy preview not created",
	"未建立還原演練":                                        "Restore drill not created",
	"未指派合規性原則":                                       "Compliance policy not assigned",
	"未指派設定原則":                                        "Configuration policy not assigned",
	"未清理資料":                                          "Data not cleaned up",
	"未發佈合規性原則":                                       "Compliance policy not published",
	"未發佈設定原則":                                        "Configuration policy not published",
	"未變更 Tailnet 規則":                                 "Tailnet rule not changed",
	"沒有 abandon deployment":                          "Deployment not abandoned",
	"沒有 continue deployment":                         "Deployment not continued",
	"沒有 retry deployment":                            "Deployment not retried",
	"沒有 skip failed batch":                           "Failed batch not skipped",
	"沒有 skip_failed_batch deployment":                "Failed batch not skipped",
	"沒有執行 artifact fetch":                            "Artifact fetch not run",
	"沒有執行 deployment action":                         "Deployment action not run",
	"沒有執行這個動作":                                       "Action not run",
	"沒有建立 assignment preview":                        "Assignment preview not created",
	"沒有建立 deployment":                                "Deployment not created",
	"沒有建立 deployment action preview":                 "Deployment action preview not created",
	"沒有建立 deployment preview":                        "Deployment preview not created",
	"沒有建立 fetch operation":                           "Fetch operation not created",
	"沒有建立 fetch preview":                             "Fetch preview not created",
	"沒有建立 package preview":                           "Package preview not created",
	"沒有建立 profile preview":                           "Profile preview not created",
	"沒有建立 Default AI CLIs preview":                   "Default AI CLIs preview not created",
	"沒有建立 skip failed batch preview":                 "Skip failed batch preview not created",
	"沒有建立名冊備註預覽":                                     "Registry notes preview not created",
	"沒有建立派工預覽":                                       "Assignment preview not created",
	"沒有建立生命週期預覽":                                     "Lifecycle preview not created",
	"沒有建立重新命名預覽":                                     "Rename preview not created",
	"沒有指派 profile":                                   "Profile not assigned",
	"沒有指派 verifier":                                  "Verifier not assigned",
	"沒有改 channel":                                    "Channel not changed",
	"沒有更新名冊備註":                                       "Registry notes not updated",
	"沒有發布 package":                                   "Package not published",
	"沒有發布 profile":                                   "Profile not published",
	"沒有發布 Default AI CLIs":                           "Default AI CLIs not published",
	"沒有確認機器生命週期結果":                                   "Device lifecycle result not confirmed",
	"沒有確認派工結果":                                       "Assignment result not confirmed",
	"沒有變更機器生命週期":                                     "Device lifecycle not changed",
	"沒有重新命名":                                         "Device not renamed",
	"沒有開啟終端":                                         "Terminal not opened",
	"無法讀取 fetch operation":                           "Fetch operation unavailable",
	"無法顯示 fetch operation":                           "Fetch operation unavailable",
	"無法驗證 artifact":                                  "Artifact not verified",
	"目前沒有資料需要清理":                                     "No data to clean up",
	"診斷建立失敗":                                         "Diagnostics not created",
	"診斷預覽失敗":                                         "Diagnostics preview not created",
	"這台給不出可以連過去的位址":                                  "No reachable address for this device",
}

// englishNavigationPatterns translate titles that embed a name or an ID.
// The first pattern whose prefix and suffix both match wins, so a pattern
// must come before every shorter pattern that would also match its titles.
var englishNavigationPatterns = []struct{ zhPrefix, zhSuffix, enPrefix, enSuffix string }{
	{"確認撤銷 ", " 的待兌換 enroll 票", "Confirm revoking the pending enrollment ticket for ", ""},
	{"確認 ", " 的註冊票證", "Confirm the enrollment ticket for ", ""},
	{"確認 ", " 的生命週期變更", "Confirm the lifecycle change for ", ""},
	{"確認 ", " 的診斷", "Confirm diagnostics for ", ""},
	{"代理程式活動 ", "", "Agent activity ", ""},
	{"確認重新命名 ", "", "Confirm rename ", ""},
	{"確認名冊備註 ", "", "Confirm registry notes ", ""},
	{"確認 fetch ", "", "Confirm fetch ", ""},
	{"確認 ", "", "Confirm ", ""},
	{"部署 ", "", "Deployment ", ""},
	{"", " 的資料", "", " data"},
	{"", " 事件時間軸", "", " event timeline"},
	{"", " 的終端", "", " terminal"},
	{"", " 的註冊票證", "", " enrollment ticket"},
}

func englishNavigationText(value string) string {
	if translated, ok := englishNavigationTexts[value]; ok {
		return translated
	}
	for _, pattern := range englishNavigationPatterns {
		if len(value) > len(pattern.zhPrefix)+len(pattern.zhSuffix) &&
			strings.HasPrefix(value, pattern.zhPrefix) && strings.HasSuffix(value, pattern.zhSuffix) {
			name := strings.TrimSuffix(strings.TrimPrefix(value, pattern.zhPrefix), pattern.zhSuffix)
			return pattern.enPrefix + name + pattern.enSuffix
		}
	}
	return value
}

func localizeSubNavigation(nav *subNavigation, locale navigationLocale) {
	if nav == nil {
		return
	}
	translate := traditionalNavigationText
	if locale == navigationLocaleEnglish {
		translate = englishNavigationText
	}
	nav.Label = translate(nav.Label)
	nav.Title = translate(nav.Title)
	for index := range nav.Items {
		nav.Items[index].Label = translate(nav.Items[index].Label)
	}
}

func (s *Server) setNavigationLanguage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		localizedHTTPError(w, r, http.StatusBadRequest, localized("errors.language_request"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(navigationLanguageFormMaxBytes))
	if err := r.ParseForm(); err != nil || len(r.PostForm) != 2 ||
		len(r.PostForm["locale"]) != 1 || len(r.PostForm["return_to"]) != 1 {
		localizedHTTPError(w, r, http.StatusBadRequest, localized("errors.language_request"))
		return
	}
	locale, ok := parseNavigationLocale(r.PostForm.Get("locale"))
	if !ok {
		localizedHTTPError(w, r, http.StatusBadRequest, localized("errors.language_unsupported"))
		return
	}
	returnTarget, err := navigationReturnTarget(r.PostForm.Get("return_to"))
	if err != nil {
		localizedHTTPError(w, r, http.StatusBadRequest, localized("errors.language_request"))
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: navigationLocaleCookie, Value: string(locale), Path: "/",
		MaxAge: navigationLocaleCookieMaxAge, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, returnTarget, http.StatusSeeOther)
}

func navigationReturnTarget(target string) (string, error) {
	if len(target) == 0 || len(target) > navigationReturnTargetMaxBytes ||
		strings.HasPrefix(target, "//") ||
		strings.ContainsAny(target, "\\#\r\n") {
		return "", errors.New("return target is not a bounded local path")
	}
	for _, character := range target {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return "", errors.New("return target contains control characters")
		}
	}
	parsed, err := url.ParseRequestURI(target)
	if err != nil || parsed.Host != "" || parsed.Path == "" {
		return "", errors.New("return target is not a local request URI")
	}
	return parsed.RequestURI(), nil
}

// navigationGroup keeps detail pages selected in their parent workload.
func navigationGroup(nav string) string {
	switch {
	case nav == "machines-diagnostics":
		return "support"
	case nav == "updates" || nav == "machines" || strings.HasPrefix(nav, "machines-"):
		return "machines"
	case strings.HasPrefix(nav, "tenant-"):
		return "tenant"
	case strings.HasSuffix(nav, "-report"):
		return "reports"
	}
	switch nav {
	case "reports", "checks", "changes", "tickets", "audit":
		return "reports"
	default:
		return nav
	}
}

func init() { funcs["navigationGroup"] = navigationGroup }

var traditionalNavigationTexts = map[string]string{
	"Waiting to join": "等待加入", "Schedules": "排程", "Disk policies": "磁碟原則",
	"Disk alerts": "磁碟警示", "Approvals": "核准", "Certificates": "憑證",
	"Verifiers":   "驗證者",
	"Checks / 檢查": "檢查", "Host readiness": "整備檢查", "Sign-ins": "登入狀態",
	"Channels": "通知管道", "Secrets": "密鑰管理", "Attention / Loops": "待處理事項",
	"Disk cleanup": "磁碟清理",
}

func traditionalNavigationText(value string) string {
	if translated, ok := traditionalNavigationTexts[value]; ok {
		return translated
	}
	return value
}
