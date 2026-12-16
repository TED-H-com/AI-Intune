package operatorclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// FleetHealth reads the fleet-wide checks the dashboard shows: evidence
// pipelines that went quiet, machines where more than one Agent reports, and
// the Hub's own log. Each section says on its own whether it could be read.
func (c *Client) FleetHealth(ctx context.Context) (operator.FleetHealthResult, error) {
	req, err := c.newOperatorRequest(ctx, http.MethodGet, "/v1/operator/fleet-health", nil)
	if err != nil {
		return operator.FleetHealthResult{}, err
	}
	response, err := c.doRaw(req)
	if err != nil {
		return operator.FleetHealthResult{}, err
	}
	if response.status != http.StatusOK {
		return operator.FleetHealthResult{}, fmt.Errorf("operator client: fleet health returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return operator.FleetHealthResult{}, err
	}
	var result operator.FleetHealthResult
	if err := decodeStrictJSONDocument(response.body, "fleet health", &result); err != nil {
		return operator.FleetHealthResult{}, err
	}
	if err := validateFleetHealthResult(result); err != nil {
		return operator.FleetHealthResult{}, err
	}
	return result, nil
}

func validateFleetHealthResult(result operator.FleetHealthResult) error {
	if result.SchemaVersion != operator.FleetHealthSchemaVersion {
		return fmt.Errorf("operator client: fleet health schema_version %d is not %d", result.SchemaVersion, operator.FleetHealthSchemaVersion)
	}
	if err := requireUTCFleetHealthTime(result.EvaluatedAt, "evaluated_at"); err != nil {
		return err
	}
	dead := result.DeadSignals
	if dead.Items == nil || dead.WindowSeconds <= 0 || dead.MinRows <= 0 || (!dead.Available && len(dead.Items) != 0) {
		return errors.New("operator client: fleet health dead_signals section is inconsistent")
	}
	for _, item := range dead.Items {
		if item.MachineID == "" || item.Table == "" || item.Column == "" || item.Rows < dead.MinRows {
			return errors.New("operator client: fleet health dead signal is missing its machine, column, or rows")
		}
	}
	double := result.DoubleAgents
	if double.Items == nil || double.WindowSeconds <= 0 || double.MinOverlapSeconds <= 0 ||
		(!double.Available && len(double.Items) != 0) {
		return errors.New("operator client: fleet health double_agents section is inconsistent")
	}
	for _, item := range double.Items {
		if item.MachineID == "" || item.Peak < 2 || len(item.Runs) < 2 ||
			item.OverlapSeconds < 0 || item.From.IsZero() || item.Until.Before(item.From) {
			return errors.New("operator client: fleet health double agent is missing its machine, runs, or overlap")
		}
	}
	events := result.HubEvents
	if events.Items == nil || events.Total < len(events.Items) || len(events.Items) > operator.FleetHealthHubEventLimit ||
		events.Truncated != (events.Total > len(events.Items)) || (!events.Available && events.Total != 0) {
		return errors.New("operator client: fleet health hub_events section is inconsistent")
	}
	if err := requireUTCFleetHealthTime(events.From, "hub_events.from"); err != nil {
		return err
	}
	if err := requireUTCFleetHealthTime(events.To, "hub_events.to"); err != nil {
		return err
	}
	if !events.To.Equal(result.EvaluatedAt) || !events.From.Before(events.To) {
		return errors.New("operator client: fleet health hub_events window does not end at evaluated_at")
	}
	return nil
}

func requireUTCFleetHealthTime(value time.Time, field string) error {
	if value.IsZero() {
		return fmt.Errorf("operator client: fleet health %s is missing", field)
	}
	if _, offset := value.Zone(); offset != 0 {
		return fmt.Errorf("operator client: fleet health %s must be UTC", field)
	}
	return nil
}
