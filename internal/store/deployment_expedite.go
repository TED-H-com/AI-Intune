package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
)

// An expedite sends one OpenClaw version to Stable before the business-day
// wait after its canary ends. It is its own operator action, so the
// operator routes that start one can ask for a fresh second factor, and its
// own audit action, so the history says plainly that the wait was skipped.
// The expedite gate skips the wait and nothing else.

const (
	// OperatorCodeDeploymentExpediteNotNeeded refuses an expedite when the
	// plain gate already lets the version into Stable. A plain create says
	// the same thing without recording that a wait was skipped.
	OperatorCodeDeploymentExpediteNotNeeded = "DEPLOYMENT_EXPEDITE_NOT_NEEDED"

	operatorDeploymentExpediteOperation = "deployment-expedite:v1"
)

// ErrDeploymentExpediteNotNeeded is the store error behind
// OperatorCodeDeploymentExpediteNotNeeded.
var ErrDeploymentExpediteNotNeeded = errors.New("store: the stable wait is already over, so there is nothing to expedite")

// DeploymentExpedite is the record that one Stable deployment skipped the
// wait after the canary it names.
type DeploymentExpedite struct {
	DeploymentID       string `json:"deployment_id"`
	CanaryDeploymentID string `json:"canary_deployment_id"`
	Reason             string `json:"reason"`
	ApprovedBy         string `json:"approved_by"`
	// ApprovedAt is when the expedite was approved. A retry that inherited
	// it keeps the original approval time and person.
	ApprovedAt          time.Time `json:"approved_at"`
	SkippedBusinessDays int       `json:"skipped_business_days"`
	// SkippedUntil is when the wait would have ended.
	SkippedUntil time.Time `json:"skipped_until"`
	// InheritedFrom is the deployment this one retries, when the expedite
	// came from it rather than from its own approval.
	InheritedFrom string `json:"inherited_from,omitempty"`
}

// StableExpediteDecisions is the Stable gate read twice from the same
// facts: Plain is the ordinary gate and Expedite skips only the wait.
type StableExpediteDecisions struct {
	Plain    rollout.PromoteDecision
	Expedite rollout.PromoteDecision
}

// PreviewStableOpenClawExpedite reads both gates for one version, counting
// business days in the Hub host's own time zone, as every Stable write does.
func (s *Store) PreviewStableOpenClawExpedite(version, digest string, now time.Time) (StableExpediteDecisions, error) {
	loc, err := hubCalendarLocation()
	if err != nil {
		locked := hubTimeZoneLocked(err)
		return StableExpediteDecisions{Plain: locked, Expedite: locked}, nil
	}
	return s.previewStableOpenClawExpediteAt(version, digest, now, loc)
}

func (s *Store) previewStableOpenClawExpediteAt(version, digest string, now time.Time, loc *time.Location) (StableExpediteDecisions, error) {
	facts, err := s.PromoteFacts(version, digest, now)
	if err != nil {
		return StableExpediteDecisions{}, fmt.Errorf("store: read promote facts: %w", err)
	}
	return StableExpediteDecisions{
		Plain:    rollout.PromoteGate(facts, now, loc),
		Expedite: rollout.ExpediteGate(facts, now, loc),
	}, nil
}

// hubTimeZoneLocked is the locked decision when the Hub's own time zone
// cannot be read: no business day can be counted, so nothing is allowed.
func hubTimeZoneLocked(err error) rollout.PromoteDecision {
	return rollout.PromoteDecision{Reasons: []string{
		rollout.Say(phrase.P(rollout.SayHubTimeZone, err.Error())),
	}}
}

// ApplyOperatorDeploymentExpedite creates a Stable deployment that skips
// the business-day wait after its canary. Audit.Reason is the person's
// reason and is required. Prepare fills Deployment exactly as for create.
func (s *Store) ApplyOperatorDeploymentExpedite(req OperatorDeploymentRequest, prepare OperatorDeploymentPrepare) (OperatorDeploymentResult, error) {
	return s.applyOperatorDeployment(operatorDeploymentExpedite, req, prepare)
}

// DeploymentExpediteByID returns the expedite recorded for a deployment.
// found is false for a deployment that waited the usual way.
func (s *Store) DeploymentExpediteByID(deploymentID string) (DeploymentExpedite, bool, error) {
	return deploymentExpediteTx(s.db, deploymentID)
}

type expediteQueryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

func deploymentExpediteTx(q expediteQueryRower, deploymentID string) (DeploymentExpedite, bool, error) {
	var e DeploymentExpedite
	var approvedAt, skippedUntil string
	var inherited sql.NullString
	err := q.QueryRow(`SELECT deployment_id,canary_deployment_id,reason,approved_by_subject,approved_at,
 skipped_business_days,skipped_until,inherited_from
 FROM deployment_expedites WHERE deployment_id=?`, deploymentID).Scan(
		&e.DeploymentID, &e.CanaryDeploymentID, &e.Reason, &e.ApprovedBy, &approvedAt,
		&e.SkippedBusinessDays, &skippedUntil, &inherited)
	if errors.Is(err, sql.ErrNoRows) {
		return DeploymentExpedite{}, false, nil
	}
	if err != nil {
		return DeploymentExpedite{}, false, fmt.Errorf("store: read deployment expedite: %w", err)
	}
	e.ApprovedAt, e.SkippedUntil, e.InheritedFrom = parseTime(approvedAt), parseTime(skippedUntil), inherited.String
	if e.ApprovedAt.IsZero() || e.SkippedUntil.IsZero() {
		return DeploymentExpedite{}, false, fmt.Errorf("store: deployment expedite %s has an unreadable time", deploymentID)
	}
	return e, true, nil
}

func insertDeploymentExpediteTx(tx dbTx, e DeploymentExpedite) error {
	var inherited any
	if e.InheritedFrom != "" {
		inherited = e.InheritedFrom
	}
	if _, err := tx.Exec(`INSERT INTO deployment_expedites
 (deployment_id,canary_deployment_id,reason,approved_by_subject,approved_at,
  skipped_business_days,skipped_until,inherited_from)
 VALUES (?,?,?,?,?,?,?,?)`, e.DeploymentID, e.CanaryDeploymentID, e.Reason, e.ApprovedBy,
		fmtTime(e.ApprovedAt), e.SkippedBusinessDays, fmtTime(e.SkippedUntil), inherited); err != nil {
		return fmt.Errorf("store: record deployment expedite: %w", err)
	}
	return nil
}

// validExpediteReason is the same rule as every other operator reason:
// present, at most 500 characters, and no leading or trailing spaces.
func validExpediteReason(reason string) bool {
	trimmed, err := boundedtext.Reason(reason)
	return err == nil && trimmed != "" && trimmed == reason
}

// createOperatorExpediteTx creates the deployment under the expedite gate
// and records what it skipped. It refuses when the plain gate already
// passes, so an expedite is only ever recorded for a wait that was
// actually skipped.
func (s *Store) createOperatorExpediteTx(tx dbTx, n NewDeployment, reason string, now time.Time) (Deployment, []Job, error) {
	if n.RetryOf != "" || n.Channel != "stable" {
		return Deployment{}, nil, ErrDeploymentPreviewStale
	}
	version, digest, err := stableOpenClawMaterial(n)
	if err != nil {
		return Deployment{}, nil, err
	}
	decisions, err := s.PreviewStableOpenClawExpedite(version, digest, now)
	if err != nil {
		return Deployment{}, nil, err
	}
	if decisions.Plain.Allowed {
		return Deployment{}, nil, ErrDeploymentExpediteNotNeeded
	}
	if !decisions.Expedite.Allowed || !decisions.Expedite.SoakSkipped {
		return Deployment{}, nil, fmt.Errorf("%w: %s", ErrPromoteLocked, decisions.Expedite.Summary())
	}
	d, jobs, err := createDeploymentTx(tx, n, now)
	if err != nil {
		return Deployment{}, nil, err
	}
	if err := insertDeploymentExpediteTx(tx, DeploymentExpedite{
		DeploymentID: d.DeploymentID, CanaryDeploymentID: decisions.Expedite.CanaryDeploymentID(),
		Reason: reason, ApprovedBy: n.CreatedBy, ApprovedAt: now,
		SkippedBusinessDays: decisions.Expedite.SoakBusinessDays(),
		SkippedUntil:        decisions.Expedite.SkippedUntil,
	}); err != nil {
		return Deployment{}, nil, err
	}
	return d, jobs, nil
}

// stableDeploymentDecisionTx is the Stable gate for one deployment. It is
// the plain gate unless the deployment carries an expedite for the canary
// that is still the newest for its version; a newer canary brings the full
// wait back.
func (s *Store) stableDeploymentDecisionTx(tx dbTx, deploymentID, version, digest string, now time.Time) (rollout.PromoteDecision, error) {
	loc, err := hubCalendarLocation()
	if err != nil {
		return hubTimeZoneLocked(err), nil
	}
	return s.stableDeploymentDecisionAtTx(tx, deploymentID, version, digest, now, loc)
}

func (s *Store) stableDeploymentDecisionAtTx(tx dbTx, deploymentID, version, digest string, now time.Time, loc *time.Location) (rollout.PromoteDecision, error) {
	decisions, err := s.previewStableOpenClawExpediteAt(version, digest, now, loc)
	if err != nil {
		return rollout.PromoteDecision{}, err
	}
	if decisions.Plain.Allowed || deploymentID == "" {
		return decisions.Plain, nil
	}
	expedite, found, err := deploymentExpediteTx(tx, deploymentID)
	if err != nil {
		return rollout.PromoteDecision{}, err
	}
	if !found || expedite.CanaryDeploymentID != decisions.Expedite.CanaryDeploymentID() {
		return decisions.Plain, nil
	}
	return decisions.Expedite, nil
}

// inheritDeploymentExpediteTx lets the retry of an expedited deployment
// open under the same expedite while the canary it was approved against is
// still the newest. The copy names the deployment it came from.
func (s *Store) inheritDeploymentExpediteTx(tx dbTx, n NewDeployment, now time.Time) (rollout.PromoteDecision, *DeploymentExpedite, error) {
	version, digest, err := stableOpenClawMaterial(n)
	if err != nil {
		return rollout.PromoteDecision{}, nil, err
	}
	decisions, err := s.PreviewStableOpenClawExpedite(version, digest, now)
	if err != nil {
		return rollout.PromoteDecision{}, nil, err
	}
	if decisions.Plain.Allowed || n.RetryOf == "" {
		return decisions.Plain, nil, nil
	}
	parent, found, err := deploymentExpediteTx(tx, n.RetryOf)
	if err != nil {
		return rollout.PromoteDecision{}, nil, err
	}
	if !found || parent.CanaryDeploymentID != decisions.Expedite.CanaryDeploymentID() ||
		!decisions.Expedite.Allowed {
		return decisions.Plain, nil, nil
	}
	inherited := parent
	inherited.InheritedFrom = n.RetryOf
	inherited.SkippedBusinessDays = decisions.Expedite.SoakBusinessDays()
	inherited.SkippedUntil = decisions.Expedite.SkippedUntil
	return decisions.Expedite, &inherited, nil
}
