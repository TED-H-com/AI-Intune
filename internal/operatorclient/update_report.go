package operatorclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// UpdateReport reads, for every device, which OpenClaw version its ring asks
// for, which one it runs, where its newest deployment stands and what holds it
// back. The client checks the rows against the filter it asked for and the
// counts the Hub sent, so a report that does not add up is refused rather than
// shown.
func (c *Client) UpdateReport(ctx context.Context, request operator.UpdateReportRequest) (operator.UpdateReport, error) {
	var out operator.UpdateReport
	if !operator.ValidUpdateReportRing(request.Ring) {
		return out, errors.New("operator client: ring must be canary, stable or none")
	}
	path := "/v1/operator/update-report"
	if export := operator.UpdateReportExportPath(request); export != "/reports/updates.csv" {
		path += export[len("/reports/updates.csv"):]
	}
	req, err := c.newOperatorRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return out, err
	}
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: update report returned HTTP %d", response.status)
	}
	if err := validateSettingReadHeaders(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "update report", &out); err != nil {
		return out, err
	}
	if err := validateUpdateReport(out, request); err != nil {
		return out, err
	}
	return out, nil
}

func validateUpdateReport(report operator.UpdateReport, request operator.UpdateReportRequest) error {
	if report.SchemaVersion != operator.UpdateReportSchemaVersion ||
		report.EvaluatedAt.IsZero() || report.EvaluatedAt.Location() != time.UTC {
		return errors.New("operator client: update report identity is inconsistent")
	}
	if report.Caveat != operator.UpdateReportCaveat {
		return errors.New("operator client: update report lacks known limits")
	}
	gotRing := ""
	if report.Filter.Ring != nil {
		gotRing = *report.Filter.Ring
		if gotRing == "" {
			return errors.New("operator client: update report filter names an empty ring")
		}
	}
	if gotRing != request.Ring || report.Filter.HeldOnly != request.HeldOnly {
		return errors.New("operator client: update report answers a different filter than the one asked")
	}
	if report.Machines < 0 || report.Held < 0 || report.Held > report.Machines {
		return fmt.Errorf("operator client: update report counts %d held of %d devices", report.Held, report.Machines)
	}
	if len(report.Rows) > report.Machines {
		return fmt.Errorf("operator client: update report has %d rows for %d devices", len(report.Rows), report.Machines)
	}
	known := map[operator.UpdateHoldKind]int{}
	for index, kind := range operator.UpdateHoldKinds() {
		known[kind] = index
	}
	seen := map[string]bool{}
	held, releasedSeen := 0, false
	for _, row := range report.Rows {
		if row.MachineID == "" || seen[row.MachineID] {
			return fmt.Errorf("operator client: update report has a missing or repeated device %q", row.MachineID)
		}
		seen[row.MachineID] = true
		if row.Holds == nil || row.Held != (len(row.Holds) > 0) {
			return fmt.Errorf("operator client: update report row %q says held=%t with %d holds",
				row.MachineID, row.Held, len(row.Holds))
		}
		last := -1
		for _, hold := range row.Holds {
			order, ok := known[hold.Kind]
			if !ok {
				return fmt.Errorf("operator client: update report row %q has hold %q, which this version does not know",
					row.MachineID, hold.Kind)
			}
			if order <= last || hold.Sentence == "" {
				return fmt.Errorf("operator client: update report row %q lists its holds out of order or without a sentence",
					row.MachineID)
			}
			last = order
		}
		if row.Held {
			held++
			if releasedSeen {
				return errors.New("operator client: update report lists a held device after one that is not held")
			}
		} else {
			releasedSeen = true
			if request.HeldOnly {
				return fmt.Errorf("operator client: update report asked for held devices returned %q, which is not held", row.MachineID)
			}
		}
		switch {
		case request.Ring == "":
		case request.Ring == operator.UpdateReportRingNone:
			if row.Ring != nil {
				return fmt.Errorf("operator client: update report for devices in no ring returned %q in ring %q", row.MachineID, *row.Ring)
			}
		default:
			if row.Ring == nil || *row.Ring != request.Ring {
				return fmt.Errorf("operator client: update report for ring %q returned %q from another ring", request.Ring, row.MachineID)
			}
		}
	}
	if request.Ring == "" && !request.HeldOnly && (len(report.Rows) != report.Machines || held != report.Held) {
		return fmt.Errorf("operator client: update report counts %d devices and %d held, its rows show %d and %d",
			report.Machines, report.Held, len(report.Rows), held)
	}
	if held > report.Held {
		return fmt.Errorf("operator client: update report rows show %d held devices, the report counts %d", held, report.Held)
	}
	return nil
}
