package operator

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The update report answers, for every active device, which OpenClaw version
// its ring asks for, which one it runs, where its newest deployment stands and
// what, if anything, holds it back. It reads the same ring membership, install
// intents and running-version observations as the ring pages and the install
// report, so the three never give one device three answers.

// UpdateReportSchemaVersion changes whenever a field is added: the operator
// client refuses fields it does not know.
const UpdateReportSchemaVersion = 2

// MaxUpdateReportMachines is how many devices one read covers. Beyond it the
// read is refused rather than cut short: a shorter report looks complete.
const MaxUpdateReportMachines = 2000

// UpdateReportRingNone is the ring filter for devices in no ring.
const UpdateReportRingNone = "none"

// UpdateReportCaveat is what this report cannot see, carried with every read
// and every exported row.
const UpdateReportCaveat = "Running versions are what each device last reported; a device that has not reported shows none. Deployments here are OpenClaw deployments only."

var ErrInvalidUpdateReport = errors.New("operator: invalid update report request")

// UpdateHoldKind is one reason a device does not take the next OpenClaw
// update. Each is a positive statement the Hub holds itself.
type UpdateHoldKind string

const (
	// UpdateHoldNoRing: the device is in no ring, so no deployment reaches it.
	UpdateHoldNoRing UpdateHoldKind = "no_ring"
	// UpdateHoldMonitorOnly: the device's execution policy is monitor only.
	UpdateHoldMonitorOnly UpdateHoldKind = "monitor_only"
	// UpdateHoldNoncompliant: a compliance action withholds new jobs.
	UpdateHoldNoncompliant UpdateHoldKind = "noncompliant"
	// UpdateHoldRingPaused: a person paused the device's ring.
	UpdateHoldRingPaused UpdateHoldKind = "ring_paused"
	// UpdateHoldDeploymentPaused: the newest deployment paused before it
	// opened a job for this device.
	UpdateHoldDeploymentPaused UpdateHoldKind = "deployment_paused"
	// UpdateHoldExcluded: the newest deployment left this device out of its
	// plan.
	UpdateHoldExcluded UpdateHoldKind = "excluded"
	// UpdateHoldJobFailed: this device's own job in the newest deployment
	// ended failed, rejected, lease expired or needing manual intervention.
	// No deployment retries it by itself.
	UpdateHoldJobFailed UpdateHoldKind = "job_failed"
)

// UpdateHoldKinds lists every hold in the order a row lists them.
func UpdateHoldKinds() []UpdateHoldKind {
	return []UpdateHoldKind{
		UpdateHoldNoRing, UpdateHoldMonitorOnly, UpdateHoldNoncompliant,
		UpdateHoldRingPaused, UpdateHoldDeploymentPaused, UpdateHoldExcluded,
		UpdateHoldJobFailed,
	}
}

// UpdateDeploymentPauseFailedBatch is the code of a deployment that paused
// because a job in an opened batch failed; the Hub writes no boundary row for
// it.
const UpdateDeploymentPauseFailedBatch = "failed_batch"

// UpdateDeploymentPauseCanaryHold is the code of a deployment whose canary
// batch succeeded and that waits for a person to continue it. The Hub writes
// no boundary row for it either.
const UpdateDeploymentPauseCanaryHold = "canary_hold"

// UpdateHold is one hold with what it names. Reason is a person's own words,
// shown back and never parsed: the ring's pause reason, or the reason a person
// paused the deployment or its ring. Code is the boundary pause kind for a
// paused deployment, the exclusion reason for an excluded device and the job
// state for a device whose own job failed.
type UpdateHold struct {
	Kind         UpdateHoldKind `json:"kind"`
	DeploymentID *string        `json:"deployment_id"`
	Code         *string        `json:"code"`
	Reason       *string        `json:"reason"`
	PausedBy     *string        `json:"paused_by"`
	PausedAt     *time.Time     `json:"paused_at"`
	Sentence     string         `json:"sentence"`
}

// UpdateReportDeployment is the device's place in the newest OpenClaw
// deployment that planned it.
type UpdateReportDeployment struct {
	DeploymentID string    `json:"deployment_id"`
	Ring         string    `json:"ring"`
	State        string    `json:"state"`
	CreatedAt    time.Time `json:"created_at"`
	// BatchNo is 0 when the deployment left the device out.
	BatchNo int `json:"batch_no"`
	// JobState is null until the device's batch opens, and for an excluded
	// device.
	JobState *string `json:"job_state"`
	// Expedited is true when a person let this Stable deployment skip the
	// business-day wait after Canary.
	Expedited bool `json:"expedited"`
}

// UpdateReportRow is one active device. It is an allowlist: no host, address,
// unix user, notes or credential material.
type UpdateReportRow struct {
	MachineID   string      `json:"machine_id"`
	DisplayName string      `json:"display_name"`
	Ring        *string     `json:"ring"`
	State       state.State `json:"state"`
	Reporting   bool        `json:"reporting"`
	// DesiredVersion is the OpenClaw version the Hub last asked this device
	// for, through its ring or the device itself, whichever was asked last.
	// It is null when nothing was asked, when the ask was a removal, or when
	// the ask named no version.
	DesiredVersion *string `json:"desired_version"`
	// DesiredScope is "ring" or "machine"; null when nothing was asked.
	DesiredScope   *string `json:"desired_scope"`
	DesiredRemoval bool    `json:"desired_removal"`
	// RunningVersion is the OpenClaw version the device last reported running;
	// null when it never reported one.
	RunningVersion        *string                 `json:"running_version"`
	RunningReportedAt     *time.Time              `json:"running_reported_at"`
	LastDeployment        *UpdateReportDeployment `json:"last_deployment"`
	LastCheckinReceivedAt *time.Time              `json:"last_checkin_received_at"`
	Held                  bool                    `json:"held"`
	Holds                 []UpdateHold            `json:"holds"`
}

// UpdateReportFilter is the filter the rows were read with. Ring is null for
// every ring; "none" is the devices in no ring.
type UpdateReportFilter struct {
	Ring     *string `json:"ring"`
	HeldOnly bool    `json:"held_only"`
}

// UpdateReport is the whole read. Machines and Held count every active device
// before the filter; Rows holds the filtered rows, held devices first.
type UpdateReport struct {
	SchemaVersion int                `json:"schema_version"`
	EvaluatedAt   time.Time          `json:"evaluated_at"`
	Filter        UpdateReportFilter `json:"filter"`
	Machines      int                `json:"machines"`
	Held          int                `json:"held"`
	Rows          []UpdateReportRow  `json:"rows"`
	Caveat        string             `json:"caveat"`
}

// UpdateReportRequest filters the rows. Ring is "", "canary", "stable" or
// "none".
type UpdateReportRequest struct {
	Ring     string
	HeldOnly bool
}

// ValidUpdateReportRing says whether value is a ring filter this report takes.
func ValidUpdateReportRing(value string) bool {
	switch value {
	case "", "canary", "stable", UpdateReportRingNone:
		return true
	}
	return false
}

// UpdateReport reads every active device's update status at one instant.
func (s *Service) UpdateReport(req UpdateReportRequest, evaluatedAt time.Time) (UpdateReport, error) {
	if !ValidUpdateReportRing(req.Ring) {
		return UpdateReport{}, fmt.Errorf("%w: ring must be canary, stable or none", ErrInvalidUpdateReport)
	}
	snapshot, err := s.updateRingSnapshot(evaluatedAt)
	if err != nil {
		if errors.Is(err, ErrInvalidUpdateRingRead) {
			return UpdateReport{}, fmt.Errorf("%w: %v", ErrInvalidUpdateReport, err)
		}
		return UpdateReport{}, err
	}
	total := 0
	for _, members := range snapshot.members {
		total += len(members)
	}
	if total > MaxUpdateReportMachines {
		return UpdateReport{}, fmt.Errorf("%w: %d devices exceed the %d this report reads at once",
			ErrInvalidUpdateReport, total, MaxUpdateReportMachines)
	}
	intents, err := s.store.FleetInstallIntents()
	if err != nil {
		return UpdateReport{}, err
	}
	deployments, err := s.store.LatestMachineDeployments("openclaw", "openclaw")
	if err != nil {
		return UpdateReport{}, err
	}
	monitorOnly, err := s.store.MonitorOnlyMachines()
	if err != nil {
		return UpdateReport{}, err
	}
	blocked, err := s.store.ComplianceBlockedMachines()
	if err != nil {
		return UpdateReport{}, err
	}
	rings := map[string]store.UpdateRing{}
	for _, ring := range snapshot.rings {
		rings[ring.RingID] = ring
	}

	machines := make([]installMachine, 0, total)
	for ring, members := range snapshot.members {
		for _, member := range members {
			machines = append(machines, installMachine{MachineID: member.MachineID, DisplayName: member.DisplayName, Channel: ring})
		}
	}
	resolved := resolveInstallIntents(machines, intents)
	openclaw := installResourceKey{Kind: "openclaw", ID: "openclaw"}

	report := UpdateReport{
		SchemaVersion: UpdateReportSchemaVersion, EvaluatedAt: snapshot.evaluatedAt,
		Machines: total, Rows: []UpdateReportRow{}, Caveat: UpdateReportCaveat,
		Filter: UpdateReportFilter{HeldOnly: req.HeldOnly},
	}
	if req.Ring != "" {
		ring := req.Ring
		report.Filter.Ring = &ring
	}
	for ringID, members := range snapshot.members {
		for _, member := range members {
			row := UpdateReportRow{
				MachineID: member.MachineID, DisplayName: member.DisplayName, State: member.State,
				Reporting: member.Reporting, LastCheckinReceivedAt: member.LastCheckinReceivedAt,
				RunningVersion: member.OpenClawVersion, RunningReportedAt: member.OpenClawReportedAt,
				Holds: []UpdateHold{},
			}
			if ringID != "" {
				value := ringID
				row.Ring = &value
			}
			if intent, ok := resolved[member.MachineID][openclaw]; ok {
				scope := "machine"
				if intent.ScopeType == "channel" {
					scope = "ring"
				}
				row.DesiredScope = &scope
				if intent.Kind == model.PackageRemovalJobKind {
					row.DesiredRemoval = true
				} else if validDeploymentIdentifier(intent.Version, 128) {
					version := intent.Version
					row.DesiredVersion = &version
				}
			}
			if last, ok := deployments[member.MachineID]; ok {
				row.LastDeployment = updateReportDeployment(last)
			}
			row.Holds = updateReportHolds(row, ringID, rings[ringID], deployments[member.MachineID],
				monitorOnly[member.MachineID], blocked[member.MachineID])
			row.Held = len(row.Holds) > 0
			if row.Held {
				report.Held++
			}
			if !updateReportRowMatches(row, req) {
				continue
			}
			report.Rows = append(report.Rows, row)
		}
	}
	sortUpdateReportRows(report.Rows)
	return report, nil
}

func updateReportDeployment(last store.MachineLastDeployment) *UpdateReportDeployment {
	out := &UpdateReportDeployment{
		DeploymentID: last.DeploymentID, Ring: last.Channel, State: last.State,
		CreatedAt: last.CreatedAt.UTC(), BatchNo: last.BatchNo, Expedited: last.Expedited,
	}
	if last.JobID != "" && last.JobState != "" {
		value := string(last.JobState)
		out.JobState = &value
	}
	return out
}

// updateReportHolds lists what keeps a device from the next update. Holds on
// the device itself and its ring always count; holds from the newest
// deployment count only while the device does not already run the version it
// was asked for.
func updateReportHolds(row UpdateReportRow, ringID string, ring store.UpdateRing,
	last store.MachineLastDeployment, monitorOnly, noncompliant bool,
) []UpdateHold {
	holds := []UpdateHold{}
	if ringID == "" {
		holds = append(holds, UpdateHold{Kind: UpdateHoldNoRing,
			Sentence: "In no ring, so no deployment reaches this device."})
	}
	if monitorOnly {
		holds = append(holds, UpdateHold{Kind: UpdateHoldMonitorOnly,
			Sentence: "Monitor only: this device takes no jobs from the Hub."})
	}
	if noncompliant {
		holds = append(holds, UpdateHold{Kind: UpdateHoldNoncompliant,
			Sentence: "A compliance action is withholding new jobs from this device."})
	}
	if ringID != "" && ring.Paused {
		hold := UpdateHold{Kind: UpdateHoldRingPaused}
		reason, by := ring.PauseReason, ring.PausedBy
		hold.Reason, hold.PausedBy = &reason, &by
		if ring.PausedAt != nil {
			at := ring.PausedAt.UTC()
			hold.PausedAt = &at
		}
		hold.Sentence = fmt.Sprintf("The %s ring is paused: %s", updateReportRingTitle(ringID), reason)
		holds = append(holds, hold)
	}
	current := row.DesiredVersion != nil && row.RunningVersion != nil && *row.DesiredVersion == *row.RunningVersion
	if last.DeploymentID == "" || current {
		return holds
	}
	id := last.DeploymentID
	switch {
	case last.ExcludedReason != "":
		code := last.ExcludedReason
		holds = append(holds, UpdateHold{Kind: UpdateHoldExcluded, DeploymentID: &id, Code: &code,
			Sentence: fmt.Sprintf("Deployment %s left this device out of its plan: %s", id, updateReportExclusionText(code))})
	case last.State == store.DeploymentPaused && last.JobID == "":
		hold := UpdateHold{Kind: UpdateHoldDeploymentPaused, DeploymentID: &id}
		code := last.PauseKind
		if code == "" {
			code = UpdateDeploymentPauseFailedBatch
			if last.StuckJobs == 0 && last.PauseAfterCanary && last.OpenedBatch == 1 {
				code = UpdateDeploymentPauseCanaryHold
			}
		}
		hold.Code = &code
		switch code {
		case store.DeploymentPauseOperator:
			reason := last.PauseReason
			hold.Reason = &reason
			hold.Sentence = fmt.Sprintf("Deployment %s was paused by a person before this device's batch: %s", id, reason)
		case store.DeploymentPauseRing:
			reason := last.PauseReason
			hold.Reason = &reason
			hold.Sentence = fmt.Sprintf("Deployment %s stopped before this device's batch because its ring was paused: %s", id, reason)
		case UpdateDeploymentPauseFailedBatch:
			hold.Sentence = fmt.Sprintf("Deployment %s paused after a job in an earlier batch failed, before this device's batch.", id)
		case UpdateDeploymentPauseCanaryHold:
			hold.Sentence = fmt.Sprintf("Deployment %s paused after its canary batch succeeded and waits for Continue before this device's batch.", id)
		default:
			hold.Sentence = fmt.Sprintf("Deployment %s paused before this device's batch (%s).", id, code)
		}
		holds = append(holds, hold)
	case last.JobID != "" && updateReportJobStuck(last.JobState):
		code := string(last.JobState)
		holds = append(holds, UpdateHold{Kind: UpdateHoldJobFailed, DeploymentID: &id, Code: &code,
			Sentence: fmt.Sprintf("This device's job in deployment %s did not succeed: %s.", id, updateReportJobText(last.JobState))})
	}
	return holds
}

// updateReportJobStuck is true for the job states that end a device's part
// in a deployment without the update.
func updateReportJobStuck(state deploy.JobState) bool {
	switch state {
	case deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention:
		return true
	}
	return false
}

func updateReportJobText(state deploy.JobState) string {
	switch state {
	case deploy.Failed:
		return "it failed"
	case deploy.Rejected:
		return "the device rejected it"
	case deploy.LeaseExpired:
		return "its lease expired before the device reported back"
	case deploy.ManualIntervention:
		return "it needs manual intervention"
	}
	return string(state)
}

func updateReportRingTitle(ring string) string {
	switch ring {
	case "canary":
		return "Canary"
	case "stable":
		return "Stable"
	}
	return ring
}

func updateReportExclusionText(code string) string {
	switch code {
	case "conflict":
		return "another OpenClaw job for it had not ended."
	case "missing_package":
		return "its Node version does not meet the release's requirement."
	case "unknown_node":
		return "its Node version is unknown."
	case "noncompliant":
		return "a compliance action was withholding new jobs."
	}
	return code + "."
}

func updateReportRowMatches(row UpdateReportRow, req UpdateReportRequest) bool {
	if req.HeldOnly && !row.Held {
		return false
	}
	switch req.Ring {
	case "":
		return true
	case UpdateReportRingNone:
		return row.Ring == nil
	default:
		return row.Ring != nil && *row.Ring == req.Ring
	}
}

// sortUpdateReportRows puts held devices first, then Canary, Stable and no
// ring, then by name.
func sortUpdateReportRows(rows []UpdateReportRow) {
	ringOrder := func(row UpdateReportRow) int {
		if row.Ring == nil {
			return 3
		}
		if *row.Ring == "canary" {
			return 1
		}
		return 2
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Held != rows[j].Held {
			return rows[i].Held
		}
		if a, b := ringOrder(rows[i]), ringOrder(rows[j]); a != b {
			return a < b
		}
		if rows[i].DisplayName != rows[j].DisplayName {
			return rows[i].DisplayName < rows[j].DisplayName
		}
		return rows[i].MachineID < rows[j].MachineID
	})
}

// ParseUpdateReportQuery reads the two filters from a raw query string. Each
// may appear at most once; any other key is refused so a typo never reads as
// the whole fleet.
func ParseUpdateReportQuery(rawQuery string) (UpdateReportRequest, error) {
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return UpdateReportRequest{}, fmt.Errorf("%w: query encoding is invalid", ErrInvalidUpdateReport)
	}
	var req UpdateReportRequest
	for key, raw := range values {
		if len(raw) != 1 {
			return UpdateReportRequest{}, fmt.Errorf("%w: %s must appear once", ErrInvalidUpdateReport, key)
		}
		switch key {
		case "ring":
			if raw[0] == "" || !ValidUpdateReportRing(raw[0]) {
				return UpdateReportRequest{}, fmt.Errorf("%w: ring must be canary, stable or none", ErrInvalidUpdateReport)
			}
			req.Ring = raw[0]
		case "held":
			if raw[0] != "1" {
				return UpdateReportRequest{}, fmt.Errorf("%w: held takes only 1", ErrInvalidUpdateReport)
			}
			req.HeldOnly = true
		default:
			return UpdateReportRequest{}, fmt.Errorf("%w: unknown query parameter %q", ErrInvalidUpdateReport, key)
		}
	}
	return req, nil
}

// UpdateReportExportPath is where the filtered rows can be taken away.
func UpdateReportExportPath(req UpdateReportRequest) string {
	values := []string{}
	if req.Ring != "" {
		values = append(values, "ring="+req.Ring)
	}
	if req.HeldOnly {
		values = append(values, "held=1")
	}
	if len(values) == 0 {
		return "/reports/updates.csv"
	}
	return "/reports/updates.csv?" + strings.Join(values, "&")
}

// UpdateReportCSV exports exactly the rows the page shows, one per device.
func UpdateReportCSV(report UpdateReport) ReportCSVDocument {
	document := ReportCSVDocument{
		Filename: "ai-intune-updates.csv",
		Caveat:   UpdateReportCaveat,
		Columns: []ReportCSVColumn{
			{Key: "machine", Header: "Device"},
			{Key: "machine_id", Header: "machine_id"},
			{Key: "ring", Header: "Ring"},
			{Key: "desired_version", Header: "Desired OpenClaw version"},
			{Key: "desired_scope", Header: "Asked through"},
			{Key: "running_version", Header: "Running version"},
			{Key: "running_reported_at", Header: "Running version reported"},
			{Key: "last_deployment", Header: "Last deployment"},
			{Key: "last_deployment_state", Header: "Last deployment state"},
			{Key: "expedited", Header: "Skipped the Stable wait"},
			{Key: "job_state", Header: "This device's job"},
			{Key: "held", Header: "Held"},
			{Key: "holds", Header: "What holds it"},
			{Key: "last_checkin", Header: "Last check-in"},
		},
	}
	for _, row := range report.Rows {
		ring, desired, scope, running := "", "", "", ""
		if row.Ring != nil {
			ring = updateReportRingTitle(*row.Ring)
		}
		switch {
		case row.DesiredRemoval:
			desired = "Remove"
		case row.DesiredVersion != nil:
			desired = *row.DesiredVersion
		}
		if row.DesiredScope != nil {
			scope = *row.DesiredScope
		}
		if row.RunningVersion != nil {
			running = *row.RunningVersion
		}
		deployment, deploymentState, jobState, expedited := "", "", "", ""
		if last := row.LastDeployment; last != nil {
			deployment, deploymentState, expedited = last.DeploymentID, last.State, reportCSVBool(last.Expedited)
			if last.JobState != nil {
				jobState = *last.JobState
			}
		}
		sentences := make([]string, 0, len(row.Holds))
		for _, hold := range row.Holds {
			sentences = append(sentences, hold.Sentence)
		}
		document.Rows = append(document.Rows, []string{
			row.DisplayName, row.MachineID, ring, desired, scope, running,
			ReportCSVOptionalTime(row.RunningReportedAt), deployment, deploymentState, expedited, jobState,
			reportCSVBool(row.Held), strings.Join(sentences, " "), ReportCSVOptionalTime(row.LastCheckinReceivedAt),
		})
	}
	return document
}
