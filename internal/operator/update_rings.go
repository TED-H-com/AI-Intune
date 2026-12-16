package operator

import (
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	UpdateRingsSchemaVersion = 1
	// MaxUpdateRingRecentDeployments is how many past deployments one ring's
	// read lists, newest first.
	MaxUpdateRingRecentDeployments = 10
	// maxUpdateRingActiveDeployments bounds the running and paused deployments
	// one ring lists. One active deployment per resource is the rule, so more
	// than a handful means several resources roll out at once.
	maxUpdateRingActiveDeployments = 20
)

var (
	ErrInvalidUpdateRingRead = errors.New("operator: invalid update ring read")
	ErrUnknownUpdateRing     = errors.New("operator: update ring must be canary or stable")
)

// UpdateRingPause says who paused a ring, when and why. The reason is the
// person's own words, shown back and never parsed.
type UpdateRingPause struct {
	PausedAt time.Time `json:"paused_at"`
	PausedBy string    `json:"paused_by"`
	Reason   string    `json:"reason"`
}

// UpdateRingMember is one active machine in a ring, or in no ring. It is an
// allowlist: no host, address, unix user, notes or credential material.
type UpdateRingMember struct {
	MachineID             string      `json:"machine_id"`
	DisplayName           string      `json:"display_name"`
	State                 state.State `json:"state"`
	EnrolledAt            *time.Time  `json:"enrolled_at"`
	Reporting             bool        `json:"reporting"`
	LastCheckinReceivedAt *time.Time  `json:"last_checkin_received_at"`
	// OpenClawVersion is the running OpenClaw version the machine last
	// reported; null when it never reported one.
	OpenClawVersion    *string    `json:"openclaw_version"`
	OpenClawReportedAt *time.Time `json:"openclaw_reported_at"`
}

// UpdateRingSummary is one ring's settings, how many machines it holds and
// what is rolling out to it.
type UpdateRingSummary struct {
	Ring    string `json:"ring"`
	Ordinal int    `json:"ordinal"`
	// SoakBusinessDays is set on Stable only: how many business days Stable
	// waits after the Canary deployment for the same version finished.
	SoakBusinessDays *int             `json:"soak_business_days"`
	Paused           bool             `json:"paused"`
	Pause            *UpdateRingPause `json:"pause"`
	Revision         int64            `json:"revision"`
	UpdatedAt        time.Time        `json:"updated_at"`
	MemberCount      int              `json:"member_count"`
	ReportingCount   int              `json:"reporting_count"`
	// ActiveDeployments are the ring's running and paused deployments,
	// newest first.
	ActiveDeployments []DeploymentSummary `json:"active_deployments"`
	LatestDeployment  *DeploymentSummary  `json:"latest_deployment"`
}

// UpdateRingsResult lists both rings in their order and the active machines
// in no ring, which no deployment reaches.
type UpdateRingsResult struct {
	SchemaVersion int                 `json:"schema_version"`
	Consistency   string              `json:"consistency"`
	EvaluatedAt   time.Time           `json:"evaluated_at"`
	Rings         []UpdateRingSummary `json:"rings"`
	NoRing        []UpdateRingMember  `json:"no_ring"`
}

// UpdateRingResult is one ring with its members and its recent deployments.
type UpdateRingResult struct {
	SchemaVersion     int                 `json:"schema_version"`
	Consistency       string              `json:"consistency"`
	EvaluatedAt       time.Time           `json:"evaluated_at"`
	Ring              UpdateRingSummary   `json:"ring"`
	Members           []UpdateRingMember  `json:"members"`
	RecentDeployments []DeploymentSummary `json:"recent_deployments"`
	NoRingCount       int                 `json:"no_ring_count"`
}

// UpdateRings reads both rings at one evaluation instant: their settings,
// member counts, active and latest deployments, and the machines in no ring.
func (s *Service) UpdateRings(evaluatedAt time.Time) (UpdateRingsResult, error) {
	snapshot, err := s.updateRingSnapshot(evaluatedAt)
	if err != nil {
		return UpdateRingsResult{}, err
	}
	result := UpdateRingsResult{
		SchemaVersion: UpdateRingsSchemaVersion, Consistency: UpdateReadConsistencyLive,
		EvaluatedAt: snapshot.evaluatedAt, Rings: make([]UpdateRingSummary, 0, len(snapshot.rings)),
		NoRing: snapshot.members[""],
	}
	for _, ring := range snapshot.rings {
		summary, err := s.updateRingSummary(ring, snapshot.members[ring.RingID], snapshot.evaluatedAt)
		if err != nil {
			return UpdateRingsResult{}, err
		}
		result.Rings = append(result.Rings, summary)
	}
	return result, nil
}

// UpdateRing reads one ring with its members and recent deployments.
func (s *Service) UpdateRing(ringID string, evaluatedAt time.Time) (UpdateRingResult, error) {
	if ringID != "canary" && ringID != "stable" {
		return UpdateRingResult{}, ErrUnknownUpdateRing
	}
	snapshot, err := s.updateRingSnapshot(evaluatedAt)
	if err != nil {
		return UpdateRingResult{}, err
	}
	var ring store.UpdateRing
	for _, candidate := range snapshot.rings {
		if candidate.RingID == ringID {
			ring = candidate
		}
	}
	summary, err := s.updateRingSummary(ring, snapshot.members[ringID], snapshot.evaluatedAt)
	if err != nil {
		return UpdateRingResult{}, err
	}
	recent, err := s.ListDeployments(DeploymentListRequest{Channel: ringID, Limit: MaxUpdateRingRecentDeployments}, snapshot.evaluatedAt)
	if err != nil {
		return UpdateRingResult{}, err
	}
	return UpdateRingResult{
		SchemaVersion: UpdateRingsSchemaVersion, Consistency: UpdateReadConsistencyLive,
		EvaluatedAt: snapshot.evaluatedAt, Ring: summary, Members: snapshot.members[ringID],
		RecentDeployments: recent.Items, NoRingCount: len(snapshot.members[""]),
	}, nil
}

type updateRingSnapshot struct {
	evaluatedAt time.Time
	rings       []store.UpdateRing
	// members maps a ring to its active machines; "" holds the machines in
	// no ring. Every key is present, so an empty ring reads as [].
	members map[string][]UpdateRingMember
}

func (s *Service) updateRingSnapshot(evaluatedAt time.Time) (updateRingSnapshot, error) {
	if s == nil || s.store == nil || evaluatedAt.IsZero() {
		return updateRingSnapshot{}, fmt.Errorf("%w: store and evaluated_at are required", ErrInvalidUpdateRingRead)
	}
	evaluatedAt = evaluatedAt.UTC()
	rings, err := s.store.UpdateRings()
	if err != nil {
		return updateRingSnapshot{}, err
	}
	overview, err := s.store.Overview(evaluatedAt)
	if err != nil {
		return updateRingSnapshot{}, err
	}
	snapshot := updateRingSnapshot{evaluatedAt: evaluatedAt, rings: rings, members: map[string][]UpdateRingMember{
		"": {}, "canary": {}, "stable": {},
	}}
	ids := make([]string, 0, len(overview.Machines))
	for _, row := range overview.Machines {
		ids = append(ids, row.MachineID)
	}
	installs, err := s.store.LatestOpenClawInstallObservationsAt(ids, evaluatedAt)
	if err != nil {
		return updateRingSnapshot{}, err
	}
	// The overview lists the registry, not the observations: a machine that
	// never reported is still a member, and shows as never reported.
	for _, summary := range machineSummariesFrom(overview, evaluatedAt) {
		if summary.RetiredAt != nil || summary.State == nil {
			continue
		}
		ring := ""
		if summary.Channel != nil {
			ring = *summary.Channel
		}
		if _, known := snapshot.members[ring]; !known {
			// A channel the Hub does not know is not a ring; the machine page
			// shows the raw value. It is counted with no ring because no
			// deployment reaches it either.
			ring = ""
		}
		member := UpdateRingMember{
			MachineID: summary.MachineID, DisplayName: summary.DisplayName, State: *summary.State,
			EnrolledAt: summary.EnrolledAt, Reporting: summary.Reporting != nil && *summary.Reporting,
			LastCheckinReceivedAt: summary.LastCheckinReceivedAt,
		}
		if observation, ok := installs[summary.MachineID]; ok && !observation.ReceivedAt.IsZero() {
			receivedAt := observation.ReceivedAt.UTC()
			member.OpenClawReportedAt = &receivedAt
			if install := observation.Install; install != nil && validDeploymentIdentifier(install.RunningDirVersion, 128) {
				value := install.RunningDirVersion
				member.OpenClawVersion = &value
			}
		}
		snapshot.members[ring] = append(snapshot.members[ring], member)
	}
	return snapshot, nil
}

func (s *Service) updateRingSummary(ring store.UpdateRing, members []UpdateRingMember, evaluatedAt time.Time) (UpdateRingSummary, error) {
	summary := UpdateRingSummary{
		Ring: ring.RingID, Ordinal: ring.Ordinal, Paused: ring.Paused, Revision: ring.Revision,
		UpdatedAt: ring.UpdatedAt.UTC(), MemberCount: len(members), ActiveDeployments: []DeploymentSummary{},
	}
	if ring.RingID == "stable" {
		soak := ring.SoakBusinessDays
		summary.SoakBusinessDays = &soak
	}
	if ring.Paused && ring.PausedAt != nil {
		summary.Pause = &UpdateRingPause{PausedAt: ring.PausedAt.UTC(), PausedBy: ring.PausedBy, Reason: ring.PauseReason}
	}
	for _, member := range members {
		if member.Reporting {
			summary.ReportingCount++
		}
	}
	active, err := s.ListDeployments(DeploymentListRequest{
		Channel: ring.RingID, States: []string{store.DeploymentRunning, store.DeploymentPaused}, Limit: maxUpdateRingActiveDeployments,
	}, evaluatedAt)
	if err != nil {
		return UpdateRingSummary{}, err
	}
	summary.ActiveDeployments = append(summary.ActiveDeployments, active.Items...)
	latest, err := s.ListDeployments(DeploymentListRequest{Channel: ring.RingID, Limit: 1}, evaluatedAt)
	if err != nil {
		return UpdateRingSummary{}, err
	}
	if len(latest.Items) == 1 {
		item := latest.Items[0]
		summary.LatestDeployment = &item
	}
	return summary, nil
}
