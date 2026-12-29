package web

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

var subNavigationLinkRE = regexp.MustCompile(`<a href="([^"]+)" class="subnav-item[^"]*"[^>]*>([^<]+)</a>`)

func renderedSubNavigation(t *testing.T, body, label string) string {
	t.Helper()
	start := strings.Index(body, `<nav class="subnav" aria-label="`+label+`">`)
	if start < 0 {
		t.Fatalf("page missing %q subnavigation", label)
	}
	end := strings.Index(body[start:], `</nav>`)
	if end < 0 {
		t.Fatalf("%q subnavigation is truncated", label)
	}
	return body[start : start+end+len(`</nav>`)]
}

func assertSubNavigation(t *testing.T, s *Server, path, label, current string, expected map[string]string) {
	t.Helper()
	requested, err := url.Parse(path)
	if err != nil {
		t.Fatalf("parse navigation request %q: %v", path, err)
	}
	// Browsers never send the fragment to the server.  RequestURI preserves the
	// query-backed section selection while exercising the same transport shape.
	// The labels are the Traditional Chinese source text; English coverage is
	// TestEnglishNavigationCoversEveryTitleAndLabel.
	body := getInLanguage(t, s, requested.RequestURI(), "zh-Hant")
	assertSubNavigationBody(t, s, "GET "+path, body, label, current, expected)
}

func assertSubNavigationBody(t *testing.T, s *Server, describe, body, label, current string, expected map[string]string) {
	t.Helper()
	nav := renderedSubNavigation(t, body, label)
	if got := strings.Count(nav, `aria-current="`); got != 1 {
		t.Fatalf("%s subnavigation has %d current leaves, want exactly one: %s", describe, got, nav)
	}
	if !strings.Contains(nav, `aria-current="page">`+current+`</a>`) &&
		!strings.Contains(nav, `aria-current="location">`+current+`</a>`) {
		t.Fatalf("%s current subnavigation leaf is not %q: %s", describe, current, nav)
	}
	matches := subNavigationLinkRE.FindAllStringSubmatch(nav, -1)
	if len(matches) != len(expected) {
		t.Errorf("%s subnavigation has %d links, want %d: %s", describe, len(matches), len(expected), nav)
	}
	links := make(map[string]string, len(matches))
	for _, match := range matches {
		links[html.UnescapeString(match[1])] = html.UnescapeString(match[2])
	}
	for href, wantText := range expected {
		if gotText, ok := links[href]; !ok || gotText != wantText {
			t.Errorf("%s subnavigation link %s text=%q, want %q: %s", describe, href, gotText, wantText, nav)
		}
	}

	// Every advertised leaf must resolve.  For fragment leaves, also prove that
	// the target document contains the named anchor; a pretty submenu pointing
	// at a non-existent section is not a delivered navigation path.
	for _, match := range matches {
		href := html.UnescapeString(match[1])
		u, err := url.Parse(href)
		if err != nil || !strings.HasPrefix(u.Path, "/") {
			t.Fatalf("%s has invalid internal subnavigation href %q: %v", describe, href, err)
		}
		target := get(t, s, u.RequestURI())
		if u.Fragment != "" {
			anchor := regexp.MustCompile(`<[^>]*id="` + regexp.QuoteMeta(u.Fragment) + `"[^>]*tabindex="-1"[^>]*>`)
			if !anchor.MatchString(target) {
				t.Errorf("%s leaf %q resolves but focusable anchor #%s does not exist", describe, href, u.Fragment)
			}
		}
	}
}

func sectionHref(base, section string) string {
	return base + "?section=" + url.QueryEscape(section) + "#" + section
}

// TestWorkloadRailsListEachPageOnce holds every workload rail to what it is: a
// list of the workload's pages. An item is never a section of a page, no two
// items lead to the same place, and a workload with one page has no rail.
func TestWorkloadRailsListEachPageOnce(t *testing.T) {
	for workload, rail := range workloadRails {
		if len(rail.Items) < 2 {
			t.Errorf("%s rail has %d item(s); a workload with one page has no rail", workload, len(rail.Items))
		}
		hrefs, labels := map[string]bool{}, map[string]bool{}
		for _, item := range rail.Items {
			target, err := url.Parse(item.Href)
			if err != nil {
				t.Errorf("%s rail item %s: %v", workload, item.Label, err)
				continue
			}
			if target.Fragment != "" || target.Query().Has("section") {
				t.Errorf("%s rail item %s leads to a section of a page: %s", workload, item.Label, item.Href)
			}
			if hrefs[item.Href] {
				t.Errorf("%s rail leads to %s more than once", workload, item.Href)
			}
			if labels[item.Label] {
				t.Errorf("%s rail has more than one item named %s", workload, item.Label)
			}
			hrefs[item.Href], labels[item.Label] = true, true
		}
	}
	// A page its rail lists is listed under the item navPlaces names, so the
	// rail of every such page marks exactly that item.
	for nav, place := range navPlaces {
		if place.Item == "" {
			continue
		}
		listed := false
		for _, item := range workloadRails[place.Workload].Items {
			listed = listed || item.Label == place.Item
		}
		if !listed {
			t.Errorf("page %s names rail item %s, which the %s rail does not list", nav, place.Item, place.Workload)
		}
	}
}

func TestDeliveredPagesExposeReachableSubNavigation(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "nav-machine")
	jobID, _, _ := createWebJob(t, st, id, false)
	deployments, err := st.ListDeployments(time.Now().UTC())
	if err != nil || len(deployments) != 1 {
		t.Fatalf("deployment fixture=%d err=%v", len(deployments), err)
	}
	deploymentID := deployments[0].DeploymentID
	s.SetTailnetStatus(tailnet.Status{
		Available: true,
		Self:      tailnet.Peer{Hostname: "nav-machine", IP: "100.64.0.1", Online: true},
	})

	machineNav := map[string]string{
		"/machines": "所有裝置", "/machines/enrollment": "註冊裝置", "/machines/join": "加入裝置",
		"/machines/configuration": "組態", "/machines/compliance": "合規性", "/readiness": "整備檢查",
		"/ai-policy":          "AI \u653f\u7b56",
		"/machines/lifecycle": "名冊整理", "/updates": "更新",
		"/machines?lifecycle=retired": "已退役",
	}
	assertSubNavigation(t, s, "/machines", "裝置子選單", "所有裝置", machineNav)
	assertSubNavigation(t, s, "/machines?state=Degraded", "裝置子選單", "所有裝置", machineNav)
	assertSubNavigation(t, s, "/machines?lifecycle=retired", "裝置子選單", "已退役", machineNav)
	// A link saved while the rail still listed sections of the device page
	// opens the same page, and the rail marks the page it is.
	assertSubNavigation(t, s, sectionHref("/machines", "machines"), "裝置子選單", "所有裝置", machineNav)
	assertSubNavigation(t, s, sectionHref("/machines", "findings"), "裝置子選單", "所有裝置", machineNav)
	assertSubNavigation(t, s, "/machines?lifecycle=retired&section=machines#machines", "裝置子選單", "已退役", machineNav)
	assertSubNavigation(t, s, "/machines/enrollment", "裝置子選單", "註冊裝置", machineNav)
	assertSubNavigation(t, s, "/machines/join", "裝置子選單", "加入裝置", machineNav)
	assertSubNavigation(t, s, "/machines/lifecycle", "裝置子選單", "名冊整理", machineNav)
	assertSubNavigation(t, s, "/machines/configuration", "裝置子選單", "組態", machineNav)
	assertSubNavigation(t, s, "/machines/compliance", "裝置子選單", "合規性", machineNav)
	assertSubNavigation(t, s, "/readiness", "裝置子選單", "整備檢查", machineNav)
	supportNav := map[string]string{"/machines/diagnostics": "裝置診斷", "/attention": "待處理事項", "/attention/loops": "重啟迴圈"}
	assertSubNavigation(t, s, "/machines/diagnostics", "疑難排解子選單", "裝置診斷", supportNav)
	assertSubNavigation(t, s, "/attention", "疑難排解子選單", "待處理事項", supportNav)
	assertSubNavigation(t, s, "/attention/loops", "疑難排解子選單", "重啟迴圈", supportNav)
	detailBase := "/machines/" + id
	detailNav := map[string]string{
		sectionHref(detailBase, "machine-overview"): "概觀", sectionHref(detailBase, "monitor"): "監視",
		sectionHref(detailBase, "properties"): "屬性", sectionHref(detailBase, "apps-and-credentials"): "應用與憑證",
		sectionHref(detailBase, "jobs"): "工作單", sectionHref(detailBase, "actions"): "動作",
		detailBase + "/disk": "磁碟", detailBase + "/timeline": "事件時間軸", detailBase + "/data": "資料",
	}
	assertSubNavigation(t, s, detailBase, "裝置詳細資料子選單", "概觀", detailNav)
	assertSubNavigation(t, s, sectionHref(detailBase, "monitor"), "裝置詳細資料子選單", "監視", detailNav)
	// Agents is one page, so it has no second rail; a link saved while it had
	// one still opens the page.
	for _, path := range []string{"/jobs", "/jobs?section=agent-overview", "/jobs?section=job-ledger"} {
		if body := getInLanguage(t, s, path, "zh-Hant"); strings.Contains(body, `<nav class="subnav"`) {
			t.Errorf("GET %s shows a second rail for a workload with one page", path)
		}
	}
	jobBase := "/jobs/" + jobID
	assertSubNavigation(t, s, jobBase, "代理程式活動詳細資料子選單", "概觀", map[string]string{
		"/jobs":                                   "所有活動",
		sectionHref(jobBase, "job-overview"):      "概觀",
		sectionHref(jobBase, "desired-state"):     "期望狀態",
		sectionHref(jobBase, "job-events"):        "事件",
		sectionHref(jobBase, "job-verifications"): "驗證證據",
	})
	assertSubNavigation(t, s, sectionHref(jobBase, "job-events"), "代理程式活動詳細資料子選單", "事件", map[string]string{
		"/jobs":                                   "所有活動",
		sectionHref(jobBase, "job-overview"):      "概觀",
		sectionHref(jobBase, "desired-state"):     "期望狀態",
		sectionHref(jobBase, "job-events"):        "事件",
		sectionHref(jobBase, "job-verifications"): "驗證證據",
	})
	appsNav := map[string]string{
		"/apps?view=overview":    "概觀",
		"/apps?view=openclaw":    "OpenClaw",
		"/apps?view=store":       "應用程式目錄",
		"/apps?view=profiles":    "設定檔",
		"/apps?view=assignments": "指派",
		"/apps?view=artifacts":   "安裝套件",
		"/apps?view=fetch":       "套件擷取",
		"/apps?view=operations":  "作業",
		"/signins":               "登入狀態",
		"/deployments":           "部署",
	}
	assertSubNavigation(t, s, "/apps", "應用子選單", "概觀", appsNav)
	assertSubNavigation(t, s, "/apps?view=artifacts", "應用子選單", "安裝套件", appsNav)
	assertSubNavigation(t, s, "/apps?view=operations", "應用子選單", "作業", appsNav)
	assertSubNavigation(t, s, "/signins", "應用子選單", "登入狀態", appsNav)
	deploymentNav := map[string]string{
		"/deployments":               "全部",
		"/deployments?view=active":   "進行中",
		"/deployments?view=stuck":    "已暫停 / 卡住",
		"/deployments?view=finished": "已完成",
		"/deployments?view=new":      "新增部署",
	}
	assertSubNavigation(t, s, "/deployments", "部署子選單", "全部", deploymentNav)
	assertSubNavigation(t, s, "/deployments?view=stuck", "部署子選單", "已暫停 / 卡住", deploymentNav)
	assertSubNavigation(t, s, "/deployments?view=new", "部署子選單", "新增部署", deploymentNav)
	assertSubNavigation(t, s, "/deployments/"+deploymentID, "部署詳細資料子選單", "概觀", map[string]string{
		sectionHref("/deployments/"+deploymentID, "deployment-overview"): "概觀",
		sectionHref("/deployments/"+deploymentID, "stuck"):               "監視與卡住",
		sectionHref("/deployments/"+deploymentID, "deployment-targets"):  "目標與工作單",
		sectionHref("/deployments/"+deploymentID, "deployment-actions"):  "動作",
		sectionHref("/deployments/"+deploymentID, "deployment-settings"): "設定",
	})
	// The two channel items narrow what the page reads. The package table is
	// part of every view of the page, so it is not an item.
	updatesNav := map[string]string{
		"/updates": "更新概觀", "/updates/rings": "更新環",
		sectionHref("/updates", "channel-canary"): "Canary 通道", sectionHref("/updates", "channel-stable"): "Stable 通道",
	}
	assertSubNavigation(t, s, "/updates", "更新子選單", "更新概觀", updatesNav)
	assertSubNavigation(t, s, sectionHref("/updates", "channel-stable"), "更新子選單", "Stable 通道", updatesNav)
	assertSubNavigation(t, s, sectionHref("/updates", "artifacts"), "更新子選單", "更新概觀", updatesNav)
	assertSubNavigation(t, s, "/updates/rings", "更新子選單", "更新環", updatesNav)
	reportsNav := map[string]string{
		"/reports": "報告總覽", "/reports/changes": "變更", "/checks": "檢查",
		"/reports/tickets": "票證使用量", "/reports/enrollment": "註冊",
		"/reports/usage":    "AI \u7528\u91cf",
		"/reports/software": "軟體清查", "/reports/install": "安裝狀態", "/reports/updates": "更新狀態",
		"/reports/profile": "發佈與指派", "/audit": "稽核記錄", "/reports/daily": "每日報告",
	}
	assertSubNavigation(t, s, "/reports", "報告子選單", "報告總覽", reportsNav)
	assertSubNavigation(t, s, "/checks", "報告子選單", "檢查", reportsNav)
	// 同一台機器的兩頁要給同一份子選單。少一項的選單看起來像那一節在這裡不存在。
	assertSubNavigation(t, s, detailBase+"/timeline", "裝置詳細資料子選單", "事件時間軸", detailNav)
	assertSubNavigation(t, s, detailBase+"/data", "裝置詳細資料子選單", "資料", detailNav)
	assertSubNavigation(t, s, detailBase+"/disk", "裝置詳細資料子選單", "磁碟", detailNav)
	tenantNav := map[string]string{"/tenant/offline-alerts": "離線通知", "/tenant/certificates": "憑證", "/tenant/schedules": "排程", "/tenant/maintenance": "維護", "/tenant/disk-policies": "磁碟原則", "/tenant/disk-clean": "磁碟清理", "/tenant/verifiers": "驗證者", "/tenant/approvals": "核准", "/tenant/disk-alerts": "磁碟警示", "/tenant/data": "資料揭露", "/tenant/api": "API 參考", "/tenant/network": "網路需求", "/channels": "通知管道", "/secrets": "密鑰管理"}
	tenantNav["/tenant/usage-alerts"] = messages["nav.usage_alerts"].zhHant
	assertSubNavigation(t, s, "/tenant/offline-alerts", "租用戶子選單", "離線通知", tenantNav)
	assertSubNavigation(t, s, "/tenant/maintenance", "租用戶子選單", "維護", tenantNav)
	assertSubNavigation(t, s, "/tenant/data", "租用戶子選單", "資料揭露", tenantNav)
	assertSubNavigation(t, s, "/tenant/api", "租用戶子選單", "API 參考", tenantNav)
	assertSubNavigation(t, s, "/tenant/disk-policies", "租用戶子選單", "磁碟原則", tenantNav)
	assertSubNavigation(t, s, "/tenant/disk-clean", "租用戶子選單", "磁碟清理", tenantNav)
	assertSubNavigation(t, s, "/tenant/approvals", "租用戶子選單", "核准", tenantNav)
	assertSubNavigation(t, s, "/tenant/disk-alerts", "租用戶子選單", "磁碟警示", tenantNav)
	assertSubNavigation(t, s, "/tenant/certificates", "租用戶子選單", "憑證", tenantNav)
	assertSubNavigation(t, s, "/tenant/verifiers", "租用戶子選單", "驗證者", tenantNav)
	assertSubNavigation(t, s, "/channels", "租用戶子選單", "通知管道", tenantNav)
	assertSubNavigation(t, s, "/secrets", "租用戶子選單", "密鑰管理", tenantNav)
	assertSubNavigation(t, s, "/reports/changes", "報告子選單", "變更", reportsNav)
	assertSubNavigation(t, s, "/reports/tickets", "報告子選單", "票證使用量", reportsNav)
	assertSubNavigation(t, s, "/reports/usage", "\u5831\u544a\u5b50\u9078\u55ae", "AI \u7528\u91cf", reportsNav)
	assertSubNavigation(t, s, "/reports/enrollment", "報告子選單", "註冊", reportsNav)
	assertSubNavigation(t, s, "/reports/software", "報告子選單", "軟體清查", reportsNav)
	assertSubNavigation(t, s, "/reports/install", "報告子選單", "安裝狀態", reportsNav)
	assertSubNavigation(t, s, "/reports/updates", "報告子選單", "更新狀態", reportsNav)
	assertSubNavigation(t, s, "/reports/profile", "報告子選單", "發佈與指派", reportsNav)
	assertSubNavigation(t, s, "/audit", "報告子選單", "稽核記錄", reportsNav)
	assertSubNavigation(t, s, "/reports/daily", "報告子選單", "每日報告", reportsNav)
}

func tableCounts(t *testing.T, st *store.Store, tables ...string) map[string]int {
	t.Helper()
	out := make(map[string]int, len(tables))
	for _, table := range tables {
		var count int
		if err := st.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		out[table] = count
	}
	return out
}

func TestEnrollmentPageOwnsFormsAndTailnetCandidateDiscoveryWithoutGETMutation(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "enrolled-node")
	s.SetTailnetStatus(tailnet.Status{
		Available: true,
		Self:      tailnet.Peer{Hostname: "enrolled-node", IP: "100.64.0.1", Online: true},
		Peers: []tailnet.Peer{{
			Hostname: "candidate-node", IP: "100.64.0.77", OS: "linux", Online: true,
		}},
	})
	tables := []string{"machine_registry", "enrollment_tokens", "operator_idempotency", "audit_log"}
	before := tableCounts(t, st, tables...)

	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	page := renderWithCapabilities(t, s, "/machines/enrollment?name=enrolled-node", names)
	for _, want := range []string{
		"<h1>Device enrollment</h1>", `action="/enrollments/preview"`, `value="enrolled-node"`,
		"candidate-node", "100.64.0.77", "Preview the ticket for candidate-node",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("enrollment page missing %q", want)
		}
	}
	if got := strings.Count(page, `action="/enrollments/preview"`); got != 2 {
		t.Errorf("enrollment page has %d preview forms, want blank/prefilled pair", got)
	}
	after := tableCounts(t, st, tables...)
	for _, table := range tables {
		if after[table] != before[table] {
			t.Errorf("GET enrollment mutated %s: before=%d after=%d", table, before[table], after[table])
		}
	}

	viewOnly := renderWithCapabilities(t, s, "/machines/enrollment", operatorauth.CapabilityNames{View: names.View})
	if strings.Contains(viewOnly, `action="/enrollments/preview"`) {
		t.Error("view-only enrollment page did not preserve exact capability boundary")
	}

	dashboard := renderWithCapabilities(t, s, "/", names)
	if strings.Contains(dashboard, `action="/enrollments/preview"`) || strings.Contains(dashboard, "candidate-node") {
		t.Error("Dashboard still owns enrollment forms or candidate detail instead of linking to the dedicated page")
	}
	if !strings.Contains(dashboard, `href="/machines/enrollment"`) {
		t.Error("Dashboard is missing the enrollment CTA")
	}
	machine := renderWithCapabilities(t, s, "/machines/"+id, names)
	misleadingCTA := fmt.Sprintf(`href="/machines/enrollment?name=%s"`, url.QueryEscape("enrolled-node"))
	if strings.Contains(machine, misleadingCTA) || strings.Contains(machine, "開新的 enroll 票") {
		t.Errorf("machine detail advertises unsupported in-place ticket reissue: %s", misleadingCTA)
	}
}
