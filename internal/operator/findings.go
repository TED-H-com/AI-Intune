package operator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type FindingQuery struct {
	Status, Machine, Code, Cursor string
	Limit                         int
}

type FindingItem struct {
	store.FindingItem
	ActionKinds        []MachineActionKind `json:"action_kinds"`
	AIFileRestore      string              `json:"ai_file_restore,omitempty"`
	ActionsUnavailable bool                `json:"actions_unavailable,omitempty"`
}

type FindingPage struct {
	Items       []FindingItem       `json:"items"`
	Counts      store.FindingCounts `json:"counts"`
	FleetCounts store.FindingCounts `json:"fleet_counts"`
	NextCursor  string              `json:"next_cursor,omitempty"`
}

// FindingStateError reports the selected items in request order, including
// items that have left the queue.
type FindingStateError struct {
	model.APIError
	Items []FindingState `json:"items"`
}

type FindingState struct {
	ItemID       int64      `json:"item_id"`
	MachineID    string     `json:"machine_id"`
	DisplayName  string     `json:"display_name"`
	Code         string     `json:"code"`
	CurrentState string     `json:"current_state"`
	Until        *time.Time `json:"until,omitempty"`
}

// FindingStates describes each selection in request order for a refused decision.
func FindingStates(states []store.FindingItem) []FindingState {
	items := make([]FindingState, 0, len(states))
	for _, item := range states {
		state := FindingState{
			ItemID: item.ItemID, MachineID: item.MachineID, DisplayName: item.DisplayName,
			Code: item.Code, CurrentState: item.Status,
		}
		switch {
		case item.Resolution == "retired":
			state.CurrentState = "retired"
		case item.Status == "resolved":
			state.CurrentState = "cleared"
		case item.Decision != nil:
			state.CurrentState, state.Until = item.Decision.Decision, &item.Decision.Until
		}
		items = append(items, state)
	}
	return items
}

func IsFindingStateError(code string) bool {
	return code == "FINDING_NOT_OPEN" || code == "FINDING_NOT_QUIET" || code == store.OperatorCodePreconditionFailed
}

const (
	DiskSpaceFinding      = "disk.space"
	aiFileTakeoverFinding = "config.ai-file-takeover"
	aiFileDriftedFinding  = "config.ai-file-drifted"
)

var findingActions = map[string][]MachineActionKind{
	"identity.conflict":           {MachineActionIdentityAccept, MachineActionConnect, MachineActionRetire},
	"reachability.never-reported": {MachineActionRevokeEnrollToken, MachineActionRetire},
	"reachability.unreachable":    {MachineActionConnect, MachineActionDeviceSync, MachineActionRetire},
	"agent.restart-loop":          {MachineActionDeviceSync, MachineActionCollectDiagnostics},
	"machine.reboot-loop":         {MachineActionDeviceSync, MachineActionCollectDiagnostics},
	"agent.observation-stale":     {MachineActionDeviceSync, MachineActionCollectDiagnostics},
	DiskSpaceFinding:              {MachineActionOpenTerminal, MachineActionDeviceSync, MachineActionCollectDiagnostics},
	"workload.openclaw":           {MachineActionOpenTerminal, MachineActionDeviceSync, MachineActionCollectDiagnostics},
	"workload.task-signal":        {MachineActionOpenTerminal, MachineActionDeviceSync},
	"workload.artifact":           {MachineActionOpenTerminal, MachineActionDeviceSync},
	"workload.events":             {MachineActionOpenTerminal, MachineActionDeviceSync},
	"credential.health":           {MachineActionOpenTerminal, MachineActionDeviceSync},
	"config.ai-file-unsafe":       {MachineActionOpenTerminal, MachineActionDeviceSync},
	"config.ai-file-unreadable":   {MachineActionOpenTerminal, MachineActionDeviceSync},
	aiFileTakeoverFinding:         {MachineActionDeviceSync},
	aiFileDriftedFinding:          {MachineActionDeviceSync},
	"config.ai-file-secret":       {MachineActionOpenTerminal, MachineActionDeviceSync},
	"config.ai-policy-rejected":   {MachineActionOpenTerminal, MachineActionDeviceSync, MachineActionCollectDiagnostics},
	"memory.oom":                  {MachineActionDeviceSync, MachineActionCollectDiagnostics},
}

type findingCursor struct {
	Before                int64
	Status, Machine, Code string
}

func (q FindingQuery) cursor(before int64) string {
	raw, _ := json.Marshal(findingCursor{before, q.Status, q.Machine, q.Code})
	return base64.RawURLEncoding.EncodeToString(raw)
}

const FindingCursorMessage = "Use next_cursor from the previous page with the same filters, or leave cursor out to start from the first page."

func (q FindingQuery) ValidStatus() bool {
	switch q.Status {
	case "", "needs-action", "quiet", "resolved":
		return true
	default:
		return false
	}
}

func (q FindingQuery) filter() (store.FindingFilter, error) {
	invalid := func(detail string) (store.FindingFilter, error) {
		return store.FindingFilter{}, &store.OperatorRequestError{Code: "BAD_REQUEST", Detail: detail}
	}
	if !q.ValidStatus() {
		return invalid("Set status to needs-action, quiet or resolved.")
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 100 {
		return invalid("Set limit to 1 through 100.")
	}
	valid := func(v string, limit int) bool {
		return len(v) <= limit && utf8.ValidString(v) && strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0
	}
	if !valid(q.Machine, 256) {
		return invalid("Set machine to a device name or ID of up to 256 bytes, without leading or trailing spaces.")
	}
	if !valid(q.Code, 128) {
		return invalid("Set code to a finding code of up to 128 bytes, without leading or trailing spaces.")
	}
	f := store.FindingFilter{Status: q.Status, Machine: q.Machine, Code: q.Code, Limit: q.Limit}
	if q.Cursor != "" {
		if len(q.Cursor) > 4096 {
			return invalid(FindingCursorMessage)
		}
		var c findingCursor
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(raw, &c) != nil || c.Before <= 0 || q.cursor(c.Before) != q.Cursor {
			return invalid(FindingCursorMessage)
		}
		f.BeforeID = c.Before
	}
	return f, nil
}

type FindingActionContext struct {
	Now                   time.Time
	Granted               MachineActionGrant
	OperatorTailnetUserID string
	Links                 interface{ HasLink(string) bool }
}

// FindingCatalogue reads one device for the page using the caller's clock and live link registry.
func (s *Service) FindingCatalogue(request context.Context, machineID string, ctx FindingActionContext, kinds []MachineActionKind) (MachineActionCatalogue, error) {
	req := MachineActionsRequest{Kinds: kinds, Granted: ctx.Granted, OperatorTailnetUserID: ctx.OperatorTailnetUserID}
	at, err := machineEvaluationTime(ctx.Now)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	raw, err := s.store.MachineActionDetail(machineID, at, req.wants(MachineActionConnect), req.wants(MachineActionIdentityAccept))
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	req.Detail = MachineDetailResult{
		Item: machineSummary(raw.Machine, nil, nil, nil, nil, nil), EvaluatedAt: at, detail: &raw,
	}
	for _, hint := range raw.IdentityHints {
		if hint.Active {
			req.Detail.IdentityHints.ActiveCount++
		}
	}
	if req.wants(MachineActionConnect) {
		req.Connect, err = s.MachineConnect(req.Detail)
		if err != nil {
			return MachineActionCatalogue{}, err
		}
	}
	req.Lifecycle, err = s.MachineLifecycle(machineID)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	if req.wants(MachineActionOpenTerminal) {
		req.AssignedUserID = raw.Machine.AssignedUserID
		req.TerminalLinked = ctx.Links != nil && ctx.Links.HasLink(machineID)
	}
	return s.machineActions(request, req, true)
}

// FindingNextSteps keeps list order while sharing one restricted catalogue
// across all visible items for each device, including nonadjacent rows.
func (s *Service) FindingNextSteps(request context.Context, items []store.FindingItem, ctx FindingActionContext) ([]FindingItem, error) {
	kinds := make(map[string][]MachineActionKind)
	for _, item := range items {
		for _, kind := range findingActionKinds(item) {
			if !slices.Contains(kinds[item.MachineID], kind) {
				kinds[item.MachineID] = append(kinds[item.MachineID], kind)
			}
		}
	}
	rows := make([]FindingItem, 0, len(items))
	type steps struct {
		actions     []MachineAction
		unavailable bool
	}
	catalogues := make(map[string]steps)
	for _, item := range items {
		id := item.MachineID
		if err := request.Err(); err != nil {
			return nil, err
		}
		device, ok := catalogues[id]
		if !ok && item.Status != "resolved" && len(kinds[id]) > 0 {
			catalogue, err := s.FindingCatalogue(request, id, ctx, kinds[id])
			if request.Err() != nil {
				return nil, request.Err()
			}
			if err != nil {
				device.unavailable = true
				log.Printf("operator: finding catalogue machine=%q error=%s", id, findingCatalogueError(err))
			} else {
				device.actions = catalogue.Actions
			}
			catalogues[id] = device
		}
		row := FindingItem{FindingItem: item, ActionKinds: FindingActions(item, device.actions),
			ActionsUnavailable: item.Status != "resolved" && device.unavailable}
		if ctx.Granted.Admin && !row.ActionsUnavailable && item.Status != "resolved" && (item.Code == aiFileTakeoverFinding || item.Code == aiFileDriftedFinding) {
			plan, err := s.PreviewAIFileRestore(store.AIFileRestoreRequest{MachineID: id, FileID: aipolicy.FileID(item.Subject)})
			if request.Err() != nil {
				return nil, request.Err()
			}
			var refusal *store.OperatorRequestError
			if err == nil {
				row.AIFileRestore = plan.Operation
			} else if status, _, _ := HTTPError(err); status >= 500 && !errors.As(err, &refusal) {
				row.ActionsUnavailable = true
				row.ActionKinds = []MachineActionKind{}
				log.Printf("operator: finding restore preview machine=%q error=%s", id, findingCatalogueError(err))
			}
		}
		rows = append(rows, row)
	}
	if err := request.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

// Errors may contain observation text. Log only the refusal code or error class.
func findingCatalogueError(err error) string {
	var rejection *store.OperatorRequestError
	switch {
	case errors.As(err, &rejection):
		return rejection.Code
	case store.IsBusy(err):
		return "store_busy"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, store.ErrNotFound):
		return "machine_not_found"
	default:
		for errors.Unwrap(err) != nil {
			err = errors.Unwrap(err)
		}
		return fmt.Sprintf("%T", err)
	}
}

func (s *Service) Findings(request context.Context, q FindingQuery, ctx FindingActionContext) (FindingPage, error) {
	filter, err := q.filter()
	if err != nil {
		return FindingPage{}, err
	}
	if filter.Machine != "" {
		scope, err := s.store.FindingScope(filter.Machine)
		if err != nil {
			return FindingPage{}, err
		}
		if len(scope) == 0 {
			return FindingPage{}, &store.OperatorRequestError{Code: store.OperatorCodeMachineNotFound, Detail: "Device not found."}
		}
	}
	items, counts, more, err := s.store.ListFindings(ctx.Now, filter)
	if err != nil {
		return FindingPage{}, err
	}
	rows, err := s.FindingNextSteps(request, items, ctx)
	if err != nil {
		return FindingPage{}, err
	}
	page := FindingPage{Items: rows, Counts: counts.FindingCounts, FleetCounts: counts.Fleet}
	if more {
		page.NextCursor = q.cursor(items[len(items)-1].ItemID)
	}
	return page, nil
}

func (s *Service) PreviewFindings(r store.FindingRequest) (store.FindingReceipt, error) {
	return s.store.PreviewFindings(r)
}

func (s *Service) ApplyFindings(r store.FindingRequest, key string, actor Actor) (store.FindingReceipt, error) {
	return s.store.ApplyFindings(r, key, auditFromActor(actor))
}

func findingActionKinds(item store.FindingItem) []MachineActionKind {
	if item.Status == "resolved" {
		return nil
	}
	if item.EvidenceState == "clearing" {
		return []MachineActionKind{MachineActionDeviceSync}
	}
	return findingActions[item.Code]
}

func FindingActions(item store.FindingItem, actions []MachineAction) []MachineActionKind {
	kinds := []MachineActionKind{}
	for _, kind := range findingActionKinds(item) {
		if slices.ContainsFunc(actions, func(a MachineAction) bool { return a.Kind == kind && a.Available }) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}
