package operatoragent

import (
	"context"
	"encoding/json"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"strings"
)

type scheduleHub interface {
	ScheduleRead(context.Context, string) (any, error)
	ScheduleManage(context.Context, store.ScheduleRequest, string, bool, string) (store.ScheduleResult, error)
	ScheduleRunNow(context.Context, string, string, int64) (any, error)
	ScheduleJobCancel(context.Context, string, string, string) (any, error)
}

func scheduleTools() []Tool {
	props := map[string]any{"id": strField(1, 128, idPattern, "Schedule ID"), "name": strField(1, 63, "^[a-z0-9][a-z0-9-]*$", "Unique name"), "script_id": strField(1, 128, idPattern, "Catalog ID"), "script_sha256": strField(64, 64, "^[a-f0-9]{64}$", "Approved hash"), "args": map[string]any{"type": "object"}, "targets": map[string]any{"type": "array", "minItems": 1, "maxItems": 50, "uniqueItems": true, "items": strField(1, 128, idPattern, "")}, "cron": strField(1, 128, "", "Five numeric fields in tz (default UTC); minimum five minutes"), "tz": strField(1, 128, "", "IANA timezone; optional, default UTC"), "enabled": map[string]any{"type": "boolean"}, "catch_up": map[string]any{"type": "boolean", "enum": []bool{false}}, "expected_revision": intBound(0, 2147483647, "Current revision; zero for create"), "reason": strField(1, 500, "", "Reason without credentials")}
	out := []Tool{{Name: "schedule_list", Description: "List schedules. Requires view.", InputSchema: obj(map[string]any{}), Annotations: readAnn("schedule_list")}, {Name: "schedule_get", Description: "Get a schedule. Requires view.", InputSchema: obj(map[string]any{"id": props["id"]}, "id"), Annotations: readAnn("schedule_get")}, {Name: "schedule_run_now", Description: "Run an approved schedule now, with overlap protection. Send the revision from schedule_get; the Hub refuses the run if the schedule changed since. Requires operate for read scripts, admin for write scripts.", InputSchema: obj(map[string]any{"id": props["id"], "expected_revision": intBound(1, 2147483647, "Revision from schedule_get"), "idempotency_key": strField(1, 200, "", "Durable manual run key")}, "id", "expected_revision", "idempotency_key"), Annotations: writeAnn("schedule_run_now", false)}, {Name: "schedule_job_cancel", Description: "Cancel one scheduled job that is still not_started and was never claimed by its agent, such as a stale job on an offline machine. Requires admin.", InputSchema: obj(map[string]any{"job_id": strField(1, 128, idPattern, "Scheduled job ID"), "reason": props["reason"], "idempotency_key": strField(1, 200, "", "Idempotency key")}, "job_id", "reason", "idempotency_key"), Annotations: writeAnn("schedule_job_cancel", false)}}
	for _, op := range []string{"upsert", "set_enabled"} {
		for _, phase := range []string{"preview", "apply"} {
			p := map[string]any{}
			for k, v := range props {
				if op == "upsert" || k == "id" || k == "enabled" || k == "expected_revision" || k == "reason" {
					p[k] = v
				}
			}
			required := []string{"enabled", "expected_revision", "reason"}
			if op == "upsert" {
				required = append(required, "name", "script_id", "script_sha256", "args", "targets", "cron")
			} else {
				required = append(required, "id")
			}
			name := "schedule_" + op + "_" + phase
			ann := readAnn(name)
			if phase == "apply" {
				p["preview_digest"] = strField(71, 71, digestPattern, "Matching preview digest")
				p["idempotency_key"] = strField(1, 200, "", "Idempotency key")
				required = append(required, "preview_digest", "idempotency_key")
				ann = writeAnn(name, false)
			}
			out = append(out, Tool{Name: name, Description: "Manage schedule. Requires operate for read scripts, admin for write scripts.", InputSchema: obj(p, required...), Annotations: ann})
		}
	}
	return out
}
func (s *Service) scheduleCall(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	h, ok := s.Hub.(scheduleHub)
	if !ok {
		return nil, &CallError{Code: "not_configured", Message: "schedule client unavailable"}
	}
	if name == "schedule_list" {
		if e := decodeEmpty(raw); e != nil {
			return nil, e
		}
		v, e := h.ScheduleRead(ctx, "")
		return v, hubErr(e)
	}
	if name == "schedule_job_cancel" {
		var req struct {
			JobID          string `json:"job_id"`
			Reason         string `json:"reason"`
			IdempotencyKey string `json:"idempotency_key"`
		}
		if e := decodeArgs(raw, &req); e != nil {
			return nil, e
		}
		if req.JobID == "" || strings.TrimSpace(req.Reason) == "" {
			return nil, &CallError{Code: "invalid_arguments", Message: "job_id and reason required"}
		}
		if e := requireIdempotency(req.IdempotencyKey); e != nil {
			return nil, e
		}
		v, e := h.ScheduleJobCancel(ctx, req.JobID, req.Reason, req.IdempotencyKey)
		return v, hubErr(e)
	}
	if name == "schedule_get" || name == "schedule_run_now" {
		var req struct {
			ID               string `json:"id"`
			ExpectedRevision *int64 `json:"expected_revision"`
			IdempotencyKey   string `json:"idempotency_key"`
		}
		if e := decodeArgs(raw, &req); e != nil {
			return nil, e
		}
		if req.ID == "" {
			return nil, &CallError{Code: "invalid_arguments", Message: "id required"}
		}
		if name == "schedule_get" {
			if req.IdempotencyKey != "" || req.ExpectedRevision != nil {
				return nil, &CallError{Code: "invalid_arguments", Message: "schedule_get does not accept idempotency_key or expected_revision"}
			}
			v, e := h.ScheduleRead(ctx, req.ID)
			return v, hubErr(e)
		}
		if req.ExpectedRevision == nil || *req.ExpectedRevision < 1 {
			return nil, &CallError{Code: "invalid_arguments", Message: "expected_revision required: send the revision from schedule_get"}
		}
		if e := requireIdempotency(req.IdempotencyKey); e != nil {
			return nil, e
		}
		v, e := h.ScheduleRunNow(ctx, req.ID, req.IdempotencyKey, *req.ExpectedRevision)
		return v, hubErr(e)
	}
	var req struct {
		store.ScheduleRequest
		IdempotencyKey string `json:"idempotency_key"`
	}
	if e := decodeArgs(raw, &req); e != nil {
		return nil, e
	}
	apply := strings.HasSuffix(name, "_apply")
	if apply {
		if e := requireDigest(req.PreviewDigest); e != nil {
			return nil, e
		}
		if e := requireIdempotency(req.IdempotencyKey); e != nil {
			return nil, e
		}
	} else if req.PreviewDigest != "" || req.IdempotencyKey != "" {
		return nil, &CallError{Code: "invalid_arguments", Message: "preview does not accept apply coordinates"}
	}
	op := "upsert"
	if strings.Contains(name, "set_enabled") {
		op = "set-enabled"
	}
	v, e := h.ScheduleManage(ctx, req.ScheduleRequest, op, apply, req.IdempotencyKey)
	return v, hubErr(e)
}
