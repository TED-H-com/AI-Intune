package operatorclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// UpdateRings reads both update rings and the active machines in no ring,
// the same read as the console's Updates > Rings page.
func (c *Client) UpdateRings(ctx context.Context) (operator.UpdateRingsResult, error) {
	var result operator.UpdateRingsResult
	if err := c.getUpdateRingDocument(ctx, "/v1/operator/update-rings", "update rings", &result); err != nil {
		return operator.UpdateRingsResult{}, err
	}
	if err := validateUpdateRingsResult(result); err != nil {
		return operator.UpdateRingsResult{}, err
	}
	return result, nil
}

// UpdateRing reads one ring with its members and recent deployments.
func (c *Client) UpdateRing(ctx context.Context, ring string) (operator.UpdateRingResult, error) {
	if ring != "canary" && ring != "stable" {
		return operator.UpdateRingResult{}, errors.New("operator client: update ring must be canary or stable")
	}
	var result operator.UpdateRingResult
	if err := c.getUpdateRingDocument(ctx, "/v1/operator/update-rings/"+url.PathEscape(ring), "update ring", &result); err != nil {
		return operator.UpdateRingResult{}, err
	}
	if err := validateUpdateRingResult(result, ring); err != nil {
		return operator.UpdateRingResult{}, err
	}
	return result, nil
}

func (c *Client) getUpdateRingDocument(ctx context.Context, path, name string, target any) error {
	req, err := c.newOperatorRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	response, err := c.doRaw(req)
	if err != nil {
		return err
	}
	if response.status != http.StatusOK {
		return fmt.Errorf("operator client: %s returned HTTP %d", name, response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return err
	}
	return decodeStrictJSONDocument(response.body, name, target)
}

func validateUpdateRingsResult(result operator.UpdateRingsResult) error {
	if err := validateUpdateRingEnvelope(result.SchemaVersion, result.Consistency, result.EvaluatedAt); err != nil {
		return err
	}
	if len(result.Rings) != 2 || result.Rings[0].Ring != "canary" || result.Rings[1].Ring != "stable" {
		return errors.New("operator client: update rings must list canary then stable")
	}
	if result.NoRing == nil {
		return errors.New("operator client: update rings no_ring is missing")
	}
	for i, ring := range result.Rings {
		if ring.Ordinal != i {
			return fmt.Errorf("operator client: update ring %s has ordinal %d", ring.Ring, ring.Ordinal)
		}
		if err := validateUpdateRingSummary(ring); err != nil {
			return err
		}
	}
	return validateUpdateRingMembers(result.NoRing)
}

func validateUpdateRingResult(result operator.UpdateRingResult, ring string) error {
	if err := validateUpdateRingEnvelope(result.SchemaVersion, result.Consistency, result.EvaluatedAt); err != nil {
		return err
	}
	if result.Ring.Ring != ring {
		return fmt.Errorf("operator client: asked for the %s ring and got %q", ring, result.Ring.Ring)
	}
	if err := validateUpdateRingSummary(result.Ring); err != nil {
		return err
	}
	if result.Members == nil || result.RecentDeployments == nil {
		return errors.New("operator client: update ring members or recent_deployments is missing")
	}
	if len(result.Members) != result.Ring.MemberCount {
		return errors.New("operator client: update ring member_count does not match its members")
	}
	if len(result.RecentDeployments) > operator.MaxUpdateRingRecentDeployments || result.NoRingCount < 0 {
		return errors.New("operator client: update ring counts are out of range")
	}
	for _, item := range result.RecentDeployments {
		if err := validateUpdateRingDeployment(item, ring); err != nil {
			return err
		}
	}
	return validateUpdateRingMembers(result.Members)
}

func validateUpdateRingEnvelope(schema int, consistency string, evaluatedAt time.Time) error {
	if schema != operator.UpdateRingsSchemaVersion {
		return fmt.Errorf("operator client: update rings schema_version %d is not %d", schema, operator.UpdateRingsSchemaVersion)
	}
	if consistency != operator.UpdateReadConsistencyLive {
		return fmt.Errorf("operator client: update rings consistency %q is not %q", consistency, operator.UpdateReadConsistencyLive)
	}
	return requireUTCUpdateRingTime(&evaluatedAt, "evaluated_at", true)
}

func validateUpdateRingSummary(ring operator.UpdateRingSummary) error {
	if ring.Revision <= 0 || ring.MemberCount < 0 || ring.ReportingCount < 0 || ring.ReportingCount > ring.MemberCount {
		return fmt.Errorf("operator client: update ring %s has counts out of range", ring.Ring)
	}
	if err := requireUTCUpdateRingTime(&ring.UpdatedAt, "updated_at", true); err != nil {
		return err
	}
	if (ring.Ring == "stable") != (ring.SoakBusinessDays != nil) {
		return fmt.Errorf("operator client: update ring %s soak_business_days is set on the wrong ring", ring.Ring)
	}
	if ring.SoakBusinessDays != nil && (*ring.SoakBusinessDays < 1 || *ring.SoakBusinessDays > 10) {
		return fmt.Errorf("operator client: update ring %s soak_business_days is out of range", ring.Ring)
	}
	if ring.Paused != (ring.Pause != nil) {
		return fmt.Errorf("operator client: update ring %s paused does not match its pause", ring.Ring)
	}
	if ring.Pause != nil {
		if ring.Pause.PausedBy == "" || ring.Pause.Reason == "" {
			return fmt.Errorf("operator client: update ring %s pause is missing who or why", ring.Ring)
		}
		if err := requireUTCUpdateRingTime(&ring.Pause.PausedAt, "pause.paused_at", true); err != nil {
			return err
		}
	}
	if ring.ActiveDeployments == nil {
		return fmt.Errorf("operator client: update ring %s active_deployments is missing", ring.Ring)
	}
	for _, item := range ring.ActiveDeployments {
		if err := validateUpdateRingDeployment(item, ring.Ring); err != nil {
			return err
		}
	}
	if item := ring.LatestDeployment; item != nil {
		return validateUpdateRingDeployment(*item, ring.Ring)
	}
	return nil
}

func validateUpdateRingDeployment(item operator.DeploymentSummary, ring string) error {
	if item.Channel != ring {
		return fmt.Errorf("operator client: update ring %s lists a deployment of another ring", ring)
	}
	return validateDeploymentSummary(item)
}

func validateUpdateRingMembers(members []operator.UpdateRingMember) error {
	seen := make(map[string]struct{}, len(members))
	for _, member := range members {
		if member.MachineID == "" {
			return errors.New("operator client: update ring member is missing its machine")
		}
		if _, dup := seen[member.MachineID]; dup {
			return fmt.Errorf("operator client: update ring lists %s twice", member.MachineID)
		}
		seen[member.MachineID] = struct{}{}
		if member.State == "" {
			return fmt.Errorf("operator client: update ring member %s has no state", member.MachineID)
		}
		if member.OpenClawVersion != nil && (*member.OpenClawVersion == "" || member.OpenClawReportedAt == nil) {
			return fmt.Errorf("operator client: update ring member %s has an OpenClaw version without its report", member.MachineID)
		}
		for field, value := range map[string]*time.Time{
			"enrolled_at": member.EnrolledAt, "last_checkin_received_at": member.LastCheckinReceivedAt,
			"openclaw_reported_at": member.OpenClawReportedAt,
		} {
			if err := requireUTCUpdateRingTime(value, field, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func requireUTCUpdateRingTime(value *time.Time, field string, required bool) error {
	if value == nil || value.IsZero() {
		if required || value != nil {
			return fmt.Errorf("operator client: update rings %s is missing", field)
		}
		return nil
	}
	if _, offset := value.Zone(); offset != 0 {
		return fmt.Errorf("operator client: update rings %s must be UTC", field)
	}
	return nil
}
