package operatorclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var errInvalidErrorResponse = errors.New("Invalid error report response.")

func (c *Client) errorRead(ctx context.Context, section string, q operator.ErrorReportRequest, out any) error {
	path := "/v1/operator/error-records/" + section
	raw := q.Query()
	if _, err := operator.ParseErrorReportQuery(raw, section == "records"); err != nil {
		return err
	}
	if section == "limits" && q.Component != "" {
		return operator.ErrInvalidErrorReport
	}
	if raw != "" {
		path += "?" + raw
	}
	req, err := c.newOperatorRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	response, err := c.doRawWithLimit(req, 8<<20, "8 MiB")
	if err != nil {
		var api *APIError
		if errors.As(err, &api) {
			if api.StatusCode == http.StatusNotFound && api.Code == operator.ErrorRecordsOffCode {
				return operator.ErrErrorRecordsOff
			}
			// Only the Hub can check expiry against its receipt clock.
			if q.Cursor != "" && api.StatusCode == http.StatusBadRequest && api.Code == "BAD_REQUEST" && api.Message == operator.ErrErrorReportCursor.Error() {
				return operator.ErrErrorReportCursor
			}
			return fmt.Errorf("Error records request failed (HTTP %d).", api.StatusCode)
		}
		return err
	}
	if response.status != http.StatusOK || validateSettingReadHeaders(response.header) != nil || decodeStrictJSONDocument(response.body, "error report", out) != nil {
		return errInvalidErrorResponse
	}
	return nil
}

func validErrorLabels(labels ...operator.EvidenceText) bool {
	for _, v := range labels {
		if validateEvidenceText(v, operator.ErrorLabelBytes, "error label", evidenceTextFieldPolicy{operator.ErrorLabelBytes, evidenceTextStrict}) != nil {
			return false
		}
	}
	return true
}

func validErrorDevice(d operator.ErrorDevice, machine string) bool {
	switch d.State {
	case operator.ErrorDeviceActive, operator.ErrorDeviceRetired, operator.ErrorDeviceUnknown:
	default:
		return false
	}
	return (machine == "" || d.MachineID == machine) && validateMachineClientText("ID", d.MachineID, operator.ErrorLabelBytes) == nil && validErrorLabels(d.Name)
}

func validReceipt(value string) bool {
	t, err := time.Parse(time.RFC3339, value)
	return err == nil && t.UTC().Format(time.RFC3339) == value
}

func (c *Client) ErrorSummary(ctx context.Context, q operator.ErrorReportRequest) (operator.ErrorSummary, error) {
	var out operator.ErrorSummary
	if err := c.errorRead(ctx, "summary", q, &out); err != nil {
		return out, err
	}
	if out.Rows == nil || len(out.Rows) > store.ErrorGroupLimit || out.More && len(out.Rows) != store.ErrorGroupLimit {
		return out, errInvalidErrorResponse
	}
	for _, row := range out.Rows {
		if !validErrorLabels(row.Fingerprint) || row.Devices < 1 || row.Records < row.Devices || row.Occurrences < row.Records || !validReceipt(row.FirstReceipt) || !validReceipt(row.LastReceipt) || row.FirstReceipt > row.LastReceipt {
			return out, errInvalidErrorResponse
		}
		if row.FingerprintTooLong {
			if row.Fingerprint.Bytes <= errlog.MaxFingerprintBytes || !row.Fingerprint.Truncated || row.RecordsURL != "" || row.Component != nil || row.Code != nil || row.Level != nil || row.Message != nil {
				return out, errInvalidErrorResponse
			}
			continue
		}
		link, err := url.Parse(row.RecordsURL)
		if err != nil || row.Component == nil || row.Code == nil || row.Level == nil || row.Message == nil {
			return out, errInvalidErrorResponse
		}
		q.Fingerprint = link.Query().Get("fingerprint")
		fp, _, _ := boundedtext.Scrub(q.Fingerprint, operator.ErrorLabelBytes)
		if q.Fingerprint == "" || row.RecordsURL != "/reports/errors/records?"+q.Query() || fp != row.Fingerprint.Text ||
			len(q.Fingerprint) > errlog.MaxFingerprintBytes || row.Fingerprint.Bytes != len(q.Fingerprint) || !validErrorLabels(*row.Component, *row.Code, *row.Level) ||
			validateEvidenceText(*row.Message, operator.ErrorPreviewBytes, "preview", evidenceTextFieldPolicy{operator.ErrorPreviewBytes, evidenceTextStrict}) != nil {
			return out, errInvalidErrorResponse
		}
	}
	return out, nil
}

func (c *Client) ErrorDevices(ctx context.Context, q operator.ErrorReportRequest) (operator.ErrorDevices, error) {
	var out operator.ErrorDevices
	if err := c.errorRead(ctx, "devices", q, &out); err != nil {
		return out, err
	}
	if out.Rows == nil || len(out.Rows) > store.ErrorGroupLimit || out.More && len(out.Rows) != store.ErrorGroupLimit {
		return out, errInvalidErrorResponse
	}
	for _, row := range out.Rows {
		if !validErrorDevice(row.Device, q.Machine) || !validErrorLabels(row.Component) || !validReceipt(row.LastReceipt) || row.Records < 1 || row.Occurrences < row.Records {
			return out, errInvalidErrorResponse
		}
	}
	return out, nil
}

func (c *Client) ErrorLimits(ctx context.Context, q operator.ErrorReportRequest) (operator.ErrorLimits, error) {
	var out operator.ErrorLimits
	if err := c.errorRead(ctx, "limits", q, &out); err != nil {
		return out, err
	}
	if out.Rows == nil {
		return out, errInvalidErrorResponse
	}
	for _, row := range out.Rows {
		if !validErrorDevice(row.Device, q.Machine) || !validReceipt(row.LastHour) || row.Records < 1 || row.Occurrences < row.Records {
			return out, errInvalidErrorResponse
		}
	}
	return out, nil
}

func (c *Client) ErrorRecords(ctx context.Context, q operator.ErrorReportRequest) (operator.ErrorRecords, error) {
	var out operator.ErrorRecords
	if err := c.errorRead(ctx, "records", q, &out); err != nil {
		return out, err
	}
	fp, _, _ := boundedtext.Scrub(q.Fingerprint, operator.ErrorLabelBytes)
	if out.Rows == nil || len(out.Rows) > store.ErrorPageSize || !validErrorLabels(out.Fingerprint) || out.Fingerprint.Text != fp {
		return out, errInvalidErrorResponse
	}
	if out.NextCursor != "" {
		q.Cursor = out.NextCursor
		if _, err := operator.ParseErrorReportQuery(q.Query(), true); err != nil || len(out.Rows) != store.ErrorPageSize {
			return out, errInvalidErrorResponse
		}
	}
	for _, row := range out.Rows {
		if !validErrorDevice(row.Device, q.Machine) || !validReceipt(row.ReceivedAt) || row.TS.IsZero() || row.Count < 1 ||
			!validErrorLabels(row.Component, row.Code, row.Version, row.Level) || !operator.ValidErrorContext(row.Context) ||
			validateEvidenceText(row.Message, operator.ErrorMessageBytes, "message", evidenceTextFieldPolicy{operator.ErrorMessageBytes, evidenceTextBlock}) != nil {
			return out, errInvalidErrorResponse
		}
	}
	return out, nil
}
