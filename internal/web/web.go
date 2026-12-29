// Package web 是 Hub 的網頁介面。
//
// 設計規則（docs/SPEC.md §8）：
//
//  1. **文案必須是句子。** 「samplehub1 32 秒前回報」比一顆綠點有用一百倍。
//     一排彩色圓點需要人自己翻譯成意思，而人在早上不會翻譯。
//  2. **每一盞燈都要點得進去看到證據。** 點不進去的燈等於沒有燈。
//  3. **L1 的綠燈只准說「最近有跑完」，不准說「健康」或「成功」。**
//     實測上游 status='ok' 有 64% 的 summary 在描述失敗。
//  4. **沒做到的功能不畫灰按鈕。** 灰按鈕會讓人每次都重新確認一次它還是不能按。
//
// 伺服器端渲染、零 JavaScript build step。這不是偷懶 —— 複雜度的上限是
// 「半夜一個人修得動」，而一個需要 npm install 才能改一行字的儀表板，
// 半夜是修不動的。
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agenthub"
	"github.com/TED-H-com/AI-Intune/internal/chat"
	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/diskreport"
	"github.com/TED-H-com/AI-Intune/internal/helperdist"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/secrets"
	"github.com/TED-H-com/AI-Intune/internal/sessionid"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

//go:embed templates/*.html
var templateFS embed.FS

// TerminalLinks reports whether a machine's agent is attached.
// A nil value means no machine is linked.
type TerminalLinks interface {
	HasLink(machineID string) bool
}

type Server struct {
	joinClientIP              clientip.Resolver
	buildVersion, buildCommit string

	inbound           *chat.Engine
	secretProvider    secrets.SecretProvider
	scheduleAdmission func(http.ResponseWriter, *http.Request) bool
	diskAlertBanner   diskAlertBannerCache
	// drill 讀還原演練的章；nil = 不看。用 SetDrillStampReader 塞。
	drill DrillStampReader
	// dailyReport builds the daily report preview; nil = not available.
	dailyReport         DailyReportReader
	dailyReportSendAt   string
	dailyReportNotifier bool
	// terminalLinks 是機器有沒有連上 agent。nil = 沒有任何一台連著。
	terminalLinks TerminalLinks
	store         *store.Store
	// operator is the canonical human-control read/use-case boundary. HTML is
	// an adapter over the same machine queries used by JSON and the official
	// CLI; it must not grow a second interpretation of fleet state.
	operator *operator.Service
	// artifactOperator is the same canonical service behind operator.  Keeping
	// the narrow port separate lets the HTML adapter be exercised without a
	// live registry; production always installs the concrete operator.Service.
	artifactOperator artifactWebOperator
	// catalogOperator owns Standard Store, profile publication, and exact
	// machine assignment previews/mutations through the same service instance.
	catalogOperator catalogWebOperator
	tmpl            *template.Template
	hubHost         string
	// hubBase is trusted deployment configuration used in generated agent
	// commands. It must never be inferred from the caller-controlled HTTP Host.
	hubBase string
	// artifactsDir 由 Hub 啟動路徑注入；空字串等同尚未 fetch。
	artifactsDir string
	// agentBundles is the immutable bootstrap release owned by the running Hub
	// version: required Linux amd64/arm64, plus a complete Darwin pair when published.
	agentBundles *agentBundleCatalog
	helpers      *helperdist.Catalog
	// tailnet 是名冊的**獨立證人**。名冊是我們自己寫進去的，
	// 所以它答不出「有沒有一台機器存在、而我忘了把它放進名冊」。
	tailnet *tailnet.Cache
	// retentionPolicy is the same validated runtime policy used by the
	// scheduled maintenance loop and the operator JSON boundary.
	retentionPolicy store.RetentionPolicy
	// terminalIdleTimeout and terminalMaxLifetime are the Hub's operator
	// terminal limits, shown on the terminal page. The socket enforces them.
	terminalIdleTimeout time.Duration
	terminalMaxLifetime time.Duration
}

// Default operator terminal limits. The Hub's --terminal-idle-timeout and
// --terminal-max-lifetime fall back to these, and so does a Server that was
// never told otherwise, so the page never shows a zero limit.
const (
	DefaultTerminalIdleTimeout = 30 * time.Minute
	DefaultTerminalMaxLifetime = 12 * time.Hour
)

// parseTemplates parses every page template with the template functions.
func parseTemplates() (*template.Template, error) {
	return template.New("").Funcs(funcs).ParseFS(templateFS, "templates/*.html")
}

func New(s *store.Store, hubHost string) (*Server, error) {
	t, err := parseTemplates()
	if err != nil {
		return nil, err
	}
	cache := tailnet.NewCache()
	op := operator.NewWithTailnet(s, cache)
	return &Server{
		store: s, operator: op, artifactOperator: op, catalogOperator: op, tmpl: t, hubHost: hubHost,
		tailnet: cache, retentionPolicy: store.DefaultRetention(),
		terminalIdleTimeout: DefaultTerminalIdleTimeout, terminalMaxLifetime: DefaultTerminalMaxLifetime,
	}, nil
}

// SetTailnetStatus 釘住 tailnet 那一份答案。**只給測試用。**
// ⚠ 不釘的話，畫面上「名冊之外」那一段的內容取決於跑測試那台機器的
// tailnet 狀態。理由與代價寫在 tailnet.Cache.SetStatus 的註解裡。
func (s *Server) SetTailnetStatus(st tailnet.Status) {
	s.tailnet.SetStatus(st)
	s.SetTailnetCache(s.tailnet)
}

func (s *Server) SetTailnetCache(cache *tailnet.Cache) {
	if cache == nil {
		cache = tailnet.NewCache()
	}
	s.tailnet = cache
	op := operator.NewControlPlane(s.store, s.artifactsDir, cache)
	s.operator, s.artifactOperator, s.catalogOperator = op, op, op
}

// SetArtifactsDir tells both presentation-only artifact views and the
// canonical operator service where Hub-verified deployment material lives.
// Keeping one service instance without the catalog would make HTML preview
// disagree with the JSON/CLI adapters over whether apply is possible.
func (s *Server) SetArtifactsDir(dir string) {
	s.artifactsDir = dir
	op := operator.NewControlPlane(s.store, dir, s.tailnet)
	s.operator = op
	s.artifactOperator = op
	s.catalogOperator = op
}

// SetOperatorService installs the Hub-owned control-plane service after all
// runtime-only backends have been configured on it.
func (s *Server) SetOperatorService(service *operator.Service) {
	if service == nil {
		return
	}
	s.operator, s.artifactOperator, s.catalogOperator = service, service, service
}

func (s *Server) SetPolicyHelpers(c *helperdist.Catalog) { s.helpers = c }

// SetHubBase sets the configured address agents should use to reach this Hub.
// The serve path supplies the same publicBase used by reports.
func (s *Server) SetHubBase(base string) { s.hubBase = strings.TrimRight(base, "/") }

// EnrollmentRefusal is why a Hub whose public URL is base hands out no ticket
// or installer: its agents would refuse base. An empty base carries no URL.
func EnrollmentRefusal(base string) error {
	if base == "" {
		return nil
	}
	return agenthub.CheckPublicURL(base)
}

// SetRetentionPolicy installs the already-validated runtime policy used by
// automatic and operator-initiated maintenance. An invalid policy is rejected
// instead of silently changing what the review page says will be deleted.
func (s *Server) SetRetentionPolicy(policy store.RetentionPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	s.retentionPolicy = policy
	return nil
}

// SetTerminalLimits records the validated limits the Hub enforces so the
// terminal page can state them. Non-positive values keep the defaults.
func (s *Server) SetTerminalLimits(idle, lifetime time.Duration) {
	if idle > 0 {
		s.terminalIdleTimeout = idle
	}
	if lifetime > 0 {
		s.terminalMaxLifetime = lifetime
	}
}

// Keep the console when the origin check rejects a form before its handler runs.
func (s *Server) protectForm(back string, reason localizedText, handler http.HandlerFunc) http.Handler {
	guard := http.NewCrossOriginProtection()
	guard.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		s.renderRequestRefusal(w, r, http.StatusForbidden, back, reason)
	}))
	return guard.Handler(handler)
}

func (s *Server) Routes(mux *http.ServeMux) []string {
	mux.Handle("POST /secrets/test", s.protectForm("/secrets", localized("secrets.refusal.origin"), s.secretTest))
	mux.HandleFunc("GET /secrets", s.secretsPage)
	mux.HandleFunc("GET /v1/operator/secrets", s.secretsPage)
	patterns := []string{
		"GET /{$}",
		"GET /machines",
		"GET /machines/enrollment",
		"GET /downloads/agent/{arch}",
		"GET /machines/lifecycle",
		"GET /machines/configuration",
		"GET /machines/compliance",
		"GET /machines/diagnostics",
		"GET /machines/{id}",
		"GET /jobs",
		"GET /jobs/{id}",
		"GET /apps",
		"GET /deployments",
		"GET /deployments/{id}",
		"GET /updates",
		"GET /reports",
		"GET /reports/changes",
		"GET /reports/tickets",
		"GET /reports/tickets.csv",
		"GET /machines/{id}/timeline",
		"GET /machines/{id}/timeline.csv",
		"GET /apps/artifacts/{id}",
		"GET /apps/artifact-fetches/{id}",
		"GET /settings/tailnet",
		"GET /tenant/maintenance",
		"GET /tenant/maintenance/restore-drills/{id}",
		"GET /tenant/data",
		"GET /machines/{id}/data",
		"GET /machines/{id}/data.csv",
		"GET /reports/enrollment",
		"GET /reports/enrollment.csv",
		"GET /reports/software",
		"GET /reports/software.csv",
		"GET /reports/install",
		"GET /reports/install.csv",
		"GET /reports/profile",
		"GET /reports/profile.csv",
		"POST /preferences/navigation-language",
		"GET /machines/{id}/terminals/{session}",
		"POST /machines/{id}/keyed-installer",
		"GET /ai-policy",
		"GET /ai-policy/roles/{role}",
		"GET /reports/usage",
		"GET /reports/usage.csv",
	}
	mux.HandleFunc(patterns[0], s.dashboard)
	mux.HandleFunc(patterns[1], s.dashboard)
	mux.HandleFunc(patterns[2], s.enrollment)
	mux.HandleFunc(patterns[3], s.downloadAgentBundle)
	mux.HandleFunc(patterns[4], s.lifecycle)
	mux.HandleFunc(patterns[5], s.configuration)
	mux.HandleFunc(patterns[6], s.compliance)
	mux.HandleFunc(patterns[7], s.diagnostics)
	mux.HandleFunc(patterns[8], s.machine)
	mux.HandleFunc(patterns[9], s.jobs)
	mux.HandleFunc(patterns[10], s.job)
	mux.HandleFunc(patterns[11], s.appsSurface)
	mux.HandleFunc(patterns[12], s.deployments)
	mux.HandleFunc(patterns[13], s.deployment)
	mux.HandleFunc(patterns[14], s.updates)
	mux.HandleFunc(patterns[15], s.reports)
	mux.HandleFunc(patterns[16], s.changesPage)
	mux.HandleFunc(patterns[17], s.tickets)
	mux.HandleFunc(patterns[18], s.ticketsCSV)
	mux.HandleFunc(patterns[19], s.machineTimeline)
	mux.HandleFunc(patterns[20], s.machineTimelineCSV)
	mux.HandleFunc(patterns[21], s.artifactDetail)
	mux.HandleFunc(patterns[22], s.artifactFetchOperationDetail)
	mux.HandleFunc(patterns[23], s.tailnetSettings)
	mux.HandleFunc(patterns[24], s.maintenance)
	mux.HandleFunc(patterns[25], s.restoreDrillOperation)
	mux.HandleFunc(patterns[26], s.dataDisclosure)
	mux.HandleFunc(patterns[27], s.machineData)
	mux.HandleFunc(patterns[28], s.machineDataCSV)
	mux.HandleFunc(patterns[29], s.enrollmentReport)
	mux.HandleFunc(patterns[30], s.enrollmentReportCSV)
	mux.HandleFunc(patterns[31], s.softwareReport)
	mux.HandleFunc(patterns[32], s.softwareReportCSV)
	mux.HandleFunc(patterns[33], s.installReport)
	mux.HandleFunc(patterns[34], s.installReportCSV)
	mux.HandleFunc(patterns[35], s.profileReport)
	mux.HandleFunc(patterns[36], s.profileReportCSV)
	mux.HandleFunc(patterns[37], s.setNavigationLanguage)
	mux.HandleFunc(patterns[38], s.terminalDocument)
	mux.HandleFunc(patterns[39], s.downloadKeyedInstaller)
	mux.HandleFunc(patterns[40], s.aiPolicy)
	mux.HandleFunc(patterns[41], s.aiRolePage)
	mux.HandleFunc(patterns[42], s.usageReport)
	mux.HandleFunc(patterns[43], s.usageReportCSV)
	patterns = append(patterns, s.joinRoutes(mux)...)
	patterns = append(patterns, s.checksRoutes(mux)...)
	patterns = append(patterns, s.diskCleanRoutes(mux)...)
	// Mutation routes are POST-only and delegate to the canonical operator service.
	patterns = append(patterns, s.offlineAlertsRoutes(mux)...)
	patterns = append(patterns, s.usageAlertsRoutes(mux)...)
	patterns = append(patterns, s.verifierRoutes(mux)...)
	patterns = append(patterns, s.updateRingRoutes(mux)...)
	patterns = append(patterns, s.updateReportRoutes(mux)...)
	for _, pattern := range []string{"GET /reports/errors", "GET " + errorRecordsPath} {
		mux.HandleFunc(pattern, s.errorReport)
		patterns = append(patterns, pattern)
	}
	mux.HandleFunc("GET "+apiReferencePath, s.apiReference)
	mux.HandleFunc("GET "+networkRequirementsPath, s.networkRequirements)
	patterns = append(patterns, "GET "+apiReferencePath, "GET "+networkRequirementsPath)
	patterns = append(patterns, s.attentionRoutes(mux)...)
	mux.HandleFunc("GET "+dailyReportPath, s.dailyReportPage)
	patterns = append(patterns, "GET "+dailyReportPath)
	return append(append(append(append(append(patterns, append(s.channelRoutes(mux), s.signinRoutes(mux)...)...), "GET /secrets", "GET /v1/operator/secrets", "POST /secrets/test"), s.actionRoutes(mux)...), s.diskOpsRoutes(mux)...), append(append(s.scheduleRoutes(mux), s.loopRoutes(mux)...), append(s.certificateRoutes(mux), append(s.readinessRoutes(mux), append(s.hostProfileRoutes(mux), append(s.diskSetupRoutes(mux), s.executionPolicyRoutes(mux)...)...)...)...)...)...)
}

type maintenancePageView struct {
	Status            operator.RetentionStatus
	Observations      localizedText
	Checkins          localizedText
	Occupancy         localizedText
	Restore           restoreDrillNote
	RestoreOperations store.RestoreDrillListResult
	RestoreActive     bool
	HasBackup         bool
	DiskClean         []store.DiskCleanSummaryView
}

func (s *Server) maintenance(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	status, err := s.operator.RetentionStatus(s.retentionPolicy, now)
	if err != nil {
		s.fail(w, r, "讀取維護狀態失敗", err)
		return
	}
	restoreOperations, err := s.operator.RestoreDrillOperations(5)
	if err != nil {
		s.fail(w, r, "讀取還原演練狀態失敗", err)
		return
	}
	restoreActive := false
	for _, operation := range restoreOperations.Items {
		if operation.State == store.RestoreDrillQueued || operation.State == store.RestoreDrillRunning {
			restoreActive = true
		}
	}
	diskClean, err := s.operator.DiskCleanSummaries(now)
	if err != nil {
		s.fail(w, r, "讀取磁碟清理狀態失敗", err)
		return
	}
	s.render(w, r, "maintenance.html", page{
		Title: "維護", TitleText: localized("maintenance.heading"), Nav: "tenant-maintenance",
		Now: now.Local().Format("2006-01-02 15:04"),
		Maintenance: &maintenancePageView{
			Status: status, Observations: durationText(s.retentionPolicy.Observations),
			Checkins: durationText(s.retentionPolicy.Checkins), Occupancy: durationText(s.retentionPolicy.Occupancy),
			Restore: s.restoreDrill(now), RestoreOperations: restoreOperations, RestoreActive: restoreActive,
			HasBackup: !restoreActive && s.operator.HasRestoreDrillBackup(),
			DiskClean: diskClean,
		},
	})
}

func (s *Server) restoreDrillOperation(w http.ResponseWriter, r *http.Request) {
	operation, err := s.operator.RestoreDrillOperation(r.PathValue("id"))
	if errors.Is(err, store.ErrRestoreDrillNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, "", maintenanceBack, localized("maintenance.drill.not_found"))
		return
	}
	if err != nil {
		s.fail(w, r, "讀取還原演練作業失敗", err)
		return
	}
	s.render(w, r, "maintenance_restore_drill_operation.html", page{
		Title: "還原演練", TitleText: localized("maintenance.drill.heading", short(operation.OperationID, 12)),
		Nav: "tenant-maintenance", Now: time.Now().Local().Format("2006-01-02 15:04"),
		RestoreDrillOperation: &operation,
	})
}

func (s *Server) tailnetSettings(w http.ResponseWriter, r *http.Request) {
	result, err := s.operator.Tailnet(r.Context(), time.Now().UTC())
	if err != nil {
		s.fail(w, r, "讀取 Tailnet 狀態失敗", err)
		return
	}
	s.render(w, r, "tailnet.html", page{
		TitleText: localized("flows.tailnet_page.title"), Nav: "tailnet", Now: time.Now().Local().Format("2006-01-02 15:04"),
		TailnetSettings: &result,
	})
}

// enrollment is the discoverable home for the already-canonical enrollment
// preview/create flow.  The page itself is read-only; its forms still enter
// through feature handlers and the operator service, so moving the UI does not invent
// a second enrollment contract.
func (s *Server) enrollment(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	machines, err := s.operator.ListMachines(now)
	if err != nil {
		s.fail(w, r, "讀取機器名冊失敗", err)
		return
	}
	ov, ok := machines.StoreOverview()
	if !ok {
		s.fail(w, r, "讀取機器名冊失敗", errors.New("operator machine overview bridge unavailable"))
		return
	}
	limit, err := s.operator.EnrollmentLimit(now)
	if err != nil {
		s.fail(w, r, "讀取註冊上限失敗", err)
		return
	}
	s.render(w, r, "enrollment.html", page{
		TitleText:       localized("enrollment.heading"),
		Nav:             "machines-enrollment",
		Now:             now.Local().Format("2006-01-02 15:04"),
		Overview:        ov,
		Tailnet:         s.tailnetResult(r.Context(), ov),
		EnrollmentName:  strings.TrimSpace(r.URL.Query().Get("name")),
		EnrollmentLimit: &limit,
	})
}

// page 是兩個頁面共用的資料袋。用 struct 而不是 map 是為了讓樣板打錯字時
// 在測試裡爆炸，而不是在畫面上安靜地變成空字串 —— 一個安靜消失的欄位，
// 在這個產品裡跟一台安靜消失的機器是同一種 bug。
type page struct {
	ExecutionPolicy           *executionPolicyPage
	OfflineAlerts             *offlineAlertsPage
	UsageAlerts               *usageAlertsPage
	DiskSetup                 *diskSetupPage
	HostProfile               *hostProfilePage
	Join                      *joinView
	Signins                   *signinsPage
	SigninNeeds               int
	StepUp                    *StepUp
	Readiness                 *readinessPage
	BuildVersion, BuildCommit string

	Checks                *checksPage
	ChecksNext            *string
	MachineChecks         []operator.ReadReport
	Schedules             *schedulePage
	DiskAction            *diskActionView
	DiskQuarantine        *diskQuarantineView
	DiskReport            *diskReportView
	DiskGrowth            []store.DiskGrowth
	DiskBanner            *store.DiskAlertBannerCounts
	Attention             *attentionPage
	NeedsAction           int
	NeedsByMachine        deviceFindingCounts
	FindingDecisions      fleetFindingDecisions
	Confirming            displayText
	ItemDecisions         map[string]store.FindingDecision
	Loops                 *loopsPage
	Certificates          *certificatesPage
	DiskAlerts            *diskAlertsPage
	DiskMachine           *diskMachinePage
	MachineDisk           machineDiskStep
	DiskPolicies          *diskPoliciesPage
	DiskPolicyReview      *diskPolicyReviewPage
	DiskApprovals         *diskApprovalsPage
	DiskApprovalReview    *diskApprovalReviewPage
	Title                 string
	TitleText             localizedText // catalog title of a localized page, in place of Title
	Nav                   string
	Now                   string
	Locale                navigationLocaleView
	ReturnTo              string // GET page for the language switch after a form submission.
	Access                accessView
	SubNav                subNavigation
	TailnetSettings       *operator.TailnetOverview
	TailnetIgnorePreview  *operator.TailnetPeerIgnorePreview
	Maintenance           *maintenancePageView
	RetentionPrunePreview *operator.RetentionPrunePreview
	RetentionPruneReason  string
	RestoreDrillPreview   *operator.RestoreDrillPreview
	RestoreDrillReason    string
	RestoreDrillOperation *store.RestoreDrillOperation
	IdempotencyKey        string
	// VerifierAssignmentPreview is the confirmation page for asking a second
	// producer to look at one job. It carries no command, because the Hub does
	// not decide what the verifier measures.
	VerifierAssignmentPreview *verifierAssignmentPreviewView

	// Configuration is Devices > Configuration: the settings every agent is
	// meant to run, beside the settings each one reported running.
	Configuration           *configurationPageView
	SettingPolicyReview     *settingPolicyReviewPage
	SettingAssignmentReview *settingAssignmentReviewPage

	// Compliance is Devices > Compliance: the conditions an operator set,
	// beside what each machine actually reported measuring up to.
	Compliance                 *compliancePageView
	MachineCompliance          *complianceMachineRow
	CompliancePolicyReview     *compliancePolicyReviewPage
	ComplianceAssignmentReview *complianceAssignmentReviewPage

	AIPolicy           *aiPolicyPage
	AIRole             *aiRolePageView
	AIForms            aiPolicyForms
	AIAssignments      []aiAssignmentRow
	AIRoleDocument     aiRoleDocumentView
	AIRoleFiles        []aiFileRow
	AIRoleReview       *aiRoleReviewPage
	AIAssignmentReview *aiAssignmentReviewPage
	AIRestoreReview    *aiRestoreReviewPage
	MachineAIPolicy    *aiPolicyMachineView
	MachineUsage       *machineUsageView

	// Dashboard
	DeviceNames  deviceNames
	Overview     store.Overview
	Dashboard    dashboardStats
	MachineTable dashboardMachineTable
	MachineIndex bool
	MachineList  *machineIndexPageView

	// RevokedCredentials marks the machines whose Agent credential is
	// revoked, for the device rows on the dashboard, device list and
	// diagnostics pages.
	RevokedCredentials map[string]bool

	Headline   []localizedText
	HubInFleet localizedText
	// HubEvents is the Hub's own log for the last 24 hours (restarts, stalled
	// loops, clock jumps). Empty means nothing was recorded, not that nothing
	// happened: the Hub cannot see its own network outage.
	HubEvents operator.FleetHubEventSection
	// RestoreDrill：上一次還原演練。Known=false 是 Hub 沒在看章。
	RestoreDrill restoreDrillNote
	// DeadSignals：已經死掉的證據管線。⚠ 空的不代表證據健康，
	// 只代表那幾條沒抓到問題。畫面上的字必須跟著這樣寫。
	DeadSignals []operator.FleetDeadSignal
	// DoubleAgents：一台機器上不只一個 agent 在回報。
	// ⚠ 跟 DeadSignals 一樣，空的不代表「每台都只有一個」——
	// 舊版 agent 不送 agent_started_at，那些機器上有幾個我們看不出來。
	DoubleAgents []operator.FleetDoubleAgent
	// DeadSignalsUnavailable and DoubleAgentsUnavailable say a check could
	// not be read, so the page says so instead of showing nothing.
	DeadSignalsUnavailable  bool
	DoubleAgentsUnavailable bool
	// DeploymentHeadlines 是 SPEC §8.2 的第四句；卡住的部署先講。
	DeploymentHeadlines []deploymentHeadlineRow
	// Tailnet：名冊 vs tailnet 的對照。⚠ Available=false 的時候，
	// 空的 Unenrolled 意思是「我沒問到」，不是「沒有名冊外的機器」。
	Tailnet tailnet.Result

	// Tools 是工具 × 機器的版本分佈。⚠ 它只講「這個機隊裡誰最新」，
	// 不講「該不該升級」—— 我們沒有上游的版本來源。它跟軟體清查那一頁讀的是
	// 同一份 operator.SoftwareReport，見 software_report.go。
	Tools softwareMatrix

	// 報告
	Reports          *reportIndexView
	DailyReport      *dailyReportView
	MachineTimeline  *machineTimelineView
	DataDisclosure   *dataDisclosureView
	MachineData      *machineDataView
	EnrollmentReport *enrollmentReportView
	SoftwareReport   *softwareReportView
	InstallReport    *installReportView
	ErrorReport      *errorReportView
	UsageReport      *usageReportView
	ShowErrors       bool
	DeviceErrors     *deviceErrorView
	UpdateReport     *updateReportView
	ProfileReport    *profileReportView
	// EnrollmentLimit 是裝置註冊那一頁最上面那一段：這個 Hub 還收不收得下一台。
	EnrollmentLimit *operator.EnrollmentLimitResult
	// EnrollmentLimitReview 只在確認頁上有值。
	EnrollmentLimitReview     *operator.EnrollmentLimitPreview
	EnrollmentLimitReason     string
	Tickets                   *ticketPageView
	Changes                   *changePageView
	Lifecycle                 *lifecyclePageView
	Diagnostics               *diagnosticPageView
	DiagnosticPreview         *diagnosticPreviewView
	DeviceSyncPreview         *deviceSyncPreviewView
	CollectDiagnosticsPreview *collectDiagnosticsPreviewView
	JobDiagnostics            *jobDiagnosticsView
	// APIReference is the operator API page, built from the embedded
	// OpenAPI document; see api_reference.go.
	APIReference *apiReferenceView
	// NetworkRequirements is the firewall page; see network_requirements.go.
	NetworkRequirements *networkRequirementsView

	// 單機頁
	// MachineDetail owns the typed monitor, identity, resource, history and
	// expectation sections.
	OOMKills      []model.OOMKill
	BotJSON       string
	MachineDetail *operator.MachineDetailResult
	Machine       machinePageMachine
	// MachineConnect is the separate typed BFF disclosure for actionable BAT
	// coordinates. It is deliberately absent from MachineDetail JSON.
	MachineConnect *operator.MachineConnectResult
	// MachineActions is the device action catalogue: what this operator can do
	// to this machine right now. View-only operators have no Actions section.
	MachineActions  *machineActionsView
	IdentityPreview *operator.MachineIdentityPreviewResult
	IdentityReason  string
	// TerminalOpen is the 開啟終端 form. It is nil unless that action is
	// available on this render; the session id and request key are minted here.
	TerminalOpen *machineTerminalOpen
	// MachineRenamePreview is populated only on the rename review page.
	MachineRenamePreview *operator.MachineRenamePreviewResult
	MachineRenameReason  string
	// MachineNotesPreview is populated only on the registry-notes review page.
	MachineNotesPreview *operator.MachineNotesPreviewResult
	MachineNotesReason  string
	// AgentCredential is the machine page's Agent credential panel.
	AgentCredential *machineCredentialView
	// AgentCredentialReview is populated only on the credential review page.
	AgentCredentialReview *agentCredentialReview
	// ManagedApps is the device page panel of apps AI-Intune installed;
	// PackageRemovalReview is the review page before removing one.
	ManagedApps          *managedAppsView
	PackageRemovalReview *packageRemovalReview
	// DiskSetupReview is populated only on the disk setup review page.
	DiskSetupReview *diskSetupReview
	// PendingEnrollment comes from the dedicated operator read contract. It is
	// nil only when the registry machine has no unused enrollment ticket; token
	// plaintext and hashes never enter this page model.
	PendingEnrollment *operator.EnrollTokenStatusResult
	EnrollmentTickets map[string]store.PendingEnrollmentTicket
	// MachineEvidence is the bounded typed disclosure for credentials,
	// occupancy, systemd observations and the two free-text sections that no
	// longer travel through StoreDetail.
	MachineEvidence *operator.MachineEvidenceResult
	// MachineJournals is prepared in Go so the template only performs a unit
	// lookup; it never rebuilds evidence relationships from display text.
	MachineJournals         map[string]operator.MachineJournal
	L2NotWired              bool
	Strip                   []Block
	StripTiers              []StripTier
	CheckinWindowText       localizedText
	Schedule                Schedule
	MachineMonitorInterval  time.Duration
	MachineMonitorClockSkew *time.Duration
	LatestMachineCheckin    *operator.MachineCheckin
	Jobs                    []operator.JobSummary
	// MachineIndependent is the recent jobs a verifier in another failure
	// domain reported on or was asked to check.
	MachineIndependent []machineIndependentRow
	// ChannelIdempotencyKey is minted per machine-page render. Resubmitting the
	// same rendered form replays; reloading gets a fresh operator attempt.
	ChannelIdempotencyKey string
	AssignedUser          operator.MachineAssignedUserResult
	AssignedUserDirectory tailnet.UserDirectory
	AssignedUserPreview   *assignedUserPreview
	LifecyclePreview      *lifecyclePreviewView
	// Terminal is set only on the terminal document. The script bytes are
	// typed so html/template emits them unchanged; their CSP hash is the hash
	// of those same bytes.
	Terminal terminalPage

	// 工作單證據頁
	Job     *jobPage
	JobList *jobsPage

	// Phase 4 編排頁。
	DeploymentList          *deploymentsPage
	Deployment              *deploymentPage
	DeploymentCreateReview  *deploymentCreateReview
	DeploymentActionReview  *deploymentActionReview
	Updates                 *updatesPage
	UpdateRings             *updateRingsPage
	UpdateRing              *updateRingPage
	UpdateRingPause         *updateRingPauseView
	UpdateRingSoak          *updateRingSoakView
	Apps                    *appsSurfacePage
	ArtifactDetail          *artifactDetailPage
	ArtifactFetchReview     *artifactFetchReviewPage
	ArtifactFetchOperation  *artifactFetchOperationPage
	CatalogPackageReview    *catalogPackageReviewPage
	CatalogProfileReview    *catalogProfileReviewPage
	CatalogAssignmentReview *catalogAssignmentReviewPage
	CatalogDefaultReview    *catalogDefaultProfilesReviewPage
	CatalogDefaultResult    *catalogDefaultProfilesResultPage

	// Retention 是「這一頁看到的資料往回只到哪裡」。
	//
	// ⚠ 它必須出現在畫面上。一頁只剩 14 天心跳的機器，
	// 看起來跟一台 14 天前才出生的機器一模一樣 ——
	// 而「資料被清掉了」跟「這段時間沒有資料」是完全不同的兩件事。
	Retention retentionNote

	// 動作紀錄
	Channels *channelsView
	BWSState localizedText
	Secrets  []secretStatus
	Audit    *auditPageView
	// Action 只在「按了但沒做成」的那一頁有值。
	Action *actionResult
	// EnrollPreview freezes the exact impact reviewed by the operator and the
	// one request key that the confirmation POST must reuse.
	EnrollPreview *enrollPreviewResult
	// EnrollTokenRevocationPreview freezes the exact pending ticket and makes
	// the non-effects on registry membership and active agent credentials
	// explicit before confirmation.
	EnrollTokenRevocationPreview *enrollTokenRevocationPreviewResult
	// Token 只在剛開完票的那一頁有值。⚠ 它帶著明文 token，
	// 而且只有 fresh create 才能帶；replay 只 render recovery instructions。
	Token *tokenResult

	DiskClean              *diskCleanBoardView
	DiskCleanProfileReview *diskCleanProfileReview
	DiskCleanDryRunReview  *diskCleanDryRunReview
	DiskCleanCanaryReview  *diskCleanCanaryReview
	DiskCleanRolloutReview *diskCleanRolloutReview

	Verifiers              *verifierListView
	Verifier               *verifierDetailView
	VerifierRegisterReview *verifierRegisterReview
	VerifierRevokeReview   *verifierRevokeReview
	// VerifierCredential carries a new verifier's bearer on the one page that
	// shows it; a replay carries none.
	VerifierCredential *verifierCredentialView

	// EnrollmentName is an optional convenience value from a machine-page CTA.
	// It is never a confirmation value: the preview service still validates the
	// submitted display name and the create step freezes its own digest/key.
	EnrollmentName     string
	EnrollmentRefusal  *agenthub.PublicURLRefusal
	HTTPSInstaller     bool
	TailscaleInstaller bool
	LoopbackInstaller  bool
	AgentBundles       []agentBundleView
	AgentInstallers    []agentInstallerView
	// MachineSignins is the device's primary-account rows on Sign-ins, by
	// credential provider.
	MachineSignins map[string]store.SigninHost
	// MachineToolsBehind maps each tool the device runs behind the fleet's
	// newest version to that version.
	MachineToolsBehind map[string]string
}

type machinePageMachine struct {
	MachineID         string
	DisplayName       string
	Channel           string
	ChannelRevision   int64
	LifecycleRevision int64
	RetiredAt         *time.Time
}

func machinePageMachineFrom(detail operator.MachineDetailResult,
	lifecycle operator.MachineLifecycleReadResult,
) (machinePageMachine, error) {
	if detail.Item.MachineID == "" || lifecycle.MachineID != detail.Item.MachineID ||
		lifecycle.LifecycleRevision < 0 || lifecycle.ChannelRevision < 0 {
		return machinePageMachine{}, errors.New("machine page registry projections are inconsistent")
	}
	return machinePageMachine{
		MachineID: detail.Item.MachineID, DisplayName: detail.Item.DisplayName,
		Channel: lifecycle.Channel, ChannelRevision: lifecycle.ChannelRevision,
		LifecycleRevision: lifecycle.LifecycleRevision, RetiredAt: lifecycle.RetiredAt,
	}, nil
}

type mfaEnforcementDisabledKey struct{}

// WithMFAEnforcementDisabled marks a validated local session for the UI warning.
func WithMFAEnforcementDisabled(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), mfaEnforcementDisabledKey{}, true))
}

type accessView struct {
	SessionMFAWindow       bool
	MFAEnforcementDisabled bool
	LocalSession           bool
	Known                  bool
	Login                  string
	Device                 string
	Subject                string
	Permissions            string
	PermissionLabels       []localizedText
	CanView                bool
	CanOperate             bool
	CanAdmin               bool
}

func accessFromRequest(r *http.Request) accessView {
	if r == nil {
		return accessView{}
	}
	principal, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok {
		return accessView{}
	}
	return accessView{
		MFAEnforcementDisabled: r.Context().Value(mfaEnforcementDisabledKey{}) == true && principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession,
		SessionMFAWindow:       principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession && r.Context().Value(mfaEnforcementDisabledKey{}) != true,
		LocalSession:           principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession,
		Known:                  true, Login: principal.TailnetUserLogin, Device: principal.DeviceName,
		Subject: principal.StableSubject(), Permissions: principal.PermissionLabel(),
		PermissionLabels: permissionLabels(principal),
		CanView:          principal.Has(operatorauth.View), CanOperate: principal.Has(operatorauth.Operate),
		CanAdmin: principal.Has(operatorauth.Admin),
	}
}

// permissionLabels names each permission the principal holds, in the order
// View, Operate, Admin. They are separate grants, not ranks, so the header
// lists every one instead of naming a single role.
func permissionLabels(principal operatorauth.Principal) []localizedText {
	var labels []localizedText
	for _, permission := range []struct {
		grant operatorauth.Permission
		id    string
	}{
		{operatorauth.View, "shell.permission.view"},
		{operatorauth.Operate, "shell.permission.operate"},
		{operatorauth.Admin, "shell.permission.admin"},
	} {
		if principal.Has(permission.grant) {
			labels = append(labels, localized(permission.id))
		}
	}
	if len(labels) == 0 {
		labels = append(labels, localized("shell.permission.none"))
	}
	return labels
}

// dashboardStats 是總覽第一屏的 rollup。模板只呈現，不從敘述句反推數字。
// Reporting 只看 Hub 是否仍持有 freshness window 內的心跳。尤其不能只看
// identity_conflict state：identity hint 是歷史證據，衝突可以比最後心跳活得更久。
// Attention 只算分母內且不是 Online 的機器；分母是全部未退役名冊列。
type dashboardStats struct {
	Expected          int
	Reporting         int
	Attention         int
	Findings          int
	ActiveDeployments int
	StuckDeployments  int
	DeploymentsKnown  bool
}

// dashboardMachineTable 是總覽名冊表格自己的 view。它只縮小表格列，絕不改
// Overview；KPI、headline、findings 因而仍以完整且各自明定的 scope 計算。
type dashboardMachineTable struct {
	Filter      string
	FilterLabel localizedText
	Rows        []store.MachineRow
}

func buildDashboardMachineTable(ov store.Overview, filter string) dashboardMachineTable {
	table := dashboardMachineTable{Rows: ov.Machines}
	var include func(store.MachineRow) bool
	switch filter {
	case "managed":
		table.Filter, table.FilterLabel = filter, localized("dashboard.filter.managed")
		include = func(machine store.MachineRow) bool { return machine.InDenominator() }
	case "reporting":
		table.Filter, table.FilterLabel = filter, localized("dashboard.kpi.reporting")
		include = func(machine store.MachineRow) bool {
			return machine.InDenominator() && state.IsReportingAt(machine.Facts, ov.Now)
		}
	case "attention":
		table.Filter, table.FilterLabel = filter, localized("dashboard.kpi.attention")
		include = func(machine store.MachineRow) bool {
			return machine.InDenominator() && machine.State != state.Online
		}
	default:
		return table
	}

	table.Rows = make([]store.MachineRow, 0, len(ov.Machines))
	for _, machine := range ov.Machines {
		if include(machine) {
			table.Rows = append(table.Rows, machine)
		}
	}
	return table
}

func buildDashboardStats(ov store.Overview, deployments []store.DeploymentView, deploymentsKnown bool) dashboardStats {
	stats := dashboardStats{
		Expected:         ov.Expected,
		Reporting:        ov.ReportingCount(),
		Findings:         len(ov.Findings),
		DeploymentsKnown: deploymentsKnown,
	}
	for _, machine := range ov.Machines {
		if !machine.InDenominator() {
			continue
		}
		if machine.State != state.Online {
			stats.Attention++
		}
	}
	for _, deployment := range deployments {
		if deployment.State == store.DeploymentFinished {
			continue
		}
		stats.ActiveDeployments++
		if deployment.State == store.DeploymentPaused || deployment.Stuck > 0 {
			stats.StuckDeployments++
		}
	}
	return stats
}

// Schedule 是「下一次心跳該什麼時候到、幾點會被判失聯」。
//
// ⚠ 這一區是看著一次失聯演練加上去的，理由值得寫下來：
//
// 演練跑到一半我去看畫面，Hub 說 Degraded，而我知道那台的 agent 已經停了。
// 看起來就是「機器死了但 Hub 沒發現」—— 正是這個產品要修的那個 bug。
// 我開始查資料庫、懷疑時區。實際上只是還沒到 210 秒的門檻。
//
// **一個有寬限期的判定，在寬限期內看起來跟壞掉一模一樣。** 只寫「現在是
// Degraded」的畫面，會讓每一個在寬限期內看它的人得出跟我一樣的錯誤結論。
// 所以要把門檻的時間點畫出來 —— 讓人能分辨「還沒到」跟「不會到」。
type Schedule struct {
	// Known 為 false 代表這台從來沒報到過，沒有「下一次」可言。
	Known bool
	// DueAt 是下一次心跳最晚該到的時間（含 agent 的抖動）；Overdue 代表它已經遲到了。
	DueAt   time.Time
	Overdue bool
	// UnreachableAt 是「再沒消息就判失聯」的那一刻。
	UnreachableAt time.Time
	// Countdown 用人話講還剩多久，或已經超過多久。
	Countdown localizedText
}

// scheduleOfMachineMonitor takes the unreachable time from the monitor, which
// the Hub computes with the same deadline as its verdict.
func scheduleOfMachineMonitor(m operator.MachineMonitor, now time.Time) Schedule {
	if !m.EverCheckedIn || m.LastCheckinReceivedAt == nil || m.UnreachableAt == nil {
		return Schedule{}
	}
	interval := time.Duration(m.CheckinIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = state.CheckinInterval
	}
	deadline := *m.UnreachableAt
	due := state.CheckinDueByDeadline(deadline, interval)

	s := Schedule{Known: true, DueAt: due, UnreachableAt: deadline, Overdue: now.After(due)}
	switch {
	case now.After(deadline):
		s.Countdown = localized("machine.checkin.countdown_passed", durationText(now.Sub(deadline)))
	default:
		// ⚠ 「%s沒消息」不是「%s 沒消息」。HumanDur 回傳的是「3 分鐘」，
		// 後面再補一個空格就變成「再 3 分鐘 沒消息」—— 兩個中文字中間夾一個
		// 半形空格。這個 bug 在 state.go 修過一次，換一層又重演了一次，
		// 所以下面那支 TestNoStraySpaceBetweenChineseChars 掃的是整頁輸出，
		// 不是逐條字串比對。
		s.Countdown = localized("machine.checkin.countdown", durationText(deadline.Sub(now)))
	}
	return s
}

// ---------------------------------------------------------------- dashboard

// retentionNote 是清舊資料這件事在畫面上的樣子。
//
// ⚠ 它的三種狀態要講三句不一樣的話，而且**沒有一句是空白**：
//
//	沒清過        → 「這裡看到的就是全部」（一句好消息，但要講出來才算）
//	清過          → 「更早的已經清掉了」（那個最舊的日期不是出生日）
//	讀不到紀錄    → 「不知道清過沒有」（不准當成沒清過）
//
// 第三種是最容易寫錯的：把「讀不到」跟「沒清過」合成同一個 zero value，
// 畫面就會說「這裡看到的就是全部」—— 一句技術上沒根據、而且會誤導人的話。
type retentionNote struct {
	// Known=false 代表讀不到清理紀錄，不是「沒清過」。
	Known bool
	// EverRun 只在 Known 時有意義。
	EverRun   bool
	LastPrune time.Time
	Rows      int64

	// Oldest 是這台機器身上最舊的一筆觀測（只有單機頁會填）。
	Oldest    time.Time
	HasOldest bool
}

// restoreDrillNote 是總覽最下面那一句「上一次還原演練」。
type restoreDrillNote struct {
	Known   bool // Hub 有在看章
	Done    bool // 章存在
	At      time.Time
	Overdue bool // 超過 90 天
	Days    int
	// HasBackup says the Hub has a backup to drill; read only while no drill
	// is on record, where it decides the next step.
	HasBackup bool
}

// DrillStampReader 讓 main 把「讀章」塞進來；web 刻意不知道章長什麼樣、放在哪。
// nil = 不看（測試、或沒設定），畫面上會說「不知道」而不是「沒做過」。
type DrillStampReader func() (time.Time, bool)

// SetDrillStampReader 由 main 在起 Hub 的時候呼叫。
func (s *Server) SetDrillStampReader(f DrillStampReader) { s.drill = f }

// SetTerminalLinks installs the live agent attachment check.
// A nil value means no machine is linked.
func (s *Server) SetTerminalLinks(links TerminalLinks) { s.terminalLinks = links }

func (s *Server) restoreDrill(now time.Time) restoreDrillNote {
	n := restoreDrillNote{}
	if s.drill == nil {
		return n
	}
	n.Known = true
	at, ok := s.drill()
	if !ok {
		n.HasBackup = s.operator.HasRestoreDrillBackup()
		return n
	}
	n.Done, n.At = true, at
	n.Days = int(now.Sub(at).Hours() / 24)
	n.Overdue = now.Sub(at) > 90*24*time.Hour
	return n
}

func (s *Server) retentionNote(machineID string) retentionNote {
	n := retentionNote{}
	at, rows, ok, err := s.store.LastPrune()
	if err != nil {
		// ⚠ 讀不到就讓它保持 Known=false。這裡**不可以**回一個
		// 「沒清過」的樂觀預設值 —— 那會讓畫面替我們保證一件沒問過的事。
		log.Printf("retention status unavailable：%v", err)
		return n
	}
	n.Known, n.EverRun, n.LastPrune, n.Rows = true, ok, at, rows
	if machineID != "" {
		if oldest, has, err := s.store.OldestObservation(machineID); err == nil {
			n.Oldest, n.HasOldest = oldest, has
		}
	}
	return n
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := s.store.Now().UTC()
	machineRequest := operator.MachineListRequest{}
	var err error
	if r.URL.Path == "/machines" {
		machineRequest, err = parseMachineIndexRequest(r)
		if err != nil {
			s.renderQueryRefusal(w, r, http.StatusBadRequest, machineIndexRefusal(r))
			return
		}
	}
	var machines operator.MachineListResult
	if r.URL.Path == "/machines" {
		machines, err = s.operator.ListMachinesPage(machineRequest, now)
	} else {
		machines, err = s.operator.ListMachines(now)
	}
	if err != nil {
		s.fail(w, r, "讀取機隊狀態失敗", err)
		return
	}
	ov, ok := machines.StoreOverview()
	if !ok {
		s.fail(w, r, "讀取機隊狀態失敗", errors.New("operator machine overview bridge unavailable"))
		return
	}
	tickets, err := s.store.PendingEnrollmentTickets(now)
	if err != nil {
		s.fail(w, r, "Read pending enrollment tickets", err)
		return
	}
	revoked, err := s.store.RevokedAgentCredentials()
	if err != nil {
		s.fail(w, r, "Read revoked Agent credentials", err)
		return
	}
	names := make(deviceNames)
	displayNames := machineDisplayNameProjection(ov)
	// The evidence checks and the Hub's own log come from the same fleet
	// health read as the operator API and CLI. A section that cannot be read
	// is logged by the service and shows as unavailable, so the dashboard
	// still opens: not seeing the fleet is worse than not seeing a check.
	health, err := s.operator.FleetHealth(now)
	if err != nil {
		log.Printf("fleet health read failed (overview displays normally): %v", err)
	}
	deploymentViews, err := s.store.ListDeployments(now)
	var deploymentLines []deploymentHeadlineRow
	deploymentsKnown := err == nil
	if err != nil {
		log.Printf("failed to read deployment ledger (overview displays normally): %v", err)
		deploymentLines = []deploymentHeadlineRow{{Text: localized("dashboard.deployments.unavailable"), Unknown: true}}
	} else {
		deploymentViews = projectDeploymentDisplayNames(deploymentViews, displayNames)
		deploymentLines = names.deploymentHeadlineRows(deploymentViews)
	}

	nav := "dashboard"
	title := localized("dashboard.title")
	machineIndex := false
	if r.URL.Path == "/machines" {
		nav = "machines"
		title = localized("dashboard.devices.heading")
		machineIndex = true
	}
	findings, byMachine, decided, err := s.store.DashboardFindingCounts(now, ov.Machines)
	if err != nil {
		s.fail(w, r, "Read finding count", err)
		return
	}
	data := page{
		DeviceNames:             names,
		NeedsAction:             findings.NeedsAction,
		NeedsByMachine:          byMachine,
		FindingDecisions:        fleetFindingDecisions(decided),
		Confirming:              confirmingNotice(findings),
		EnrollmentTickets:       tickets,
		TitleText:               title,
		Nav:                     nav,
		Now:                     now.Local().Format("2006-01-02 15:04"),
		Overview:                ov,
		Dashboard:               buildDashboardStats(ov, deploymentViews, deploymentsKnown),
		MachineTable:            buildDashboardMachineTable(ov, r.URL.Query().Get("machines")),
		MachineIndex:            machineIndex,
		MachineList:             buildMachineIndexPage(machineRequest, machines),
		RevokedCredentials:      revoked,
		Headline:                names.headline(ov, s.readSignins(), fleetFindingDecisions(decided)),
		HubInFleet:              names.hubInFleet(ov, s.hubHost),
		HubEvents:               health.HubEvents,
		RestoreDrill:            s.restoreDrill(now),
		DeadSignals:             health.DeadSignals.Items,
		DoubleAgents:            health.DoubleAgents.Items,
		DeadSignalsUnavailable:  !health.DeadSignals.Available,
		DoubleAgentsUnavailable: !health.DoubleAgents.Available,
		DeploymentHeadlines:     deploymentLines,
		Tailnet:                 s.tailnetResult(r.Context(), ov),
		Retention:               s.retentionNote(""),
		Tools:                   s.softwareMatrix(now),
	}
	data.Tools.DriftLines, data.Tools.DriftMore = names.toolDrift(data.Tools)
	data.collectDashboardNames()
	s.render(w, r, "dashboard.html", data)
}

// tailnetResult 拿 tailnet 當名冊的第二個來源。
//
// ⚠ 這裡任何一步失敗，都必須讓結果變成「不知道」而不是「沒事」。
// 一個空的、乾淨的、沒有壞消息的答案，第一個要懷疑的是有沒有問對地方（§5.9）。
func (s *Server) tailnetResult(ctx context.Context, ov store.Overview) tailnet.Result {
	roster, err := s.store.RosterForTailnet()
	if err != nil {
		return tailnet.Result{Unavailable: "cannot read the device registry: " + err.Error()}
	}
	ignored, err := s.store.IgnoredPeers()
	if err != nil {
		return tailnet.Result{Unavailable: "cannot read the ignored peer list: " + err.Error()}
	}
	// silent：Hub 這邊收不到心跳的機器。tailnet 說它 online 的話，
	// 「機器死了」就要改口成「機器活著，是 agent 沒在報」——
	// 這兩件事下一步要做的完全不同。
	silent := map[string]bool{}
	for _, m := range ov.Machines {
		if m.State == state.Unreachable || m.State == state.NeverReported {
			silent[m.MachineID] = true
		}
	}
	result := tailnet.Reconcile(s.tailnet.Get(ctx), roster, ignored, silent)
	return projectTailnetDisplayNames(result, machineDisplayNameProjection(ov))
}

// headline 產生第一屏那幾句話。
//
// ⚠ 它刻意回傳「句子」而不是一包數字。第一屏不是一排圓點，
// 是幾句你不必翻譯就懂的話。
func (names deviceNames) headline(ov store.Overview, signins signinRead, decisions fleetFindingDecisions) []localizedText {
	var out []localizedText
	counts := ov.DenominatorCounts()

	// 第一句永遠是分母。名冊有 5 台、只有 4 台報到，那 1 台要出現在這句話裡。
	//
	// ⚠ 新鮮的身分衝突心跳算在「正在回報」裡；歷史衝突本身不能替過期
	// 心跳續命。identity hint 是 durable evidence，reporting 是 freshness fact。
	//
	// 這是實機演練改的。原本它跟 Unreachable / NeverReported 歸在一起，於是畫面寫
	// 「名冊上 3 台，0 台正在回報」，而同一頁的表格裡那台衝突的機器寫著
	// 「36 秒前」。它明明在講話 —— 衝突的意思不是「它沒回報」，而是
	// 「它有回報，但你不知道那些回報來自哪一台實體機器」。
	//
	// 第一屏跟它下面的表格自相矛盾，人就會停止相信第一屏。那是 §5.2 修過的
	// 同一個 bug，只是換了一個狀態再犯一次。
	conflicts := counts[state.IdentityConflict]
	reported := ov.ReportingCount()
	var missing localizedList
	for _, st := range []state.State{state.Unreachable, state.NeverReported} {
		if n := counts[st]; n > 0 {
			missing = append(missing, localized(headlineMissingIDs[st], n))
		}
	}
	if len(missing) > 0 {
		out = append(out, localized("dashboard.headline.registry_missing", ov.Expected, reported, missing))
	} else {
		out = append(out, localized("dashboard.headline.registry", ov.Expected, reported))
	}

	// 身分衝突自己一句。它是最嚴重的狀態，而且它的意思不是一般人猜得到的：
	// 「有回報」跟「知道是誰在回報」是兩件事，而一個只會數台數的第一屏
	// 沒辦法表達這個差別。
	//
	// ⚠ 兩個分支各自寫完整的句子，不要用字串拼一半。機器名是拉丁字母，
	// 中文跟拉丁字之間的空格規則沒辦法靠拼接維持，只能靠寫完整句子。
	if conflicts == 1 {
		// 只有一台就點名。「其中 1 台」逼人自己去表格裡找是哪一台，
		// 而第一屏的工作正是讓人不必找。
		var name dashboardMention
		for _, m := range ov.Machines {
			if m.InDenominator() && m.State == state.IdentityConflict {
				name = names.mention(m.DisplayName, m.MachineID)
				break
			}
		}
		out = append(out, localized("dashboard.headline.conflict_one", name))
	} else if conflicts > 1 {
		out = append(out, localized("dashboard.headline.conflict_many", conflicts))
	}

	// 第二句：最該看的那台是誰、為什麼。Machines 已經照嚴重度排好。
	//
	// ⚠ 只有在「最嚴重的那個狀態就它一台」時才點名。四台都是「從未報到」的時候
	// 寫「最該看的是 sampleagent1」是誤導 —— 那個名字是照字母排序挑的，不是因為它
	// 比較嚴重。而且第一句已經說了「4 台從未報到」，再點一個名字只是把讀者的
	// 注意力從四台縮到一台。
	//
	// ⚠ 接的字用「：」不用「 —— 」，因為 Reason 自己就常常含有破折號，
	// 兩個疊在一起會變成「最該看的是 sampleagent1 —— 從未報到 —— 它在名冊上…」。
	//
	// ⚠ 身分衝突跳過 —— 上面已經有一句專門講它了，再點一次名只是把同一件事
	// 說兩遍，而第一屏的行數是這個產品最貴的資源。
	//
	// 每一條問題都已確認或延後處理的機器不點名：點名的是第一台還有問題沒人
	// 決定的機器（沒有問題可決定的也算），理由用它最嚴重、還沒決定的那條。
	var worst store.MachineRow
	var reason judgeText
	hasWorst, decided := false, 0
	for _, machine := range ov.Machines {
		if !machine.InDenominator() || machine.State == state.Online || machine.State == state.IdentityConflict {
			continue
		}
		next, undecided, open := decisions.nextUndecided(machine)
		if open && !undecided {
			decided++
			continue
		}
		worst, hasWorst, reason = machine, true, judgeReasonText(machine)
		if undecided {
			reason = findingText(next)
		}
		break
	}
	switch {
	case hasWorst && counts[worst.State] == 1:
		out = append(out, localized("dashboard.headline.worst", names.mention(worst.DisplayName, worst.MachineID), reason))
	case hasWorst && worst.State == state.Degraded:
		// 降級沒有出現在第一句的清單裡，所以這裡要講出來。
		out = append(out, localized("dashboard.headline.degraded",
			counts[worst.State], names.mention(worst.DisplayName, worst.MachineID), reason))
	case !hasWorst && decided > 0:
		out = append(out, localized("dashboard.headline.decided", decided))
	}

	// 第三句：登入。點名的裝置跟 Sign-ins 的計數、clawctl-hub signins 的那一行
	// 用同一條規則（store.SigninHost.NeedsSignin），三個畫面的數字才會一樣。
	if signins.Err != nil {
		out = append(out, localized("signins.refusal.unavailable"))
	} else {
		var expired localizedList
		for _, m := range ov.Machines {
			if m.InDenominator() && signins.Needs[m.MachineID] {
				expired = append(expired, names.link(m.DisplayName, m.MachineID, "/signins"))
			}
		}
		if len(expired) > 0 {
			out = append(out, localized("dashboard.headline.sign_in_again", expired))
		}
	}

	if len(out) == 1 {
		switch {
		case ov.Expected == 0:
			out = append(out, localized("dashboard.headline.empty"))

		case reported == ov.Expected && len(ov.Findings) > 0:
			// ⚠ 有 advisory 的時候不准說「沒事」。
			//
			// 這一條是看著真機的畫面改的：第一屏寫「沒有需要處理的事」，
			// 同一頁下面卻列著兩條發現 —— 那就是在同一個畫面上自打嘴巴，
			// 而人會相信上面那句，因為它比較大。advisory 的意思是
			// 「不影響狀態」，不是「不存在」。把 unknown 洗成綠燈是這個
			// 專案最想避免的事，第一屏尤其不能帶頭洗。
			out = append(out, localized("dashboard.headline.findings", len(ov.Findings)))

		case reported == ov.Expected:
			// ⚠ 措辭：「都在回報」，不是「一切正常」。
			// 我們知道它們在講話，不知道它們講的內容對不對。
			out = append(out, localized("dashboard.headline.no_findings"))
		}
	}
	return out
}

var headlineMissingIDs = map[state.State]string{
	state.Unreachable:   "dashboard.headline.unreachable",
	state.NeverReported: "dashboard.headline.never_reported",
}

// hubInFleet 回答「Hub 是不是裝在它自己管的機器上」。
// 是的話 Dashboard 要常駐警告：那台死掉時你會同時失去服務與知情能力。
func (names deviceNames) hubInFleet(ov store.Overview, hubHost string) localizedText {
	if hubHost == "" {
		return localizedText{}
	}
	for _, m := range ov.Machines {
		if m.InDenominator() && (m.Hostname == hubHost || m.DisplayName == hubHost) {
			return localized("dashboard.hub_in_fleet", names.mention(m.DisplayName, m.MachineID))
		}
	}
	return localizedText{}
}

// ---------------------------------------------------------------- 單機頁

func (s *Server) machine(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("view") == "bot" {
		result, err := s.operator.MachineSafe(r.PathValue("id"), time.Now().UTC())
		if err != nil {
			s.renderRefusal(w, r, http.StatusNotFound, "", "/machines", localized("action.refusal.machine_not_found"))
			return
		}
		raw, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			s.fail(w, r, "Unable to render bot view", err)
			return
		}
		s.render(w, r, "machine_bot.html", page{Title: "Bot view", TitleText: localized("bot.heading"), Nav: "machines-detail", Machine: machinePageMachine{MachineID: r.PathValue("id")}, BotJSON: string(raw)})
		return
	}

	now := s.store.Now().UTC()
	machine, err := s.operator.MachineDetail(r.PathValue("id"), now)
	if err != nil {
		s.renderRefusal(w, r, http.StatusNotFound, "", "/machines", localized("action.refusal.machine_not_found"))
		return
	}
	connect, err := s.operator.MachineConnect(machine)
	if err != nil {
		s.fail(w, r, "讀取 BAT 連線座標失敗", err)
		return
	}
	lifecycle, err := s.operator.MachineLifecycle(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "讀取機器生命週期失敗", err)
		return
	}
	machineView, err := machinePageMachineFrom(machine, lifecycle)
	if err != nil {
		s.fail(w, r, "讀取機器名冊欄位失敗", err)
		return
	}
	// Detail and evidence share one evaluation cutoff, but this composition is
	// not one cross-query atomic snapshot. Each typed result keeps its own
	// disclosure boundary.
	evidence, err := s.operator.MachineEvidence(operator.MachineEvidenceRequest{
		MachineID: machine.Item.MachineID,
	}, now)
	if err != nil {
		s.fail(w, r, "讀取機器文字證據失敗", err)
		return
	}
	var pendingEnrollment *operator.EnrollTokenStatusResult
	var tickets map[string]store.PendingEnrollmentTicket
	pending, err := s.operator.PendingEnrollToken(machine.Item.MachineID)
	switch {
	case err == nil:
		pendingEnrollment = &pending
		tickets = map[string]store.PendingEnrollmentTicket{
			machine.Item.MachineID: {Pending: 1, NewestExpired: pending.TokenExpired},
		}
	case errors.Is(err, store.ErrEnrollTokenNotPending):
		// No unused ticket is the normal state after enrollment or revocation.
	default:
		s.fail(w, r, "讀取 pending 註冊票證失敗", err)
		return
	}
	journals := make(map[string]operator.MachineJournal, len(evidence.Journals.Items))
	for _, journal := range evidence.Journals.Items {
		journals[journal.Unit.Text] = journal
	}
	jobList, err := s.operator.ListJobs(operator.JobListRequest{
		MachineID: machine.Item.MachineID,
		Limit:     10,
	}, now)
	if err != nil {
		s.fail(w, r, "讀取機器工作單失敗", err)
		return
	}
	independent := s.machineIndependentRows(jobList.Items, now)
	access := accessFromRequest(r)
	assignedUser, err := s.operator.MachineAssignedUser(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "讀取指派使用者失敗", err)
		return
	}
	principal, _ := operatorauth.PrincipalFromContext(r.Context())
	grant := access.machineActionGrant()
	catalogue, err := s.operator.MachineActions(operator.MachineActionsRequest{
		Detail: machine, Connect: connect, Lifecycle: lifecycle,
		Granted:               grant,
		OperatorTailnetUserID: principal.TailnetUserID,
		AssignedUserID:        assignedUser.UserID,
		TerminalLinked:        s.terminalLinks != nil && s.terminalLinks.HasLink(machine.Item.MachineID),
	})
	if err != nil {
		s.fail(w, r, "讀取裝置動作目錄失敗", err)
		return
	}
	assignedUser.UserLogin = assignedUserName(assignedUser.UserID, assignedUser.UserLogin)
	directory := s.assignedUserDirectoryForRequest(r, s.tailnet.Get(r.Context()))
	channelKey, err := operator.NewIdempotencyKey("web-machine-channel")
	if err != nil {
		s.fail(w, r, "產生通道表單請求 key 失敗", err)
		return
	}
	actions := machineActionsViewFrom(catalogue, grant)
	var terminalOpen *machineTerminalOpen
	if action := actions.Form(operator.MachineActionOpenTerminal); action != nil {
		terminalKey, keyErr := operator.NewIdempotencyKey("web-machine-terminal")
		if keyErr != nil {
			s.fail(w, r, "產生終端表單請求 key 失敗", keyErr)
			return
		}
		terminalOpen = &machineTerminalOpen{
			Effect: action.EffectText, SessionID: sessionid.New(), IdempotencyKey: terminalKey,
		}
	}
	monitorInterval := time.Duration(machine.Monitor.CheckinIntervalSeconds) * time.Second
	var monitorClockSkew *time.Duration
	if machine.Monitor.ClockSkewSeconds != nil {
		value := time.Duration(*machine.Monitor.ClockSkewSeconds) * time.Second
		monitorClockSkew = &value
	}
	var latestMachineCheckin *operator.MachineCheckin
	if count := len(machine.Checkins.Items); count > 0 {
		value := machine.Checkins.Items[count-1]
		latestMachineCheckin = &value
	}
	growth, err := s.operator.DiskGrowthRead(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "disk growth", err)
		return
	}
	loopItems, err := s.store.LoopEpisodes(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Unable to load loop episodes", err)
		return
	}
	loops, err := loopsView(r, store.LoopPolicy{}, loopItems, machine.Item.MachineID, false)
	if err != nil {
		s.fail(w, r, "Unable to load loop episodes", err)
		return
	}
	oomKills, err := s.operator.MachineOOMKills(machine.Item.MachineID, now)
	if err != nil {
		s.fail(w, r, "Read OOM evidence", err)
		return
	}
	checklist, err := s.operator.HostChecklist(machine.Item.MachineID, now)
	if err != nil {
		s.fail(w, r, "Unable to load readiness", err)
		return
	}
	disks, err := s.store.MachineDisks(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Unable to load disks", err)
		return
	}
	owner := ""
	if checklist.Facts != nil {
		owner = checklist.Facts.ServiceUser
	}
	principal, _ = operatorauth.PrincipalFromContext(r.Context())
	checks, err := s.operator.MachineReadReports(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Read checks", err)
		return
	}
	policy, err := s.operator.MachineExecutionPolicy(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Read machine profile", err)
		return
	}
	monitorOnly := policy.Mode != "managed"
	credential, err := s.operator.AgentCredential(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Read Agent credential", err)
		return
	}
	managed, err := s.store.MachineManagedPackages(machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Read apps AI-Intune installed", err)
		return
	}
	diskSetup := &diskSetupPage{Machine: machine.Item.MachineID, Inventory: disks, Manage: principal.Has(operatorauth.Admin) && !monitorOnly, Owner: owner, Keys: map[string]string{}}
	if diskSetup.Manage {
		for _, j := range disks.Jobs {
			if j.State != "pending" {
				continue
			}
			if diskSetup.Keys[j.Job.ID], err = operator.NewIdempotencyKey("web-disk-setup-cancel"); err != nil {
				s.fail(w, r, "Read disk setup", err)
				return
			}
		}
	}
	readiness, err := readinessView(principal.Has(operatorauth.Admin), []store.HostChecklist{checklist})
	if err != nil {
		s.fail(w, r, "Read host readiness", err)
		return
	}
	_, decisions, err := s.store.OpenFindingSummary(now, machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Read decisions", err)
		return
	}
	cleanup, err := s.diskCleanupAvailable(r, machine.Item.MachineID)
	if err != nil {
		s.fail(w, r, "Read disk capability", err)
		return
	}
	signins, err := s.operator.MachineSignins(machine.Item.MachineID)
	if err != nil {
		log.Printf("failed to read sign-ins (device page displays normally): %v", err)
	}
	var deviceCompliance *complianceMachineRow
	var deviceAI *aiPolicyMachineView
	if machineView.RetiredAt == nil {
		state, err := s.operator.MachineCompliance(machine.Item.MachineID)
		if err != nil {
			s.fail(w, r, "Read device compliance", err)
			return
		}
		if state.PolicyID != "" {
			row := complianceRowView(state)
			deviceCompliance = &row
		}
		report, err := s.operator.AIPolicyReport(machine.Item.MachineID)
		if err != nil {
			s.fail(w, r, "Read device AI policy", err)
			return
		}
		if len(report.Machines) == 1 {
			row := aiMachineView(report.Machines[0])
			if err := s.aiRestoreRows(&row, access.CanAdmin); err != nil {
				s.fail(w, r, "Read device file restores", err)
				return
			}
			if access.CanAdmin {
				list, err := s.operator.AIRoles()
				if err != nil {
					s.fail(w, r, "Read device AI policy", err)
					return
				}
				if list.Signing.State == "configured" {
					row.Choices = aiChoices(list.Roles)
					if needsHelperInstall(report.Machines[0]) {
						if d, err := s.operator.AIHelperInstall(row.MachineID, s.hubBase, s.helpers, now); err == nil {
							row.Install = &d
						}
					}
				}
			}
			deviceAI = &row
		}
	}
	var deviceUsage *machineUsageView
	usage, err := s.operator.UsageReport(machine.Item.MachineID, 7, now)
	if err != nil {
		if !usageMachineNotFound(err) {
			s.fail(w, r, "Read device AI usage", err)
			return
		}
	} else {
		deviceUsage = machineUsage(usage.Machines[0])
	}
	toolsBehind := s.machineToolsBehind(machine.Item.MachineID, now)
	s.render(w, r, "machine.html", page{
		MachineDisk:     machineDiskNextStep(cleanup, machine, latestMachineCheckin),
		ItemDecisions:   decisions,
		MachineChecks:   checks,
		ExecutionPolicy: &executionPolicyPage{MachineID: machine.Item.MachineID, Mode: policy.Mode, Revision: policy.Revision, Manage: humanWebAdmin(r), MonitorOnly: monitorOnly, Pending: policy.ObservedRevision != policy.Revision},
		DiskSetup:       diskSetup,
		Readiness:       readiness,
		DiskGrowth:      growth,
		Loops:           loops,
		OOMKills:        oomKills.Items,
		Title:           machine.Item.DisplayName,
		Nav:             "machines-detail",
		Now:             now.Local().Format("2006-01-02 15:04"),
		DeviceErrors:    s.deviceErrors(r.Context(), machine.Item.MachineID),
		MachineDetail:   &machine,
		Machine:         machineView,
		MachineConnect:  &connect,
		MachineActions:  actions,
		AgentCredential: machineCredentialViewFrom(credential),
		ManagedApps: managedAppsViewFrom(machine.Item.MachineID, machineOSFamily(machine), managed,
			principal.Has(operatorauth.Admin), monitorOnly, machineView.RetiredAt != nil),
		MachineCompliance:       deviceCompliance,
		MachineAIPolicy:         deviceAI,
		MachineUsage:            deviceUsage,
		TerminalOpen:            terminalOpen,
		PendingEnrollment:       pendingEnrollment,
		EnrollmentTickets:       tickets,
		MachineEvidence:         &evidence,
		MachineJournals:         journals,
		Strip:                   machineDetailStrip(machine.Checkins.Items, monitorInterval),
		StripTiers:              stripTiers(),
		CheckinWindowText:       disclosureWindowText(time.Duration(machine.Disclosure.CheckinWindowSeconds) * time.Second),
		Schedule:                scheduleOfMachineMonitor(machine.Monitor, now),
		MachineMonitorInterval:  monitorInterval,
		MachineMonitorClockSkew: monitorClockSkew,
		LatestMachineCheckin:    latestMachineCheckin,
		MachineSignins:          signins,
		MachineToolsBehind:      toolsBehind,
		Jobs:                    jobList.Items,
		MachineIndependent:      independent,
		ChannelIdempotencyKey:   channelKey,
		AssignedUser:            assignedUser,
		AssignedUserDirectory:   directory,
		// L2NotWired：成果判定有沒有接通。
		// ⚠ 目前永遠是 true —— 上游的 terminal_outcome 全機隊都是 NULL，
		// 而 status='ok' 只代表回合正常結束。這一行必須常駐在單機頁上，
		// 直到真的有結構化的成果訊號為止。哪天它變成 false，
		// 條件應該是「這台的 TerminalOutcomePopulated > 0」而不是拿掉這個欄位。
		L2NotWired: true,
		Retention:  s.retentionNote(machine.Item.MachineID),
	})
}

// machineDiskStep is the device page's way to its disk: the link and, when
// this operator cannot start a safe cleanup there, the concrete step for a
// disk finding.
type machineDiskStep struct {
	Cleanup bool
	// FreeSpace names the mount, device and sizes to free space on; nil when
	// Cleanup is set or the device has no disk finding.
	FreeSpace displayText
}

// machineDiskNextStep reads the disk finding from the device's latest
// check-in, which measures the root mount.
func machineDiskNextStep(cleanup bool, machine operator.MachineDetailResult, latest *operator.MachineCheckin) machineDiskStep {
	step := machineDiskStep{Cleanup: cleanup}
	if cleanup {
		return step
	}
	for _, finding := range machine.Judgement.Findings.Items {
		if finding.Kind != "disk" {
			continue
		}
		name := machine.Item.DisplayName
		if latest != nil && latest.DiskFreeBytes != nil && latest.DiskTotalBytes != nil && *latest.DiskTotalBytes > 0 {
			step.FreeSpace = localized("machine.next.free_space", "/", name, humanBytes(*latest.DiskFreeBytes), humanBytes(*latest.DiskTotalBytes))
		} else {
			step.FreeSpace = localized("machine.next.free_space_unmeasured", "/", name)
		}
		break
	}
	return step
}

type jobPage struct {
	Summary  operator.JobSummary
	Evidence operator.JobEvidenceResult
	Rollback *operator.JobVerificationEvidence
	// NoEvidence／StageOnly 只給 manual_intervention 的句子用：
	// ⚠ 「機器停在中間」是對「切換過」的單講的。2026-09-06 D5（job f159f75f）在 stage 就被逾時砍掉，
	// 機器一個檔案都沒動，頁面卻寫「停在中間」—— 多講了。停在哪一步要看證據，不看狀態名。
	NoEvidence bool
	StageOnly  bool
	// EligibleVerifiers is filtered by the same rule the Hub enforces on the
	// write: a verifier whose failure domain is this job's machine is not
	// independent of it, so it is never offered here.
	EligibleVerifiers []operator.VerifierItem
	// Withheld replaces the pickup line of a job that has not started while a
	// compliance policy withholds jobs from its device.
	Withheld localizedText
}

// job 是人看的工作單與證據頁。safe metadata 與 bounded evidence 都由
// operator typed disclosure boundary 提供；這不是 agent 能列舉別人
// job_id 的協定端點。
func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	result, err := s.operator.JobDetail(r.PathValue("id"), now)
	if errors.Is(err, store.ErrJobNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, "", "/jobs", localized("jobs.detail.not_found"))
		return
	}
	if errors.Is(err, operator.ErrInvalidJobRead) {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/jobs", localized("jobs.detail.invalid_id"))
		return
	}
	if err != nil {
		s.fail(w, r, "讀取工作單失敗", err)
		return
	}
	evidence, err := s.operator.JobEvidence(operator.JobEvidenceRequest{JobID: r.PathValue("id")}, now)
	if errors.Is(err, store.ErrJobNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, "", "/jobs", localized("jobs.detail.not_found"))
		return
	}
	if errors.Is(err, operator.ErrInvalidJobRead) {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/jobs", localized("jobs.detail.invalid_id"))
		return
	}
	if err != nil {
		s.fail(w, r, "讀取工作單證據失敗", err)
		return
	}
	view := &jobPage{
		Summary: result.Item, Evidence: evidence,
	}
	if result.Item.State == deploy.NotStarted {
		hold, err := s.store.ComplianceWithholding(result.Item.MachineID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, "讀取合規性停發狀態失敗", err)
			return
		}
		if hold != nil {
			view.Withheld = localized("jobs.detail.pickup_compliance", hold.PolicyID)
		}
	}
	view.NoEvidence = evidence.Verifications.Total == 0
	// A truncated window cannot prove that every saved result was only a stage
	// result, even when every currently rendered row is one.
	view.StageOnly = evidence.Verifications.Total > 0 && !evidence.Verifications.Truncated
	for i := range evidence.Verifications.Items {
		if evidence.Verifications.Items[i].RuleID.Text == "rollback" {
			view.Rollback = &evidence.Verifications.Items[i]
		}
		if evidence.Verifications.Items[i].RuleID.Text != "stage" {
			view.StageOnly = false
		}
	}
	if independent := evidence.Independent; independent != nil && !evidence.Desired.ExpectsVersionOrArtifact &&
		independent.Total == 0 && len(independent.Assignments) == 0 {
		view.Evidence.Independent = nil
	}
	if view.Evidence.Independent != nil && accessFromRequest(r).CanOperate {
		verifiers, err := s.operator.Verifiers()
		if err != nil {
			s.fail(w, r, "讀取驗證者名冊失敗", err)
			return
		}
		for _, verifier := range verifiers.Verifiers {
			if verifier.State == store.VerifierStateActive &&
				verifier.FailureDomain != result.Item.MachineID {
				view.EligibleVerifiers = append(view.EligibleVerifiers, verifier)
			}
		}
	}
	s.render(w, r, "job.html", page{
		TitleText: localized("jobs.detail.title", short(result.Item.JobID, 8)), Nav: "jobs-detail",
		Now: now.Local().Format("2006-01-02 15:04"), Job: view,
	})
}

// Block 是心跳長條圖的一格。
// X, Y and Height place the bar in the strip's SVG; the bar's height is the
// chart's value, so it is geometry, not a style.
type Block struct {
	Class  string
	X, Y   int
	Height int
	// Status is the block's tier in the legend; Text describes the check-in.
	Status localizedText
	Text   localizedText
}

// StripTier 是心跳狀態條的封閉詞彙：一個顏色配一句意義。
// ⚠ 圖例是這張表的渲染，不是第二份手寫文案。
// stripReceivedAt 仍然自己寫它的字面值，兩邊由
// TestTheHeartbeatStripLegendCoversEveryTierItCanRender 綁住——
// 漂掉要紅，而不是靠共用常數讓它不可能漂。
type StripTier struct {
	Class   string
	Meaning localizedText
}

func stripTiers() []StripTier {
	return []StripTier{
		{Class: "green", Meaning: localized("machine.checkin.tier.on_time")},
		{Class: "amber", Meaning: localized("machine.checkin.tier.late")},
		{Class: "red", Meaning: localized("machine.checkin.tier.very_late")},
		{Class: "grey", Meaning: localized("machine.checkin.tier.first")},
	}
}

// disclosureWindowText 把讀取窗口講成人話。
// ⚠ 整數小時要講「24 小時」，不是 state.HumanDur 的「24.0 小時」。
func disclosureWindowText(d time.Duration) localizedText {
	if d > 0 && d < 48*time.Hour && d%time.Hour == 0 {
		return localized("time.whole_hours", int(d/time.Hour))
	}
	return durationText(d)
}

// The heartbeat strip is an SVG bar chart: bars stripBarWidth wide with
// stripBarGap between them, bottom-aligned in a stripHeight-tall chart.
const (
	stripBarWidth = 6
	stripBarGap   = 2
	stripHeight   = 26
)

func init() {
	funcs["stripBarWidth"] = func() int { return stripBarWidth }
	funcs["stripHeight"] = func() int { return stripHeight }
	funcs["stripWidth"] = stripWidth
}

// stripWidth is the chart's natural width for its bars. In a narrower panel
// the chart shrinks to fit (.strip max-width with preserveAspectRatio="none"),
// as the old flex strip did, and keeps its height.
func stripWidth(blocks []Block) int {
	if len(blocks) == 0 {
		return 0
	}
	return len(blocks)*(stripBarWidth+stripBarGap) - stripBarGap
}

func machineDetailStrip(pts []operator.MachineCheckin, interval time.Duration) []Block {
	received := make([]time.Time, 0, len(pts))
	for _, point := range pts {
		received = append(received, point.ReceivedAt)
	}
	return stripReceivedAt(received, interval)
}

// stripReceivedAt 把心跳接收時間轉成供狀態條繪製的區塊。
// ⚠ 高度表示該次心跳距離上一次有多久，不是任何品質指標；一格高只代表那次之前安靜了很久。
// 顏色只表示是否遲到，因為心跳能回答的問題就只有這一個。
func stripReceivedAt(received []time.Time, interval time.Duration) []Block {
	if interval <= 0 {
		interval = state.CheckinInterval
	}
	const maxBlocks = 90
	var predecessor *time.Time
	if len(received) > maxBlocks {
		p := received[len(received)-maxBlocks-1]
		predecessor = &p
		received = received[len(received)-maxBlocks:]
	}
	out := make([]Block, 0, len(received))
	place := func(b Block) Block {
		b.X = len(out) * (stripBarWidth + stripBarGap)
		b.Y = stripHeight - b.Height
		return b
	}
	for i, receivedAt := range received {
		at := receivedAt.Local().Format("01-02 15:04:05")
		if i == 0 && predecessor == nil {
			status := localized("machine.checkin.tier.first")
			out = append(out, place(Block{
				Class: "grey", Height: 6, Status: status,
				Text: localized("machine.checkin.strip.first", at, status),
			}))
			continue
		}
		var previous time.Time
		if i == 0 {
			previous = *predecessor
		} else {
			previous = received[i-1]
		}
		gap := receivedAt.Sub(previous)
		class, status := "green", localized("machine.checkin.tier.on_time")
		switch {
		case gap > 3*interval:
			class, status = "red", localized("machine.checkin.tier.very_late")
		case gap > interval*3/2:
			class, status = "amber", localized("machine.checkin.tier.late")
		}
		// 6..26px，以 interval 的 4 倍為滿格。
		h := 6 + int(float64(gap)/float64(4*interval)*20)
		if h > stripHeight {
			h = stripHeight
		}
		if h < 6 {
			h = 6
		}
		out = append(out, place(Block{
			Class: class, Height: h, Status: status,
			Text: localized("machine.checkin.strip.gap", at, durationText(gap), status),
		}))
	}
	return out
}

// ---------------------------------------------------------------- helpers

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, data page) {
	data.BuildVersion, data.BuildCommit = s.buildVersion, s.buildCommit
	if groups, e := s.operator.Signins(); e == nil {
		for _, g := range groups {
			data.SigninNeeds += g.Needs
		}
	}
	data.Locale = navigationLocaleFor(r, name, data.Title, data.TitleText)
	section := r.URL.Query().Get("section")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		// After a form the page belongs to the GET page that holds the form.
		data.Locale.ToggleReturnTo = "/"
		if target, err := navigationReturnTarget(data.ReturnTo); err == nil {
			data.Locale.ToggleReturnTo, section = target.RequestURI(), target.Query().Get("section")
		}
	}
	if data.Readiness != nil {
		data.Readiness.Locale = data.Locale
	}
	if data.DiskSetup != nil {
		data.DiskSetup.Locale = data.Locale
	}
	if data.DiskMachine != nil {
		t := &data.DiskMachine.Status.Thresholds
		defaults := store.DefaultDiskPolicy().Thresholds
		if data.DiskMachine.Canary == nil {
			data.DiskMachine.Canary = data.DiskMachine.Status.Canary
		}
		if data.DiskMachine.Canary == nil {
			data.DiskMachine.Canary = map[string]store.DiskCanary{}
		}
		for _, scope := range []string{"user", "root"} {
			c := data.DiskMachine.Canary[scope]
			if c.RequiredDays == 0 {
				c.RequiredDays = 7
			}
			data.DiskMachine.Canary[scope] = c
		}
		if t.WarnPercent == 0 {
			t.WarnPercent = defaults.WarnPercent
		}
		if t.CriticalPercent == 0 {
			t.CriticalPercent = defaults.CriticalPercent
		}
		if t.DeepReportAbovePercent == 0 {
			t.DeepReportAbovePercent = defaults.DeepReportAbovePercent
		}
	}
	data.Access = accessFromRequest(r)
	if s.operator != nil {
		data.ShowErrors = s.operator.ErrorIngestEnabled()
		if summary, err := s.diskAlertBanner.get(time.Now(), s.operator.DiskAlertBannerCounts); err == nil && (summary.OpenCritical > 0 || summary.OpenWarn > 0) {
			data.DiskBanner = &summary
		}
	}
	if s.agentBundles != nil {
		data.AgentBundles = append([]agentBundleView(nil), s.agentBundles.views...)
	}
	data.HTTPSInstaller = strings.HasPrefix(s.hubBase, "https://")
	data.TailscaleInstaller = strings.HasPrefix(s.hubBase, "http://100.")
	data.LoopbackInstaller = agenthub.Loopback(s.hubBase)
	errors.As(EnrollmentRefusal(s.hubBase), &data.EnrollmentRefusal)
	data.AgentInstallers = agentInstallerCommands(s.agentBundles, s.hubBase)
	data.SubNav = subNavigationFor(data)
	selectSubNavigationLocation(&data.SubNav, section)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", data.Locale.Tag)
	w.Header().Add("Vary", "Cookie, Accept-Language")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		// ⚠ 這裡不能靜悄悄。樣板錯了畫面會少一整塊，而少一塊的畫面
		// 看起來就像「那台沒事」—— 跟這個產品要避免的失效模式一模一樣。
		log.Printf("failed to render template %s: %v", name, err)
	}
}

// fail answers a request the Hub could not serve. The body is one generic
// sentence in the request's language; the log keeps msg and err.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, msg string, err error) {
	log.Printf("%s：%v", msg, err)
	localizedHTTPError(w, r, http.StatusInternalServerError, localized("errors.internal"))
}

func short(s string, n int) string {
	if n < 0 || len(s) <= n {
		return s
	}
	return s[:n]
}

func label(s state.State) string {
	switch s {
	case state.Online:
		return "在線"
	case state.Degraded:
		return statusDisplayLabel(s)
	case state.Unreachable:
		return "失聯"
	case state.NeverReported:
		return "從未報到"
	case state.IdentityConflict:
		return "身分衝突"
	}
	return string(s)
}

var funcs = template.FuncMap{
	"aiMCPTarget":      aiMCPTarget,
	"errorReceiptTime": errorReceiptTime,
	"readinessBuckets": func() []string { return []string{"needs_you", "auto", "done"} },
	"readinessCLIs":    func() []string { return []string{"claude", "codex", "grok", "agy"} },
	"readinessHasCLI": func(p model.FleetReadinessProfile, c string) bool {
		for _, v := range p.ExpectedCLIs {
			if v == c {
				return true
			}
		}
		return false
	},
	"readinessLines":        func(v []string) string { return strings.Join(v, "\n") },
	"signinLabelID":         signinLabelID,
	"signinReasonText":      signinReasonText,
	"approvalStates":        approvalStates,
	"approvalOperations":    approvalOperations,
	"approvalStateLabelID":  approvalStateLabelID,
	"approvalOperationText": approvalOperationText,
	"signinBulk":            func(cli string) bool { return cli == "codex" || cli == "agy" || cli == "claude" || cli == "gh" },
	"signinTarget":          signinTarget,
	"signinSupported":       store.SigninSupported,
	"signinNeeds":           signinNeeds,
	// signinStatusData feeds the one status cell Sign-ins and the device
	// page share.
	"signinStatusData": func(h store.SigninHost, locale navigationLocaleView) any {
		return struct {
			Host   store.SigninHost
			Locale navigationLocaleView
		}{h, locale}
	},
	// credentialSignin is the Sign-ins row that states the status of a
	// credential the device reports absent while its CLI is installed.
	"credentialSignin": func(hosts map[string]store.SigninHost, credential operator.MachineCredential) *store.SigninHost {
		host, ok := hosts[credential.Provider.Text]
		if credential.Status != model.CredAbsent || !ok || host.NotInstalled {
			return nil
		}
		return &host
	},
	"signinGroupData": func(g store.SigninGroup, manage bool, locale navigationLocaleView) any {
		return struct {
			Group  store.SigninGroup
			Manage bool
			Locale navigationLocaleView
		}{g, manage, locale}
	},
	"unusedDisk": model.UnusedDisk,
	"signinEligibleCount": func(g store.SigninGroup) int {
		n := 0
		for _, h := range g.Hosts {
			if !h.MonitorOnly && !h.VersionUnread && store.SigninSupported(h.CLI, h.Slot) && (h.Status == "logged_out" || h.Status == "failing" || h.Status == "expiring") {
				n++
			}
		}
		return n
	},
	"diskAvailable": func(d model.BlockDevice, jobs []store.DiskSetupRecord) bool {
		for _, j := range jobs {
			if j.Job.Device == d.Path && (j.State == "pending" || j.State == "delivered") {
				return false
			}
		}
		return true
	},
	"diskSize":         func(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) },
	"diskSetupStateID": diskSetupStateID,
	"joinMountpoints":  func(m []string) string { return strings.Join(m, " ") },
	"readinessPaths":   func() []string { return []string{"tailscale", "cloudflare", "jump_host", "direct"} },
	// readinessPathLabelID names the label of an access path. The path is the
	// stored value the form posts; the label is what the select shows.
	"readinessPathLabelID": func(path string) string {
		return map[string]string{
			"tailscale":  "readiness.path.tailscale",
			"cloudflare": "readiness.path.cloudflare",
			"jump_host":  "readiness.path.jump_host",
			"direct":     "readiness.path.direct",
		}[path]
	},
	"diskItemIDs": func(items []diskreport.Item) string {
		ids := []string{}
		for _, i := range items {
			ids = append(ids, i.ID)
		}
		return strings.Join(ids, ",")
	},
	"diskAlertTable": diskAlertTable,
	"diskMountLabels": func(machine string, mounts []store.DiskMountUsage) map[string][]store.DiskMountUsage {
		return map[string][]store.DiskMountUsage{machine: mounts}
	},
	"diskReportCategories": func() []string {
		return []string{"app-update-backups", "installer-leftovers", "release-build-directories", "unused-docker-images", "caches-models", "orphaned-processes", "agent-session-stores", "duplicate-archives"}
	},
	"diskTime":           fmtDiskTime,
	"label":              label,
	"statusDisplayLabel": statusDisplayLabel,
	"onlineSilentPeer": func(result tailnet.Result, id string) *tailnet.Peer {
		peer, ok := result.OnlineButSilent[id]
		if !result.Available || !ok || !peer.Online {
			return nil
		}
		return &peer
	},
	"attentionReasons":       attentionReasons,
	"detailAttentionReasons": detailAttentionReasons,
	"deploymentBlockers":     deploymentBlockers,
	"outcomeTone":            complianceOutcomeTone,
	"actionTone":             complianceActionTone,
	"color":                  func(s state.State) string { return s.Color() },
	"evidenceReplaced": func(issues []string) bool {
		for _, issue := range issues {
			if issue == "control_or_format_replaced" || issue == "invalid_utf8" {
				return true
			}
		}
		return false
	},
	"jobEvidenceLimitLabel": func(maxBytes int) localizedText {
		if maxBytes >= 1024 && maxBytes%1024 == 0 {
			return localized("jobs.limit.kib", maxBytes/1024)
		}
		return localized("disk.bytes", maxBytes)
	},
	"evidenceVerbatim": func(value operator.EvidenceText) bool {
		return !value.Truncated && len(value.Issues) == 0
	},
	// ⚠ 這個判斷只有一個地方寫：operator。樣板上自己列一次 "other_file"／"gone_file"
	// 的話，哪天多一種要人動手的狀態，畫面會少標一批格子而沒有人發現。
	"runtimeMisattributed": func(finding *operator.ToolRuntimeFinding) bool {
		return finding != nil && operator.ToolRuntimeMisattributed(finding.State)
	},
	"jobStateClass": func(s deploy.JobState) string {
		switch s {
		case deploy.Succeeded:
			return "st green"
		case deploy.Claimed, deploy.Running, deploy.Verifying:
			return "st blue"
		case deploy.Failed, deploy.LeaseExpired:
			return "st amber"
		case deploy.ManualIntervention:
			return "st red"
		case deploy.Rejected:
			return "st grey"
		default:
			return ""
		}
	},
	"terminalOutcomeID":       terminalOutcomeID,
	"promotionNextStepID":     promotionNextStepID,
	"deploymentRollbackTexts": func() []localizedText { return deploymentRollback },
	"short":                   short,
	"intOrDash": func(v *int) any {
		if v == nil {
			return "—"
		}
		return *v
	},
	"independentVerdictClass": independentVerdictClass,
	"assignmentStateClass":    assignmentStateClass,
	// hubEventLabelID is "" for a kind the catalog has no label for; the page
	// shows that kind as data.
	"hubEventLabelID": func(kind string) string { return hubEventLabelIDs[kind] },
	// independentVerdictLabelID is "" for a verdict the catalog has no label
	// for; the page shows that verdict as data.
	"independentVerdictLabelID": func(verdict string) string { return independentVerdictLabelIDs[verdict] },

	"secondsDur": func(seconds int64) time.Duration { return time.Duration(seconds) * time.Second },
	"bytes":      humanBytes,
	"sub":        func(a, b time.Time) time.Duration { return a.Sub(b) },
	"minus":      func(a, b int) int { return a - b },

	"diskUsedPercent": diskUsedPercent,

	"timeOrDash": func(t *time.Time) string {
		if t == nil {
			return "—"
		}
		return consoleTime(*t)
	},
	"consoleTime":     consoleTime,
	"consoleTimeText": consoleTimeText,
	"restoreDrillStateClass": func(value store.RestoreDrillState) string {
		switch value {
		case store.RestoreDrillQueued, store.RestoreDrillRunning:
			return "st blue"
		case store.RestoreDrillSucceeded:
			return "st green"
		case store.RestoreDrillFailed:
			return "st red"
		default:
			return "st grey"
		}
	},

	// deref 讓樣板能安全地用指標欄位。nil 回 nil，樣板端用 {{if}} 擋掉。
	"deref": func(v any) any {
		rv := reflect.ValueOf(v)
		if rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return nil
			}
			return rv.Elem().Interface()
		}
		return v
	},

	// credLabelID 把五態翻成人話的 catalog id；不認得的狀態回 ""，樣板照原值顯示。
	// ⚠ 沒有任何一個會翻成「已登入」或「正常」—— 那會把 unknown 洗成綠燈，
	// 而那正是這個專案最想避免的事。
	// ⚠ 「已過期」只講事實（到期時間過了），不講「要重新登入」。
	// 要不要人動手是判決的事：一張閒置的 8 小時票過期 2 小時，
	// 下次用到自己續 —— 「發現」那一段會說它還在寬限內、什麼時候才算卡住。
	// 狀態欄跟發現欄各說各話，人會相信比較嚇人的那個。
	"credLabelID": credentialStatusLabelID,
	// verifyLabelID 回答「左邊那個狀態是怎麼得到的」。
	//
	// ⚠ 它存在的唯一理由，是讓「有憑證，還沒到期」不可能被讀成「登入正常」。
	// 那兩件事在本機檔案裡分不出來：一個被伺服器端踢掉的 session，
	// 它的 auth.json 跟一張好票逐位元組相同。
	//
	// ⚠ 空字串回「來源不明」，不回空字串。這些是這個欄位出現之前就存下來的
	// 舊觀測，它們的來源是真的不知道 —— 而畫面上一個空格會被讀成「沒問題」。
	"verifyLabelID": func(m model.VerifyMethod) string { return verifyMethodLabelIDs[m] },

	// credColor 把憑證判決映成狀態欄的顏色。
	//
	// ⚠ 文字只陳述「已過期」，不負責叫人動手；顏色卻不是事實，而是判決。
	// 還在寬限內的票，頁首是綠燈、發現區是 amber 並標「不影響狀態」，
	// 狀態欄若再亮紅字，人仍會相信比較嚇人的那一個。一個會自己好的紅燈，
	// 三天內就會被人靜音，靜音之後真正卡住的票也沒有人看。
	//
	// ⚠ 這裡只做「判決 → 顏色」的對應，不准計算時間，也不准向 state 取規則。
	// 判決只在 state 發生；HTML 是 adapter，不得長出第二套對機隊狀態的解讀。
	"credColor": func(credential operator.MachineCredential) string {
		if credential.GraceStatus == operator.MachineCredentialGraceInGrace {
			return "amber"
		}
		switch credential.Status {
		case model.CredConfigured:
			return "green"
		case model.CredExpiresSoon, model.CredUnknown:
			return "amber"
		case model.CredExpired, model.CredFailed:
			return "red"
		}
		return "grey"
	},

	"sevColor": func(n int) string {
		switch {
		case n >= 3:
			return "red"
		case n == 2:
			return "amber"
		}
		return "grey"
	},
	// hasHan reports that stored text, such as a Hub event detail, is written
	// in Chinese, so the page can mark its language.
	"hasHan":          hasHan,
	"severityLabelID": severityLabelID,
	"sevLabel": func(n int) (string, error) {
		return navigationLocaleTraditionalChinese.text(severityLabelID(n))
	},
	"findingText":           findingText,
	"judgeReasonText":       judgeReasonText,
	"detailJudgeReasonText": detailJudgeReasonText,
	"machineFindingText":    machineFindingText,
	"stateSpanReasonText":   stateSpanReasonText,
	"connectWhyText":        connectWhyText,
	"deadSignalText":        deadSignalText,
	"doubleAgentText":       doubleAgentText,
}

var hubEventLabelIDs = map[string]string{
	store.JobLeaseExpired:             "dashboard.hub_event.job_lease_expired",
	store.JobTimeout:                  "dashboard.hub_event.job_timeout",
	store.HubDeploymentBoundaryPaused: "dashboard.hub_event.boundary_paused",
	store.HubDeploymentAbandoned:      "dashboard.hub_event.abandoned",
	store.HubStarted:                  "dashboard.hub_event.started",
	store.HubStopping:                 "dashboard.hub_event.stopping",
	store.HubReconcileSlow:            "dashboard.hub_event.reconcile_slow",
	store.HubLoopStall:                "dashboard.hub_event.loop_stall",
	store.HubClockJump:                "dashboard.hub_event.clock_jump",
	store.HubDeploymentPaused:         "dashboard.hub_event.paused",
	store.HubDeploymentCanaryHeld:     "dashboard.hub_event.canary_held",
	store.HubDeploymentFinished:       "dashboard.hub_event.finished",
	"error_issue_updated":             "dashboard.hub_event.error_issue",

	store.HubDeploymentCreated:            "store.hub_event.created",
	store.HubDeploymentRetried:            "store.hub_event.retried",
	store.HubDeploymentContinued:          "store.hub_event.continued",
	store.HubDeploymentSkippedFailedBatch: "store.hub_event.skipped_failed_batch",
	store.HubDeploymentOperatorPaused:     "store.hub_event.operator_paused",
	store.HubUpdateRingPaused:             "store.hub_event.update_ring_paused",
	store.HubUpdateRingSoakChanged:        "store.hub_event.update_ring_soak_changed",
	store.HubUpdateRingResumed:            "store.hub_event.update_ring_resumed",
}

func confirmingNotice(c store.FindingCounts) displayText {
	if c.Confirming == 0 || c.ConfirmingAt == nil {
		return nil
	}
	const clock = "15:04:05 MST"
	at := c.ConfirmingAt.UTC()
	start, end := at.Format(clock), at.Add(store.ReconcileInterval).Format(clock)
	if c.Confirming == 1 {
		return localized("attention.confirming_one", start, end)
	}
	return localized("attention.confirming", c.Confirming, start, end)
}

// FindingConfirmationEnglish renders the console notice for the CLI footer.
func FindingConfirmationEnglish(c store.FindingCounts) (string, error) {
	if notice := confirmingNotice(c); notice != nil {
		return notice.render(navigationLocaleEnglish)
	}
	return "", nil
}

// SeverityLabelEnglish uses the console's severity labels in English CLI output.
func SeverityLabelEnglish(n int) string {
	return messages[severityLabelID(n)].en
}

func severityLabelID(n int) string {
	switch {
	case n >= 3:
		return "dashboard.severity.critical"
	case n == 2:
		return "dashboard.severity.warning"
	default:
		return "dashboard.severity.info"
	}
}

// independentVerdictLabelIDs names the catalog sentence of each verdict.
// ⚠ passed 不可以寫成「digest 與這張工作單相同」。沒有回報 digest 的列一樣會落到
// passed，而那是「沒有比過」，不是「比過而且一樣」。把沒比過講成相同，
// 等於把一盞燈調亮到它照不到的地方。
var independentVerdictLabelIDs = map[string]string{
	string(store.IndependentAbsent):            "deployment.verdict.absent",
	string(store.IndependentProducerRevoked):   "deployment.verdict.producer_revoked",
	string(store.IndependentDigestMismatch):    "deployment.verdict.digest_mismatch",
	string(store.IndependentReleaseMismatch):   "deployment.verdict.release_mismatch",
	string(store.IndependentReleaseUnreported): "deployment.verdict.release_unreported",
	string(store.IndependentStale):             "deployment.verdict.stale",
	string(store.IndependentFailed):            "deployment.verdict.failed",
	string(store.IndependentPassed):            "deployment.verdict.passed",
}

// independentVerdictClass keeps the four non-pass outcomes visually distinct
// from both a pass and a failure: only passed is green, and only the two that
// contradict the executor's account are amber.
func independentVerdictClass(verdict string) string {
	switch store.IndependentVerdict(verdict) {
	case store.IndependentPassed:
		return "st green"
	case store.IndependentFailed, store.IndependentDigestMismatch, store.IndependentReleaseMismatch:
		return "st amber"
	case store.IndependentProducerRevoked, store.IndependentStale:
		return "st grey"
	default:
		return "st grey"
	}
}

func assignmentStateClass(state string) string {
	switch state {
	case operator.JobAssignmentReported:
		return "st green"
	case operator.JobAssignmentProducerRevoked:
		return "st amber"
	default:
		return "st grey"
	}
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// diskUsedPercent is the share of a disk in use, rounded half up to a whole
// percent. The device page and the Disk page both show disk use with it.
func diskUsedPercent(free, total int64) int {
	if total <= 0 {
		return 0
	}
	free = min(max(free, 0), total)
	// (used*100 + total/2) / total, without overflow.
	used := new(big.Int).Mul(big.NewInt(total-free), big.NewInt(200))
	used.Add(used, big.NewInt(total))
	return int(used.Quo(used, new(big.Int).Mul(big.NewInt(total), big.NewInt(2))).Int64())
}

// consoleTime is how the console shows a time: local, to the minute.
func consoleTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// consoleTimeText shows a stored RFC 3339 time as consoleTime does; text that
// is not such a time shows as stored.
func consoleTimeText(value string) string {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return value
	}
	return consoleTime(t)
}

func (s *Server) SetBuildInfo(version, commit string) {
	s.buildVersion, s.buildCommit = version, commit
}
