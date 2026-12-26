package operator

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

type FindingQuery struct {
	Status, Machine, Code, Cursor string
	Limit                         int
}

type FindingItem struct {
	store.FindingItem
	ActionKinds []MachineActionKind `json:"action_kinds"`
}

type FindingPage struct {
	Items       []FindingItem       `json:"items"`
	Counts      store.FindingCounts `json:"counts"`
	FleetCounts store.FindingCounts `json:"fleet_counts"`
	NextCursor  string              `json:"next_cursor,omitempty"`
}

const DiskSpaceFinding = "disk.space"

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

func (q FindingQuery) filter() (store.FindingFilter, error) {
	invalid := &store.OperatorRequestError{Code: "BAD_REQUEST", Detail: "Use a valid findings filter and a cursor from the same list."}
	switch q.Status {
	case "", "needs-action", "quiet", "resolved":
	default:
		return store.FindingFilter{}, invalid
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 100 || len(q.Machine) > 256 || len(q.Code) > 128 || len(q.Cursor) > 4096 {
		return store.FindingFilter{}, invalid
	}
	for _, v := range []string{q.Machine, q.Code} {
		if !utf8.ValidString(v) || strings.TrimSpace(v) != v || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return store.FindingFilter{}, invalid
		}
	}
	f := store.FindingFilter{Status: q.Status, Machine: q.Machine, Code: q.Code, Limit: q.Limit}
	if q.Cursor != "" {
		var c findingCursor
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(raw, &c) != nil || c.Before <= 0 || q.cursor(c.Before) != q.Cursor {
			return store.FindingFilter{}, invalid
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
func (s *Service) FindingCatalogue(machineID string, ctx FindingActionContext) (MachineActionCatalogue, error) {
	detail, err := s.MachineDetail(machineID, ctx.Now)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	connect, err := s.MachineConnect(detail)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	lifecycle, err := s.MachineLifecycle(machineID)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	assigned, err := s.MachineAssignedUser(machineID)
	if err != nil {
		return MachineActionCatalogue{}, err
	}
	return s.MachineActions(MachineActionsRequest{
		Detail: detail, Connect: connect, Lifecycle: lifecycle, Granted: ctx.Granted,
		OperatorTailnetUserID: ctx.OperatorTailnetUserID, AssignedUserID: assigned.UserID,
		TerminalLinked: ctx.Links != nil && ctx.Links.HasLink(machineID),
	})
}

func (s *Service) Findings(q FindingQuery, ctx FindingActionContext) (FindingPage, error) {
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
	page := FindingPage{Items: make([]FindingItem, 0, len(items)), Counts: counts.FindingCounts, FleetCounts: counts.Fleet}
	catalogues := make(map[string][]MachineAction)
	for _, item := range items {
		actions, ok := catalogues[item.MachineID]
		if !ok && item.Status != "resolved" {
			catalogue, err := s.FindingCatalogue(item.MachineID, ctx)
			if err != nil {
				return FindingPage{}, err
			}
			actions = catalogue.Actions
			catalogues[item.MachineID] = actions
		}
		row := FindingItem{FindingItem: item, ActionKinds: FindingActions(item, actions)}
		page.Items = append(page.Items, row)
	}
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

func FindingActions(item store.FindingItem, actions []MachineAction) []MachineActionKind {
	kinds := []MachineActionKind{}
	if item.Status == "resolved" {
		return kinds
	}
	relevant := findingActions[item.Code]
	if item.EvidenceState == "clearing" {
		relevant = []MachineActionKind{MachineActionDeviceSync}
	}
	for _, kind := range relevant {
		if slices.ContainsFunc(actions, func(a MachineAction) bool { return a.Kind == kind && a.Available }) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}
