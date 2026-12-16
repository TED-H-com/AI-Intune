package operatorclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// OpenClawInstalls reads the latest OpenClaw observation of every active
// machine, the same read as the console's Apps > OpenClaw page.
func (c *Client) OpenClawInstalls(ctx context.Context) (operator.OpenClawInstallsResult, error) {
	req, err := c.newOperatorRequest(ctx, http.MethodGet, "/v1/operator/openclaw-installs", nil)
	if err != nil {
		return operator.OpenClawInstallsResult{}, err
	}
	response, err := c.doRaw(req)
	if err != nil {
		return operator.OpenClawInstallsResult{}, err
	}
	if response.status != http.StatusOK {
		return operator.OpenClawInstallsResult{}, fmt.Errorf("operator client: OpenClaw installs returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return operator.OpenClawInstallsResult{}, err
	}
	var result operator.OpenClawInstallsResult
	if err := decodeStrictJSONDocument(response.body, "OpenClaw installs", &result); err != nil {
		return operator.OpenClawInstallsResult{}, err
	}
	if err := validateOpenClawInstallsResult(result); err != nil {
		return operator.OpenClawInstallsResult{}, err
	}
	return result, nil
}

func validateOpenClawInstallsResult(result operator.OpenClawInstallsResult) error {
	if result.SchemaVersion != operator.OpenClawInstallsSchemaVersion {
		return fmt.Errorf("operator client: OpenClaw installs schema_version %d is not %d",
			result.SchemaVersion, operator.OpenClawInstallsSchemaVersion)
	}
	if err := requireUTCOpenClawTime(&result.EvaluatedAt, "evaluated_at", true); err != nil {
		return err
	}
	if result.Items == nil || result.Versions == nil || result.ActiveMachines != len(result.Items) {
		return errors.New("operator client: OpenClaw installs item count does not match active_machines")
	}
	known, managed, perVersion := 0, 0, map[string]int{}
	for _, item := range result.Items {
		if item.MachineID == "" {
			return errors.New("operator client: OpenClaw install is missing its machine")
		}
		switch item.State {
		case operator.OpenClawInstallReported:
			if item.GatewayUnitFound == nil {
				return fmt.Errorf("operator client: OpenClaw install on %s is reported without gateway_unit_found", item.MachineID)
			}
		case operator.OpenClawInstallNotMeasured, operator.OpenClawInstallNoReport:
			if item.Version != nil || item.NodeVersion != nil || item.GatewayUnitFound != nil || item.Release != operator.OpenClawReleaseUnknown {
				return fmt.Errorf("operator client: OpenClaw install on %s has facts but state %q", item.MachineID, item.State)
			}
		default:
			return fmt.Errorf("operator client: OpenClaw install on %s has unknown state %q", item.MachineID, item.State)
		}
		if (item.State == operator.OpenClawInstallNoReport) != (item.ReceivedAt == nil) {
			return fmt.Errorf("operator client: OpenClaw install on %s does not match its received time", item.MachineID)
		}
		switch item.Release {
		case operator.OpenClawReleaseAIIntune:
			managed++
		case operator.OpenClawReleaseOther, operator.OpenClawReleaseUnknown:
		default:
			return fmt.Errorf("operator client: OpenClaw install on %s has unknown release %q", item.MachineID, item.Release)
		}
		if item.Version != nil {
			if *item.Version == "" {
				return fmt.Errorf("operator client: OpenClaw install on %s has an empty version", item.MachineID)
			}
			known++
			perVersion[*item.Version]++
		}
		if err := requireUTCOpenClawTime(item.MeasuredAt, "measured_at", false); err != nil {
			return err
		}
		if err := requireUTCOpenClawTime(item.ReceivedAt, "received_at", false); err != nil {
			return err
		}
		if job := item.LastSucceededJob; job != nil {
			if job.JobID == "" {
				return fmt.Errorf("operator client: OpenClaw install on %s names a job without an id", item.MachineID)
			}
			if err := requireUTCOpenClawTime(job.FinishedAt, "last_succeeded_job.finished_at", false); err != nil {
				return err
			}
		}
	}
	if known != result.VersionKnown || managed != result.ManagedReleases || len(perVersion) != len(result.Versions) {
		return errors.New("operator client: OpenClaw installs counts do not match the items")
	}
	for _, version := range result.Versions {
		if version.Machines <= 0 || perVersion[version.Version] != version.Machines {
			return errors.New("operator client: OpenClaw installs version counts do not match the items")
		}
	}
	return nil
}

func requireUTCOpenClawTime(value *time.Time, field string, required bool) error {
	if value == nil || value.IsZero() {
		if required || value != nil {
			return fmt.Errorf("operator client: OpenClaw installs %s is missing", field)
		}
		return nil
	}
	if _, offset := value.Zone(); offset != 0 {
		return fmt.Errorf("operator client: OpenClaw installs %s must be UTC", field)
	}
	return nil
}
