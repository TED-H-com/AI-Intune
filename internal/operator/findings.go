package operator

import (
	"encoding/base64"
	"encoding/json"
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
	Items      []FindingItem       `json:"items"`
	Counts     store.FindingCounts `json:"counts"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

const DiskSpaceFinding = "disk.space"

var findingActions = map[string][]MachineActionKind{
	"identity.conflict":           {MachineActionConnect, MachineActionRetire},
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

func (s *Service) Findings(q FindingQuery, grant MachineActionGrant, now time.Time) (FindingPage, error) {
	filter, err := q.filter()
	if err != nil {
		return FindingPage{}, err
	}
	items, counts, more, err := s.store.ListFindings(now, filter)
	if err != nil {
		return FindingPage{}, err
	}
	page := FindingPage{Items: make([]FindingItem, 0, len(items)), Counts: counts}
	for _, item := range items {
		row := FindingItem{FindingItem: item, ActionKinds: FindingActions(item.Code, grant)}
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

func FindingActions(code string, grant MachineActionGrant) []MachineActionKind {
	kinds := []MachineActionKind{}
	for _, kind := range findingActions[code] {
		if grant.holds(machineActionShapes[kind].capability) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}
