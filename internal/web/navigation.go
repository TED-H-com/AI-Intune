package web

import (
	"net/url"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// workload is one entry of the primary rail. The eight workloads and their
// order follow docs/INTUNE-UI-REFERENCE.md; base.html draws one link for each.
type workload string

const (
	workloadDashboard        workload = "dashboard"
	workloadDevices          workload = "devices"
	workloadApps             workload = "apps"
	workloadEndpointSecurity workload = "endpoint-security"
	workloadAgents           workload = "agents"
	workloadReports          workload = "reports"
	workloadTenant           workload = "tenant"
	workloadSupport          workload = "support"
)

// navPlace is where a page sits: the workload the primary rail selects and,
// for a page that a workload rail lists, the catalog id of that rail item.
// A page with no item builds a rail of its own resource (a device, a job, a
// deployment, the deployment ledger or updates) or is its workload's only
// page, which has no second rail.
type navPlace struct {
	Workload workload
	Item     string
}

// navPlaces maps every page's Nav to its place. A page whose Nav is missing
// here selects no workload, which TestEveryConsolePageSelectsOneWorkload
// catches for every registered GET route.
var navPlaces = map[string]navPlace{
	"dashboard": {workloadDashboard, ""},

	"machines":               {workloadDevices, "nav.all_devices"},
	"machines-enrollment":    {workloadDevices, "nav.enroll_devices"},
	"machines-join":          {workloadDevices, "nav.waiting_to_join"},
	"machines-configuration": {workloadDevices, "nav.configuration"},
	"machines-compliance":    {workloadDevices, "nav.compliance"},
	"readiness":              {workloadDevices, "nav.readiness"},
	"machines-lifecycle":     {workloadDevices, "nav.registry_cleanup"},
	"machines-detail":        {workloadDevices, ""},
	"updates":                {workloadDevices, ""},
	"updates-rings":          {workloadDevices, ""},
	"updates-ring":           {workloadDevices, ""},

	"apps":               {workloadApps, "nav.overview"},
	"signins":            {workloadApps, "nav.signins"},
	"deployments":        {workloadApps, ""},
	"deployments-detail": {workloadApps, ""},

	"tailnet": {workloadEndpointSecurity, ""},

	"jobs":        {workloadAgents, ""},
	"jobs-detail": {workloadAgents, ""},

	"reports":           {workloadReports, "nav.reports_overview"},
	"checks":            {workloadReports, "nav.checks"},
	"changes":           {workloadReports, "nav.changes"},
	"tickets":           {workloadReports, "nav.ticket_usage"},
	"enrollment-report": {workloadReports, "nav.enrollment"},
	"software-report":   {workloadReports, "nav.software_inventory"},
	"install-report":    {workloadReports, "nav.installation_status"},
	"error-report":      {workloadReports, "nav.errors"},
	"update-report":     {workloadReports, "nav.update_status"},
	"profile-report":    {workloadReports, "nav.published_assigned"},
	"audit":             {workloadReports, "nav.audit_log"},
	"daily-report":      {workloadReports, "nav.daily_report"},

	"tenant-maintenance":    {workloadTenant, "nav.maintenance"},
	"tenant-offline-alerts": {workloadTenant, "nav.offline_alerts"},
	"channels":              {workloadTenant, "nav.channels"},
	"tenant-disk-policies":  {workloadTenant, "nav.disk_policies"},
	"tenant-disk-clean":     {workloadTenant, "nav.disk_cleanup"},
	"tenant-approvals":      {workloadTenant, "nav.approvals"},
	"tenant-disk-alerts":    {workloadTenant, "nav.disk_alerts"},
	"tenant-schedules":      {workloadTenant, "nav.schedules"},
	"tenant-certificates":   {workloadTenant, "nav.certificates"},
	"secrets":               {workloadTenant, "nav.secrets"},
	"tenant-verifiers":      {workloadTenant, "nav.verifiers"},
	"tenant-data":           {workloadTenant, "nav.data_disclosure"},
	"tenant-api":            {workloadTenant, "nav.api_reference"},
	"tenant-network":        {workloadTenant, "nav.network_requirements"},

	"machines-diagnostics": {workloadSupport, "nav.device_diagnostics"},
	"attention":            {workloadSupport, "nav.attention"},
	"loops":                {workloadSupport, "nav.loops"},
}

// navigationGroup is the workload the primary rail selects for a page, so a
// detail, report or tenant page stays selected in its parent workload.
func navigationGroup(nav string) string { return string(navPlaces[nav].Workload) }

func init() { funcs["navigationGroup"] = navigationGroup }

// subNavigation is the second rail below the primary rail: the selected
// workload's pages, or the sections of the resource a page shows. Only
// delivered destinations belong here; an empty or disabled link would make
// operators re-discover on every visit that the function is absent. Label,
// Title and every item Label are catalog ids, so both languages read the same
// rail.
type subNavigation struct {
	Label string
	Title string
	Items []subNavigationItem
}

type subNavigationItem struct {
	Label       string
	Href        string
	Section     string
	Current     bool
	CurrentKind string
	// AdminOnly items lead to pages only an administrator can open.
	AdminOnly bool
	// Count is a number the item carries, shown when it is above zero.
	Count int
}

// workloadRail is the second rail of a workload with more than one page. It
// lists each page once: an item is never a section of a page another item
// opens, which TestWorkloadRailsListEachPageOnce holds. Every item leads to a
// page of the same workload, so following one keeps the primary rail where it
// is.
type workloadRail struct {
	Label, Title string
	Items        []subNavigationItem
}

var workloadRails = map[workload]workloadRail{
	workloadDevices: {"nav.rail.devices", "shell.nav.devices", []subNavigationItem{
		{Label: "nav.all_devices", Href: "/machines"},
		{Label: "nav.enroll_devices", Href: "/machines/enrollment"},
		{Label: "nav.waiting_to_join", Href: "/machines/join"},
		{Label: "nav.configuration", Href: "/machines/configuration"},
		{Label: "nav.compliance", Href: "/machines/compliance"},
		{Label: "nav.readiness", Href: "/readiness"},
		{Label: "nav.registry_cleanup", Href: "/machines/lifecycle"},
		{Label: "nav.updates", Href: "/updates"},
		{Label: "nav.retired", Href: "/machines?lifecycle=retired"},
	}},
	workloadApps: {"nav.rail.apps", "shell.nav.apps", []subNavigationItem{
		{Label: "nav.overview", Href: "/apps?view=overview"},
		{Label: "nav.openclaw", Href: "/apps?view=openclaw"},
		{Label: "nav.app_catalog", Href: "/apps?view=store"},
		{Label: "nav.profiles", Href: "/apps?view=profiles"},
		{Label: "nav.assignments", Href: "/apps?view=assignments"},
		{Label: "nav.installation_packages", Href: "/apps?view=artifacts"},
		{Label: "nav.package_fetches", Href: "/apps?view=fetch"},
		{Label: "nav.operations", Href: "/apps?view=operations"},
		{Label: "nav.signins", Href: "/signins"},
		{Label: "nav.deployments", Href: "/deployments"},
	}},
	workloadReports: {"nav.rail.reports", "shell.nav.reports", []subNavigationItem{
		{Label: "nav.reports_overview", Href: "/reports"},
		{Label: "nav.checks", Href: "/checks"},
		{Label: "nav.changes", Href: "/reports/changes"},
		{Label: "nav.ticket_usage", Href: "/reports/tickets"},
		{Label: "nav.enrollment", Href: "/reports/enrollment"},
		{Label: "nav.software_inventory", Href: "/reports/software"},
		{Label: "nav.installation_status", Href: "/reports/install"},
		{Label: "nav.update_status", Href: "/reports/updates"},
		{Label: "nav.errors", Href: "/reports/errors"},
		{Label: "nav.published_assigned", Href: "/reports/profile"},
		{Label: "nav.audit_log", Href: "/audit"},
		{Label: "nav.daily_report", Href: dailyReportPath},
	}},
	// Retention is set on Maintenance and disclosed on Data disclosure; the
	// two pages are halves of one setting, so both stay in this rail.
	workloadTenant: {"nav.rail.tenant", "shell.nav.tenant", []subNavigationItem{
		{Label: "nav.maintenance", Href: "/tenant/maintenance"},
		{Label: "nav.offline_alerts", Href: offlineAlertsBack},
		{Label: "nav.channels", Href: "/channels"},
		{Label: "nav.disk_policies", Href: diskPoliciesBack, AdminOnly: true},
		{Label: "nav.disk_cleanup", Href: diskCleanBack},
		{Label: "nav.approvals", Href: diskApprovalsBack},
		{Label: "nav.disk_alerts", Href: "/tenant/disk-alerts"},
		{Label: "nav.schedules", Href: schedulesBack},
		{Label: "nav.certificates", Href: "/tenant/certificates"},
		{Label: "nav.secrets", Href: "/secrets", AdminOnly: true},
		{Label: "nav.verifiers", Href: verifiersBack},
		{Label: "nav.data_disclosure", Href: "/tenant/data"},
		{Label: "nav.api_reference", Href: apiReferencePath},
		{Label: "nav.network_requirements", Href: networkRequirementsPath},
	}},
	workloadSupport: {"nav.rail.support", "shell.nav.support", []subNavigationItem{
		{Label: "nav.device_diagnostics", Href: "/machines/diagnostics"},
		{Label: "nav.attention", Href: "/attention"},
		{Label: "nav.loops", Href: "/attention/loops"},
	}},
}

// subNavigationFor builds the second rail of a page from its place. A list
// page that shows another item of its rail than its place names (the retired
// devices, an Apps view, a ledger view of deployments) names that item's
// catalog id in its NavItem.
func subNavigationFor(data page) subNavigation {
	place := navPlaces[data.Nav]
	var nav subNavigation
	switch data.Nav {
	case "machines-detail":
		nav = deviceRail(data)
	case "updates", "updates-rings", "updates-ring":
		current := "nav.update_overview"
		if data.Nav != "updates" {
			current = "nav.update_rings"
		}
		nav = makeSubNavigation("nav.rail.updates", "shell.nav.devices", current,
			subNavigationItem{Label: "nav.update_overview", Href: "/updates"},
			subNavigationItem{Label: "nav.update_rings", Href: "/updates/rings"},
			// A channel item narrows what the page reads to that channel.
			subNavigationItem{Label: "nav.canary", Href: "/updates#channel-canary"},
			subNavigationItem{Label: "nav.stable", Href: "/updates#channel-stable"},
		)
	case "jobs-detail":
		var jobID string
		current := "nav.overview"
		switch {
		case data.Job != nil:
			jobID = data.Job.Summary.JobID
		case data.JobDiagnostics != nil:
			jobID, current = data.JobDiagnostics.JobID, "nav.diagnostics_bundle"
		default:
			return subNavigation{}
		}
		base := "/jobs/" + jobID
		items := []subNavigationItem{
			{Label: "nav.all_activity", Href: "/jobs"},
			{Label: "nav.overview", Href: base + "#job-overview"},
			{Label: "nav.desired_state", Href: base + "#desired-state"},
			{Label: "nav.events", Href: base + "#job-events"},
			{Label: "nav.verification_evidence", Href: base + "#job-verifications"},
		}
		if data.JobDiagnostics != nil {
			items = append(items, subNavigationItem{Label: "nav.diagnostics_bundle", Href: base + "/diagnostics"})
		}
		nav = makeSubNavigation("nav.rail.job", "shell.nav.agents", current, items...)
	case "deployments":
		current := "nav.all"
		if data.DeploymentList != nil && data.DeploymentList.NavItem != "" {
			current = data.DeploymentList.NavItem
		}
		nav = makeSubNavigation("nav.rail.deployments", "shell.nav.apps", current,
			subNavigationItem{Label: "nav.all", Href: "/deployments"},
			subNavigationItem{Label: "nav.active", Href: "/deployments?view=active"},
			subNavigationItem{Label: "nav.paused_stuck", Href: "/deployments?view=stuck"},
			subNavigationItem{Label: "nav.finished", Href: "/deployments?view=finished"},
			subNavigationItem{Label: "nav.new_deployment", Href: "/deployments?view=new"},
		)
	case "deployments-detail":
		nav = deploymentRail(data)
	default:
		rail, ok := workloadRails[place.Workload]
		if !ok {
			return subNavigation{}
		}
		current := place.Item
		switch {
		case data.Nav == "machines" && data.MachineList != nil && data.MachineList.NavItem != "":
			current = data.MachineList.NavItem
		case data.Nav == "apps" && data.Apps != nil && data.Apps.NavItem != "":
			current = data.Apps.NavItem
		case data.Nav == "apps" && data.ArtifactDetail != nil:
			current = "nav.installation_packages"
		case data.Nav == "apps" && data.ArtifactFetchReview != nil:
			current = "nav.package_fetches"
		case data.Nav == "apps" && data.ArtifactFetchOperation != nil:
			current = "nav.operations"
		}
		nav = makeSubNavigation(rail.Label, rail.Title, current, append([]subNavigationItem(nil), rail.Items...)...)
	}
	items := nav.Items[:0]
	for _, item := range nav.Items {
		if item.Label == "nav.errors" && !data.ShowErrors {
			continue
		}
		if item.AdminOnly && !data.Access.CanAdmin {
			continue
		}
		if item.Label == "nav.signins" {
			item.Count = data.SigninNeeds
		}
		items = append(items, item)
	}
	nav.Items = items
	return nav
}

// deviceRail lists the sections and pages of one device. Every page about a
// device gives the same rail, so a missing item never reads as a missing
// section.
func deviceRail(data page) subNavigation {
	id, current := data.Machine.MachineID, "nav.overview"
	switch {
	case data.MachineTimeline != nil:
		id, current = data.MachineTimeline.Result.MachineID, "nav.event_timeline"
	case data.MachineData != nil:
		id, current = data.MachineData.Result.MachineID, "nav.data"
	case data.DiskMachine != nil:
		id, current = data.DiskMachine.Status.MachineID, "nav.disk"
	case data.DiskReport != nil:
		id, current = data.DiskReport.Report.MachineID, "nav.disk"
	case data.DiskQuarantine != nil:
		id, current = data.DiskQuarantine.Machine, "nav.disk"
	case data.DiskAction != nil:
		id, current = data.DiskAction.Manifest.MachineID, "nav.disk"
	case data.EnrollTokenRevocationPreview != nil:
		id, current = data.EnrollTokenRevocationPreview.MachineID, "nav.actions"
	case data.IdentityPreview != nil:
		id, current = data.IdentityPreview.MachineID, "nav.actions"
	case data.LifecyclePreview != nil:
		id, current = data.LifecyclePreview.MachineID, "nav.actions"
	case data.MachineRenamePreview != nil:
		id, current = data.MachineRenamePreview.MachineID, "nav.actions"
	case data.MachineNotesPreview != nil:
		id, current = data.MachineNotesPreview.MachineID, "nav.actions"
	case data.AssignedUserPreview != nil:
		id, current = data.AssignedUserPreview.MachineID, "nav.actions"
	case data.ExecutionPolicy != nil && data.ExecutionPolicy.Review:
		id, current = data.ExecutionPolicy.MachineID, "nav.actions"
	case id == "" && data.Action != nil:
		if back, ok := strings.CutSuffix(data.Action.Back, "/disk"); ok {
			id, current = detailIDFromBack(back, "/machines/"), "nav.disk"
		} else {
			id, current = detailIDFromBack(data.Action.Back, "/machines/"), "nav.actions"
		}
	}
	if id == "" {
		return subNavigation{}
	}
	base := "/machines/" + url.PathEscape(id)
	items := []subNavigationItem{
		{Label: "nav.overview", Href: base + "#machine-overview"},
		{Label: "nav.monitor", Href: base + "#monitor"},
		{Label: "nav.properties", Href: base + "#properties"},
		{Label: "nav.apps_and_credentials", Href: base + "#apps-and-credentials"},
		{Label: "nav.jobs", Href: base + "#jobs"},
	}
	// The actions section exists only when this operator has an action to
	// take, so the rail leads there only then, or when the page is itself an
	// action's review. The operator package answers that, so every page about
	// one device gives the same rail.
	if current == "nav.actions" || data.CanAcceptIdentity || (data.ExecutionPolicy == nil || !data.ExecutionPolicy.MonitorOnly) && operator.MachineActionsReachable(operator.MachineActionGrant{
		Operate: data.Access.CanOperate, Admin: data.Access.CanAdmin,
	}) {
		items = append(items, subNavigationItem{Label: "nav.actions", Href: base + "#actions"})
	}
	items = append(items,
		subNavigationItem{Label: "nav.disk", Href: base + "/disk"},
		subNavigationItem{Label: "nav.event_timeline", Href: base + "/timeline"},
		subNavigationItem{Label: "nav.data", Href: base + "/data"},
	)
	return makeSubNavigation("nav.rail.device", "shell.nav.devices", current, items...)
}

func deploymentRail(data page) subNavigation {
	id, current := "", "nav.overview"
	switch {
	case data.Deployment != nil:
		id = data.Deployment.Summary.DeploymentID
	case data.DeploymentActionReview != nil:
		id, current = data.DeploymentActionReview.Preview.Deployment.DeploymentID, "nav.actions"
	case data.Action != nil:
		id, current = detailIDFromBack(data.Action.Back, "/deployments/"), "nav.actions"
	}
	if id == "" {
		return subNavigation{}
	}
	base := "/deployments/" + url.PathEscape(id)
	return makeSubNavigation("nav.rail.deployment", "nav.deployments", current,
		subNavigationItem{Label: "nav.overview", Href: base + "#deployment-overview"},
		subNavigationItem{Label: "nav.monitoring_stuck", Href: base + "#stuck"},
		subNavigationItem{Label: "nav.targets_jobs", Href: base + "#deployment-targets"},
		subNavigationItem{Label: "nav.actions", Href: base + "#deployment-actions"},
		subNavigationItem{Label: "nav.settings", Href: base + "#deployment-settings"},
	)
}

// makeSubNavigation marks the current item and turns a fragment destination
// into a section query, so the server can mark the section a link leads to.
func makeSubNavigation(label, title, current string, items ...subNavigationItem) subNavigation {
	for i := range items {
		items[i].Current = items[i].Label == current
		items[i].CurrentKind = "page"
		if hash := strings.LastIndex(items[i].Href, "#"); hash >= 0 && hash+1 < len(items[i].Href) {
			items[i].Section = items[i].Href[hash+1:]
			base := items[i].Href[:hash]
			separator := "?"
			if strings.Contains(base, "?") {
				separator = "&"
			}
			items[i].Href = base + separator + "section=" + url.QueryEscape(items[i].Section) + "#" + items[i].Section
			items[i].CurrentKind = "location"
		}
	}
	return subNavigation{Label: label, Title: title, Items: items}
}

func selectSubNavigationLocation(nav *subNavigation, section string) {
	section = strings.TrimSpace(section)
	if nav == nil || section == "" {
		return
	}
	selected := -1
	for i := range nav.Items {
		if nav.Items[i].Section == section {
			if selected == -1 || nav.Items[i].Current {
				selected = i
			}
		}
	}
	if selected == -1 {
		return
	}
	for i := range nav.Items {
		nav.Items[i].Current = i == selected
	}
}

func detailIDFromBack(back, prefix string) string {
	if !strings.HasPrefix(back, prefix) {
		return ""
	}
	id := strings.TrimPrefix(back, prefix)
	id, _, _ = strings.Cut(id, "?")
	id, _, _ = strings.Cut(id, "#")
	if id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}
