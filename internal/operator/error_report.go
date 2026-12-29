package operator

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	ErrorLabelBytes     = 256
	ErrorPreviewBytes   = 512
	ErrorMessageBytes   = 4096
	ErrorCursorBytes    = 2048
	ErrorRecordsOffCode = "error_records_off"
)

var (
	ErrErrorRecordsOff              = errors.New("Error records are off on this Hub. Set ERROR_INGEST_ENABLED=1 in the Hub's environment and restart the Hub. Devices send records they kept while error records were off at their next check-in.")
	ErrErrorReportPeriod            = errors.New("Set since to 24h, 7d or 30d.")
	ErrErrorReportFingerprint       = errors.New("Set fingerprint to list records.")
	ErrErrorReportFingerprintLength = fmt.Errorf("Set fingerprint to at most %d bytes.", errlog.MaxFingerprintBytes)
	ErrErrorReportCursor            = errors.New("This cursor is not valid for these filters. Remove cursor to start from the first page.")
	ErrInvalidErrorReport           = errors.New("Invalid error report filters.")
)

func (s *Service) SetErrorIngestEnabled(enabled bool) { s.errorIngestEnabled = enabled }
func (s *Service) ErrorIngestEnabled() bool           { return s.errorIngestEnabled }

type ErrorReportRequest struct {
	Since, Machine, Component, Fingerprint, Cursor string
}

func (q ErrorReportRequest) Query() string {
	v := url.Values{}
	for k, x := range map[string]string{"machine": q.Machine, "component": q.Component, "since": q.Since, "fingerprint": q.Fingerprint, "cursor": q.Cursor} {
		if x != "" {
			v.Set(k, x)
		}
	}
	return v.Encode()
}

func ParseErrorReportQuery(raw string, records bool) (ErrorReportRequest, error) {
	v, err := url.ParseQuery(raw)
	var q ErrorReportRequest
	if err != nil {
		return q, ErrInvalidErrorReport
	}
	for k, values := range v {
		if len(values) != 1 || !utf8.ValidString(values[0]) {
			return q, ErrInvalidErrorReport
		}
		switch k {
		case "since":
			q.Since = values[0]
		case "machine":
			q.Machine = values[0]
		case "component":
			q.Component = values[0]
		case "fingerprint":
			if !records {
				return q, ErrInvalidErrorReport
			}
			q.Fingerprint = values[0]
		case "cursor":
			if !records {
				return q, ErrInvalidErrorReport
			}
			q.Cursor = values[0]
		default:
			return q, ErrInvalidErrorReport
		}
	}
	_, _, err = q.validate(records)
	// Only a supplied, empty cursor is invalid. Check the other filters
	// first so that removing the cursor always gives a valid first page.
	if err == nil && v.Has("cursor") && q.Cursor == "" {
		return q, ErrErrorReportCursor
	}
	return q, err
}

// A continuation keeps the initial receipt window and the exact filter selection.
type errorCursor struct {
	Key     store.ErrorRecordKey
	Through time.Time
	Filter  [32]byte
}

func (q ErrorReportRequest) selection() [32]byte {
	q.Cursor = ""
	if q.Since == "" {
		q.Since = "24h"
	}
	return sha256.Sum256([]byte(q.Query()))
}

func (q ErrorReportRequest) validate(records bool) (time.Duration, *errorCursor, error) {
	var d time.Duration
	switch q.Since {
	case "", "24h":
		d = 24 * time.Hour
	case "7d":
		d = 7 * 24 * time.Hour
	case "30d":
		d = 30 * 24 * time.Hour
	default:
		return 0, nil, ErrErrorReportPeriod
	}
	if records && strings.TrimSpace(q.Fingerprint) == "" {
		return 0, nil, ErrErrorReportFingerprint
	}
	if !records && (q.Fingerprint != "" || q.Cursor != "") || len(q.Component) > errlog.MaxBatchBytes || len(q.Machine) > ErrorLabelBytes || len(q.Cursor) > ErrorCursorBytes {
		return 0, nil, ErrInvalidErrorReport
	}
	if len(q.Fingerprint) > errlog.MaxFingerprintBytes {
		return 0, nil, ErrErrorReportFingerprintLength
	}
	if q.Cursor == "" {
		return d, nil, nil
	}
	var c errorCursor
	raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Filter != q.selection() || c.Through.IsZero() || c.Key.MachineID == "" {
		return 0, nil, ErrErrorReportCursor
	}
	receipt, err := time.Parse(time.RFC3339, c.Key.ReceivedAt)
	if err != nil || receipt.After(c.Through) || receipt.Before(c.Through.Add(-d)) || receipt.UTC().Format(time.RFC3339) != c.Key.ReceivedAt {
		return 0, nil, ErrErrorReportCursor
	}
	// TS is an opaque SQLite tie-breaker. Converting a device's offset
	// timestamp to UTC can move the stored year outside RFC3339's range.
	if c.Key.TS == "" {
		return 0, nil, ErrErrorReportCursor
	}
	return d, &c, nil
}

func (s *Service) errorFilter(q ErrorReportRequest, records bool) (store.ErrorReportFilter, *store.ErrorRecordKey, error) {
	var f store.ErrorReportFilter
	if !s.errorIngestEnabled {
		return f, nil, ErrErrorRecordsOff
	}
	d, c, err := q.validate(records)
	if err != nil {
		return f, nil, err
	}
	now := s.store.Now().UTC().Truncate(time.Second)
	f.Through = now
	var key *store.ErrorRecordKey
	if c != nil {
		if c.Through.After(now) || c.Through.Before(now.Add(-30*24*time.Hour)) {
			return f, nil, ErrErrorReportCursor
		}
		f.Through = c.Through
		key = &c.Key
	}
	f.From = f.Through.Add(-d)
	f.Machine, f.Component = q.Machine, q.Component
	return f, key, nil
}

type ErrorSummary struct {
	Rows []ErrorSummaryRow `json:"rows"`
	More bool              `json:"more"`
}

type ErrorSummaryRow struct {
	Fingerprint        EvidenceText  `json:"fingerprint"`
	FingerprintTooLong bool          `json:"fingerprint_too_long"`
	RecordsURL         string        `json:"records_url,omitempty"`
	Component          *EvidenceText `json:"component,omitempty"`
	Code               *EvidenceText `json:"code,omitempty"`
	Level              *EvidenceText `json:"level,omitempty"`
	Message            *EvidenceText `json:"message,omitempty"`
	Occurrences        int64         `json:"occurrences"`
	Records            int64         `json:"records"`
	Devices            int64         `json:"devices"`
	FirstReceipt       string        `json:"first_receipt"`
	LastReceipt        string        `json:"last_receipt"`
}

func errorLabel(value string) EvidenceText {
	return projectEvidenceText(evidenceTextPolicy{ErrorLabelBytes, boundedTextStrict}, value)
}

func (s *Service) ErrorSummary(ctx context.Context, q ErrorReportRequest) (ErrorSummary, error) {
	var out ErrorSummary
	f, _, err := s.errorFilter(q, false)
	if err != nil {
		return out, err
	}
	rows, more, err := s.store.ErrorSummary(ctx, f)
	if err != nil {
		return out, err
	}
	out.More = more
	out.Rows = make([]ErrorSummaryRow, 0, len(rows))
	for _, r := range rows {
		row := ErrorSummaryRow{
			Fingerprint: errorLabel(r.Fingerprint), FingerprintTooLong: r.FingerprintBytes > errlog.MaxFingerprintBytes,
			Occurrences: r.Occurrences, Records: r.Records, Devices: r.Devices, FirstReceipt: r.FirstReceipt, LastReceipt: r.LastReceipt,
		}
		if row.FingerprintTooLong {
			// The SQL prefix can end in the middle of a UTF-8 character.
			label := errorLabel(strings.ToValidUTF8(r.Fingerprint, "") + "…")
			label.Bytes = r.FingerprintBytes
			if !label.Truncated {
				label.Truncated = true
				label.Issues = append(label.Issues, "truncated")
			}
			row.Fingerprint = label
		} else {
			q.Fingerprint = r.Fingerprint
			row.RecordsURL = "/reports/errors/records?" + q.Query()
			component, code, level := errorLabel(r.Component), errorLabel(r.Code), errorLabel(r.Level)
			message := projectEvidenceText(evidenceTextPolicy{ErrorPreviewBytes, boundedTextStrict}, r.Message)
			row.Component, row.Code, row.Level, row.Message = &component, &code, &level, &message
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

type ErrorDeviceState string

const (
	ErrorDeviceActive  ErrorDeviceState = "active"
	ErrorDeviceRetired ErrorDeviceState = "retired"
	ErrorDeviceUnknown ErrorDeviceState = "unknown"
)

type ErrorDevice struct {
	MachineID string           `json:"machine_id"`
	Name      EvidenceText     `json:"name"`
	State     ErrorDeviceState `json:"state"`
}

func errorDevices[T any](ctx context.Context, st *store.Store, rows []T, id func(T) string) (map[string]ErrorDevice, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, id(row))
	}
	names, err := st.ErrorDeviceNames(ctx, ids)
	if err != nil {
		return nil, err
	}
	devices := make(map[string]ErrorDevice, len(ids))
	for _, id := range ids {
		name, ok := names[id]
		state := ErrorDeviceActive
		if !ok {
			state = ErrorDeviceUnknown
			name.Name = id
		} else if name.Retired {
			state = ErrorDeviceRetired
		}
		devices[id] = ErrorDevice{MachineID: errorLabel(id).Text, Name: errorLabel(name.Name), State: state}
	}
	return devices, nil
}

type ErrorDevices struct {
	Rows []ErrorDeviceRow `json:"rows"`
	More bool             `json:"more"`
}
type ErrorDeviceRow struct {
	Device      ErrorDevice  `json:"device"`
	Component   EvidenceText `json:"component"`
	Records     int64        `json:"records"`
	Occurrences int64        `json:"occurrences"`
	LastReceipt string       `json:"last_receipt"`
}

func (s *Service) ErrorDevices(ctx context.Context, q ErrorReportRequest) (ErrorDevices, error) {
	var out ErrorDevices
	f, _, err := s.errorFilter(q, false)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, store.ErrorReadTimeout)
	defer cancel()
	rows, more, err := s.store.ErrorDevices(ctx, f)
	if err != nil {
		return out, err
	}
	names, err := errorDevices(ctx, s.store, rows, func(r store.ErrorDeviceRow) string { return r.MachineID })
	if err != nil {
		return out, err
	}
	out.More = more
	out.Rows = make([]ErrorDeviceRow, 0, len(rows))
	for _, r := range rows {
		out.Rows = append(out.Rows, ErrorDeviceRow{names[r.MachineID], errorLabel(r.Component), r.Records, r.Occurrences, r.LastReceipt})
	}
	return out, nil
}

type ErrorLimits struct {
	Rows []ErrorLimitRow `json:"rows"`
}
type ErrorLimitRow struct {
	Device      ErrorDevice `json:"device"`
	Records     int64       `json:"records"`
	Occurrences int64       `json:"occurrences"`
	LastHour    string      `json:"last_hour"`
}

func (s *Service) ErrorLimits(ctx context.Context, q ErrorReportRequest) (ErrorLimits, error) {
	var out ErrorLimits
	f, _, err := s.errorFilter(q, false)
	if err != nil {
		return out, err
	}
	if q.Component != "" {
		return out, ErrInvalidErrorReport
	}
	ctx, cancel := context.WithTimeout(ctx, store.ErrorReadTimeout)
	defer cancel()
	rows, err := s.store.ErrorLimits(ctx, f)
	if err != nil {
		return out, err
	}
	names, err := errorDevices(ctx, s.store, rows, func(r store.ErrorIngestLimit) string { return r.MachineID })
	if err != nil {
		return out, err
	}
	out.Rows = make([]ErrorLimitRow, 0, len(rows))
	for _, r := range rows {
		out.Rows = append(out.Rows, ErrorLimitRow{names[r.MachineID], r.Records, r.Occurrences, r.Hour})
	}
	return out, nil
}

type ErrorRecords struct {
	Fingerprint EvidenceText  `json:"fingerprint"`
	Rows        []ErrorRecord `json:"rows"`
	NextCursor  string        `json:"next_cursor,omitempty"`
}

type ErrorRecord struct {
	ReceivedAt       string          `json:"received_at"`
	TS               time.Time       `json:"ts"`
	Device           ErrorDevice     `json:"device"`
	Component        EvidenceText    `json:"component"`
	Version          EvidenceText    `json:"version"`
	Level            EvidenceText    `json:"level"`
	Code             EvidenceText    `json:"code"`
	Message          EvidenceText    `json:"message"`
	Count            int             `json:"count"`
	Context          json.RawMessage `json:"context"`
	ContextTruncated bool            `json:"context_truncated"`
}

func (r ErrorRecord) HasContext() bool {
	switch strings.TrimSpace(string(r.Context)) {
	case "", "null", "{}":
		return false
	}
	return true
}

func (s *Service) ErrorRecords(ctx context.Context, q ErrorReportRequest) (ErrorRecords, error) {
	var out ErrorRecords
	f, key, err := s.errorFilter(q, true)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, store.ErrorReadTimeout)
	defer cancel()
	rows, next, err := s.store.ErrorRecords(ctx, f, q.Fingerprint, key)
	if err != nil {
		return out, err
	}
	names, err := errorDevices(ctx, s.store, rows, func(r store.ErrorRecordRow) string { return r.MachineID })
	if err != nil {
		return out, err
	}
	out.Fingerprint = errorLabel(q.Fingerprint)
	out.Rows = make([]ErrorRecord, 0, len(rows))
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return ErrorRecords{}, err
		}
		v := r.Record
		raw, cut := projectErrorContext(v.Context)
		out.Rows = append(out.Rows, ErrorRecord{
			ReceivedAt: r.ReceivedAt, TS: v.TS, Device: names[r.MachineID],
			Component: errorLabel(v.Component), Version: errorLabel(v.Version), Level: errorLabel(v.Level), Code: errorLabel(v.Code),
			Message: projectEvidenceText(evidenceTextPolicy{ErrorMessageBytes, boundedTextBlock}, v.Msg),
			Count:   v.Count, Context: raw, ContextTruncated: cut,
		})
	}
	if next != nil {
		raw, err := json.Marshal(errorCursor{*next, f.Through, q.selection()})
		if err != nil {
			return ErrorRecords{}, err
		}
		out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return out, nil
}

func (s *Service) DeviceErrorCount(ctx context.Context, machine string) (int64, error) {
	if !s.errorIngestEnabled {
		return 0, ErrErrorRecordsOff
	}
	return s.store.DeviceErrorCount(ctx, machine, s.store.Now())
}
