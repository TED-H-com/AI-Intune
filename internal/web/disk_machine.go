package web

import (
	"encoding/json"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"net/http"
	"strconv"
	"time"
)

type diskMachinePage struct {
	MonitorOnly bool
	// DisplayName is the device's registry name. The heading reads it, with
	// the machine ID as secondary text.
	DisplayName string
	// CleanupAvailable is diskCleanupAvailable for this operator and device.
	CleanupAvailable bool
	OwnershipReview  *store.DiskOwnershipResult
	Canary           map[string]store.DiskCanary
	Status           store.DiskOpsStatus
	Policies         []store.OpsPolicy
	Schedules        []store.Schedule
	History          []operator.JobSummary
	// Review names the reviewed operation; an empty ID means no review.
	Review    localizedText
	Request   string
	Digest    string
	Key       string
	ReadOnly  bool
	Reports   []store.DiskReportSummary
	Operation string
}

func (p *diskMachinePage) ScheduleActions(v store.Schedule) bool {
	entry, _ := scriptcatalog.Lookup(v.ScriptID)
	return !p.MonitorOnly && (p.Status.WritesEnabled || entry.Mode == "read")
}

// diskCleanupAvailable reports whether the operator behind r can start a safe
// cleanup on the device: disk changes are on, the operator is a human admin,
// the device runs managed and its latest check-in advertises disk_ops_v2.
func (s *Server) diskCleanupAvailable(r *http.Request, machineID string) (bool, error) {
	if !s.operator.DiskOpsWritesEnabled() || !humanWebAdmin(r) || s.store.MachineExecutionAllowed(machineID) != nil {
		return false, nil
	}
	return s.operator.DiskOpsV2Advertised(machineID)
}

// diskDeviceName is the registry name the disk pages are headed with.
func (s *Server) diskDeviceName(id string) (string, error) {
	machine, err := s.store.GetMachine(id)
	if err != nil {
		return "", err
	}
	return machine.DisplayName, nil
}

func (s *Server) diskMachine(w http.ResponseWriter, r *http.Request) {
	status, err := s.operator.DiskOpsStatus(r.PathValue("id"))
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	name, err := s.diskDeviceName(status.MachineID)
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	policies, err := s.operator.DiskPolicies()
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	all, err := s.operator.DiskSchedules()
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	schedules := []store.Schedule{}
	for _, v := range all {
		if !scriptcatalog.IsDisk(v.ScriptID) {
			continue
		}
		for _, id := range v.Targets {
			if id == status.MachineID {
				schedules = append(schedules, v)
				break
			}
		}
	}
	history, err := s.operator.ListJobs(operator.JobListRequest{MachineID: status.MachineID, ResourceKind: scriptcatalog.Kind, ResourceID: "disk-safe-clean-v2", Limit: 50}, time.Now().UTC())
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	reports, err := s.operator.DiskReports(status.MachineID)
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	canary := map[string]store.DiskCanary{}
	for _, scope := range []string{"user", "root"} {
		v, e := s.operator.DiskCanaryGet(status.MachineID, scope)
		if e != nil {
			s.diskOpsError(w, r, e, "/")
			return
		}
		canary[scope] = v
	}
	cleanup, err := s.diskCleanupAvailable(r, status.MachineID)
	if err != nil {
		s.diskOpsError(w, r, err, "/")
		return
	}
	s.render(w, r, "disk_machine.html", page{Nav: "machines-detail", Title: "Disk", TitleText: localized("disk.heading", name), DiskMachine: &diskMachinePage{MonitorOnly: s.store.MachineExecutionAllowed(status.MachineID) != nil, DisplayName: name, CleanupAvailable: cleanup, Status: status, Canary: canary, Policies: policies, Schedules: schedules, History: history.Items, Reports: reports}})
}
func (s *Server) diskMachineAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.MachineExecutionAllowed(id); err != nil {
		s.diskOpsError(w, r, err, "/machines/"+id)
		return
	}
	back := "/machines/" + id + "/disk"
	if !diskOpsForm(w, r, "action", "policy_id", "scope", "reason", "minute", "hour", "schedule_id", "revision", "enabled", "request", "digest", "key", "operation", "password", "code") {
		s.diskFormError(w, r, back, store.AuditOpsApproval)
		return
	}
	actor := operator.ActorFromRequest(r, operator.SourceKindWeb)
	action := r.PostForm.Get("action")
	if action == "apply" {
		if !s.reauthenticateDiskApply(w, r, back, store.AuditOpsApproval) {
			return
		}
		raw := r.PostForm.Get("request")
		switch r.PostForm.Get("operation") {
		case "script":
			var req store.ScriptRunRequest
			if json.Unmarshal([]byte(raw), &req) != nil || len(req.Targets) != 1 || req.Targets[0] != id || !scriptcatalog.IsDisk(req.ScriptID) {
				s.diskFormError(w, r, back, store.AuditOpsApproval)
				return
			}
			req.PreviewDigest = r.PostForm.Get("digest")
			_, err := s.operator.ScriptRun(req, true, r.PostForm.Get("key"), actor)
			if err != nil {
				s.diskOpsError(w, r, err, back)
				return
			}
		case "run-now":
			v, e := s.operator.DiskSchedule(raw)
			if e != nil || !diskScheduleTarget(v, id) {
				s.diskFormError(w, r, back, store.AuditOpsApproval)
				return
			}
			_, e = s.operator.DiskScheduleRunNow(raw, r.PostForm.Get("digest"), r.PostForm.Get("key"), true, actor)
			if e != nil {
				s.diskOpsError(w, r, e, back)
				return
			}
		case "upsert", "set-enabled":
			var req store.ScheduleRequest
			if json.Unmarshal([]byte(raw), &req) != nil {
				s.diskFormError(w, r, back, store.AuditOpsApproval)
				return
			}
			if r.PostForm.Get("operation") == "upsert" {
				if len(req.Targets) != 1 || req.Targets[0] != id || !scriptcatalog.IsDisk(req.ScriptID) {
					s.diskFormError(w, r, back, store.AuditOpsApproval)
					return
				}
			} else {
				v, e := s.operator.DiskSchedule(req.ID)
				if e != nil || !diskScheduleTarget(v, id) {
					s.diskFormError(w, r, back, store.AuditOpsApproval)
					return
				}
			}
			req.PreviewDigest = r.PostForm.Get("digest")
			_, err := s.operator.ScheduleManage(req, r.PostForm.Get("operation"), true, r.PostForm.Get("key"), actor)
			if err != nil {
				s.diskOpsError(w, r, err, back)
				return
			}
		default:
			s.diskFormError(w, r, back, store.AuditOpsApproval)
			return
		}
		http.Redirect(w, r, back, 303)
		return
	}
	if action == "run-now" {
		v, err := s.operator.DiskSchedule(r.PostForm.Get("schedule_id"))
		if err != nil || !diskScheduleTarget(v, id) {
			s.diskFormError(w, r, back, store.AuditOpsApproval)
			return
		}
		out, err := s.operator.DiskScheduleRunNow(v.ID, "", "", false, actor)
		if err != nil {
			s.diskOpsError(w, r, err, back)
			return
		}
		key, err := operator.NewIdempotencyKey("web-disk-now")
		if err != nil {
			s.fail(w, r, "Request key", err)
			return
		}
		cleanup, err := s.diskCleanupAvailable(r, id)
		if err != nil {
			s.diskOpsError(w, r, err, back)
			return
		}
		name, err := s.diskDeviceName(id)
		if err != nil {
			s.diskOpsError(w, r, err, back)
			return
		}
		s.render(w, r, "disk_machine.html", page{ReturnTo: back, Nav: "machines-detail", Title: "Review scheduled cleanup", TitleText: localized("disk.title.run_now"), DiskMachine: &diskMachinePage{DisplayName: name, CleanupAvailable: cleanup, Status: store.DiskOpsStatus{MachineID: id, WritesEnabled: s.operator.DiskOpsWritesEnabled()}, ReadOnly: v.ExecutionMode == "read", Review: localized("disk.op.run_now"), Operation: "run-now", Request: v.ID, Digest: out.PreviewDigest, Key: key}})
		return
	}

	reason, ok := s.previewReason(w, r, r.PostForm.Get("reason"), id, back, localized("flows.disk.failed"))
	if !ok {
		return
	}
	policy, err := s.operator.DiskPolicy(r.PostForm.Get("policy_id"))
	if err != nil && action != "toggle" {
		s.diskOpsError(w, r, err, back)
		return
	}
	scope := r.PostForm.Get("scope")
	if scope == "" {
		scope = "user"
	}
	args, _ := json.Marshal(map[string]string{"scope": scope, "policy_id": policy.ID, "policy_digest": policy.Digest})
	key, err := operator.NewIdempotencyKey("web-disk")
	if err != nil {
		s.fail(w, r, "Request key", err)
		return
	}
	view := &diskMachinePage{Status: store.DiskOpsStatus{MachineID: id, WritesEnabled: s.operator.DiskOpsWritesEnabled()}, Key: key}
	if action == "preview" || action == "cleanup" || action == "deep" {
		script := "disk-safe-clean-v2"
		if action == "preview" {
			script = "disk-safe-preview-v2"
		}
		if action == "deep" {
			script = "disk-deep-report-v1"
			args, _ = json.Marshal(map[string]any{"policy_id": policy.ID, "policy_digest": policy.Digest, "max_items": 500})
			view.ReadOnly = true
		}
		entry, _ := scriptcatalog.Lookup(script)
		req := store.ScriptRunRequest{ScriptID: script, ScriptSHA256: entry.SHA256, Args: args, Targets: []string{id}, Reason: reason}
		out, e := s.operator.ScriptRun(req, false, "", actor)
		if e != nil {
			s.diskOpsError(w, r, e, back)
			return
		}
		if action == "preview" {
			req.PreviewDigest = out.PreviewDigest
			_, e = s.operator.ScriptRun(req, true, key, actor)
			if e != nil {
				s.diskOpsError(w, r, e, back)
				return
			}
			http.Redirect(w, r, back, 303)
			return
		}
		raw, _ := json.Marshal(req)
		view.Request = string(raw)
		view.Digest = out.PreviewDigest
		view.Operation = "script"
		view.Review = localized("disk.op.cleanup")
		if action == "deep" {
			view.Review = localized("disk.op.deep")
		}
	} else if action == "schedule" || action == "toggle" {
		req := store.ScheduleRequest{Reason: reason}
		op := "upsert"
		if action == "schedule" {
			minute, e := strconv.Atoi(r.PostForm.Get("minute"))
			hour, h := strconv.Atoi(r.PostForm.Get("hour"))
			if e != nil || h != nil || minute < 0 || minute > 59 || hour < 0 || hour > 23 {
				s.diskFormError(w, r, back, store.AuditOpsApproval)
				return
			}
			if scope == "root" {
				s.renderRefusal(w, r, http.StatusPreconditionFailed, id, back, localized("flows.disk.root_helper"), localized("flows.disk.root_helper.detail"))
				return
			}
			if scope == "deep" {
				req, err = store.DiskDeepScheduleTemplate(policy.ID, policy.Digest, id, hour, minute)
				view.ReadOnly = true
			} else {
				req, err = store.DiskScheduleTemplate(func() string {
					if scope == "compare" {
						return "user"
					}
					return scope
				}(), policy.ID, policy.Digest, id, hour, minute)
			}
			if err != nil {
				s.diskOpsError(w, r, err, back)
				return
			}
			if scope == "compare" {
				entry, _ := scriptcatalog.Lookup("disk-safe-preview-v2")
				req.Name = "compare-disk-user-" + scriptcatalog.Digest([]byte(id))[:12]
				req.ScriptID = entry.ID
				req.ScriptSHA256 = entry.SHA256
				req.Args, _ = json.Marshal(map[string]string{"scope": "user", "policy_id": policy.ID, "policy_digest": policy.Digest})
				req.Enabled = true
				view.ReadOnly = true
			}
			req.Reason = reason
			if scope != "deep" && scope != "compare" {
				req.Enabled = false
			}
			if scheduleID := r.PostForm.Get("schedule_id"); scheduleID != "" {
				v, e := s.operator.DiskSchedule(scheduleID)
				if e != nil || !diskScheduleTarget(v, id) {
					s.diskFormError(w, r, back, store.AuditOpsApproval)
					return
				}
				revision, e := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
				if e != nil {
					s.diskFormError(w, r, back, store.AuditOpsApproval)
					return
				}
				req.ID = v.ID
				req.Name = v.Name
				req.ExpectedRevision = revision
				req.Enabled = v.Enabled
			}
		} else {
			v, e := s.operator.DiskSchedule(r.PostForm.Get("schedule_id"))
			if e != nil || !diskScheduleTarget(v, id) {
				s.diskFormError(w, r, back, store.AuditOpsApproval)
				return
			}
			req.ID = v.ID
			req.ExpectedRevision = v.Revision
			req.Enabled = !v.Enabled
			op = "set-enabled"
		}
		out, e := s.operator.ScheduleManage(req, op, false, "", actor)
		if e != nil {
			s.diskOpsError(w, r, e, back)
			return
		}
		raw, _ := json.Marshal(req)
		view.Request = string(raw)
		view.Digest = out.PreviewDigest
		view.Operation = op
		view.Review = localized("disk.op.schedule")
		view.ReadOnly = out.Schedule.ExecutionMode == "read"
	} else {
		s.diskFormError(w, r, back, store.AuditOpsApproval)
		return
	}
	if view.CleanupAvailable, err = s.diskCleanupAvailable(r, id); err != nil {
		s.diskOpsError(w, r, err, back)
		return
	}
	if view.DisplayName, err = s.diskDeviceName(id); err != nil {
		s.diskOpsError(w, r, err, back)
		return
	}
	s.render(w, r, "disk_machine.html", page{ReturnTo: back, Nav: "machines-detail", Title: "Review disk operation", TitleText: localized("disk.title.review"), DiskMachine: view})
}
func diskScheduleTarget(v store.Schedule, id string) bool {
	return scriptcatalog.IsDisk(v.ScriptID) && len(v.Targets) == 1 && v.Targets[0] == id
}
