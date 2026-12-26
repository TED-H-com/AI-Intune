package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const defaultWebJobPageSize = 50

type jobsPage struct {
	Result operator.JobListResult

	MachineID    string
	DeploymentID string
	ResourceKind string
	ResourceID   string
	Limit        int
	States       []jobStateOption
	Filtered     bool
	NextURL      string
}

type jobStateOption struct {
	Value    string
	Label    displayText
	Selected bool
}

// jobs is the global, read-only queue. Agent callback routes remain on the
// machine plane; this page only consumes the same operator service as JSON and
// the official CLI.
func (s *Server) jobs(w http.ResponseWriter, r *http.Request) {
	request, view, refusal := parseWebJobListRequest(r)
	if refusal != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, *refusal)
		return
	}
	now := time.Now().UTC()
	result, err := s.operator.ListJobs(request, now)
	if err != nil {
		if errors.Is(err, operator.ErrInvalidJobRead) || errors.Is(err, store.ErrInvalidJobRead) {
			s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("jobs.query.cursor"))
			return
		}
		s.fail(w, r, "讀取工作單帳本失敗", err)
		return
	}
	view.Result = result
	if result.NextCursor != nil {
		view.NextURL = webJobListURL(request, *result.NextCursor)
	}
	s.render(w, r, "jobs.html", page{
		TitleText: localized("jobs.heading"), Nav: "jobs", Now: now.Local().Format("2006-01-02 15:04"), JobList: &view,
	})
}

// parseWebJobListRequest reads the job list query. A refused query comes back
// as the catalog sentence that says why.
func parseWebJobListRequest(r *http.Request) (operator.JobListRequest, jobsPage, *localizedText) {
	refuse := func(id string, args ...any) (operator.JobListRequest, jobsPage, *localizedText) {
		text := queryFilterText(id, args...)
		return operator.JobListRequest{}, jobsPage{}, &text
	}
	if r == nil || r.URL == nil {
		return refuse("jobs.query.missing")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return refuse("jobs.query.invalid")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return refuse("jobs.query.empty_marker")
	}
	allowed := map[string]bool{
		"machine_id": true, "state": true, "deployment_id": true,
		"resource_kind": true, "resource_id": true, "limit": true, "cursor": true, "section": true,
	}
	for key, entries := range values {
		if !allowed[key] {
			return refuse("jobs.query.unsupported", key)
		}
		// Optional form controls may submit a single empty value. Preserve
		// duplicate and malformed nonempty values for strict validation below.
		if len(entries) == 1 && entries[0] == "" {
			delete(values, key)
		}
	}

	single := func(name string, maxBytes int) (string, *localizedText) {
		entries, present := values[name]
		if !present {
			return "", nil
		}
		if len(entries) != 1 || entries[0] == "" || entries[0] != strings.TrimSpace(entries[0]) ||
			len(entries[0]) > maxBytes {
			text := localized("jobs.query.single", name)
			return "", &text
		}
		for _, char := range entries[0] {
			if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
				text := localized("jobs.query.control", name)
				return "", &text
			}
		}
		return entries[0], nil
	}
	machineID, refusal := single("machine_id", 256)
	if refusal != nil {
		return operator.JobListRequest{}, jobsPage{}, refusal
	}
	deploymentID, refusal := single("deployment_id", 256)
	if refusal != nil {
		return operator.JobListRequest{}, jobsPage{}, refusal
	}
	resourceKind, refusal := single("resource_kind", 128)
	if refusal != nil {
		return operator.JobListRequest{}, jobsPage{}, refusal
	}
	resourceID, refusal := single("resource_id", 256)
	if refusal != nil {
		return operator.JobListRequest{}, jobsPage{}, refusal
	}
	cursor, refusal := single("cursor", 2048)
	if refusal != nil {
		return operator.JobListRequest{}, jobsPage{}, refusal
	}
	section, refusal := single("section", 32)
	if refusal != nil {
		return operator.JobListRequest{}, jobsPage{}, refusal
	}
	if section != "" && section != "agent-overview" && section != "job-ledger" {
		return refuse("jobs.query.section")
	}

	limit := defaultWebJobPageSize
	if raw, present := values["limit"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return refuse("jobs.query.limit_single")
		}
		parsed, parseErr := strconv.Atoi(raw[0])
		if parseErr != nil || parsed < 1 || parsed > operator.MaxJobReadLimit {
			return refuse("jobs.query.limit_range", operator.MaxJobReadLimit)
		}
		limit = parsed
	}

	request := operator.JobListRequest{
		MachineID: machineID, DeploymentID: deploymentID,
		ResourceKind: resourceKind, ResourceID: resourceID,
		Limit: limit, Cursor: cursor,
	}
	selectedStates := make(map[deploy.JobState]bool, len(values["state"]))
	for _, raw := range values["state"] {
		state := deploy.JobState(raw)
		if raw == "" || raw != strings.TrimSpace(raw) || !deploy.IsKnownJobState(state) || selectedStates[state] {
			return refuse("jobs.query.state", raw)
		}
		selectedStates[state] = true
		request.States = append(request.States, state)
	}
	if resourceID != "" && resourceKind == "" {
		return refuse("jobs.query.resource_id")
	}

	view := jobsPage{
		MachineID: machineID, DeploymentID: deploymentID,
		ResourceKind: resourceKind, ResourceID: resourceID, Limit: limit,
		Filtered: machineID != "" || deploymentID != "" || resourceKind != "" ||
			resourceID != "" || len(selectedStates) > 0 || cursor != "",
		States: make([]jobStateOption, 0, len(deploy.AllJobStates)),
	}
	for _, state := range deploy.AllJobStates {
		view.States = append(view.States, jobStateOption{
			Value: string(state), Label: jobStateText(state), Selected: selectedStates[state],
		})
	}
	return request, view, nil
}

func webJobListURL(request operator.JobListRequest, cursor string) string {
	values := make(url.Values)
	if request.MachineID != "" {
		values.Set("machine_id", request.MachineID)
	}
	for _, state := range request.States {
		values.Add("state", string(state))
	}
	if request.DeploymentID != "" {
		values.Set("deployment_id", request.DeploymentID)
	}
	if request.ResourceKind != "" {
		values.Set("resource_kind", request.ResourceKind)
	}
	if request.ResourceID != "" {
		values.Set("resource_id", request.ResourceID)
	}
	values.Set("limit", strconv.Itoa(request.Limit))
	values.Set("cursor", cursor)
	return "/jobs?" + values.Encode()
}
