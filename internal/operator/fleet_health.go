package operator

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	FleetHealthSchemaVersion = 1
	// FleetHealthHubEventWindow is how far back the Hub's own log is read.
	FleetHealthHubEventWindow = 24 * time.Hour
	// FleetHealthHubEventLimit bounds the Hub log section. The newest events
	// are kept; Total and Truncated say how many the window held.
	FleetHealthHubEventLimit = 200
)

var ErrInvalidFleetHealthRead = errors.New("operator: invalid fleet health read request")

// FleetHealthResult is the fleet-wide evidence check the dashboard shows:
// evidence pipelines that went quiet, machines where more than one Agent
// reports, and the Hub's own log. Each section reads on its own, so one
// failed read marks that section unavailable instead of failing the others.
//
// The dead-signal and double-agent sections only ever report problems. An
// empty list means none was found in the window, not that the evidence is
// healthy.
type FleetHealthResult struct {
	SchemaVersion int                     `json:"schema_version"`
	EvaluatedAt   time.Time               `json:"evaluated_at"`
	DeadSignals   FleetDeadSignalSection  `json:"dead_signals"`
	DoubleAgents  FleetDoubleAgentSection `json:"double_agents"`
	HubEvents     FleetHubEventSection    `json:"hub_events"`
}

type FleetDeadSignalSection struct {
	Available     bool              `json:"available"`
	WindowSeconds int64             `json:"window_seconds"`
	MinRows       int               `json:"min_rows"`
	Items         []FleetDeadSignal `json:"items"`
}

// FleetDeadSignal is one machine whose column stayed empty in every row of
// the window.
type FleetDeadSignal struct {
	MachineID   string `json:"machine_id"`
	DisplayName string `json:"display_name"`
	Table       string `json:"table"`
	Column      string `json:"column"`
	Rows        int    `json:"rows"`
	Reason      string `json:"reason"`
}

type FleetDoubleAgentSection struct {
	Available         bool               `json:"available"`
	WindowSeconds     int64              `json:"window_seconds"`
	MinOverlapSeconds int64              `json:"min_overlap_seconds"`
	Items             []FleetDoubleAgent `json:"items"`
}

// FleetDoubleAgent is one machine where at least two Agent runs reported at
// the same time. Peak is the most runs alive at one moment, which can be
// fewer than len(Runs).
type FleetDoubleAgent struct {
	MachineID      string          `json:"machine_id"`
	DisplayName    string          `json:"display_name"`
	Peak           int             `json:"peak"`
	From           time.Time       `json:"from"`
	Until          time.Time       `json:"until"`
	OverlapSeconds int64           `json:"overlap_seconds"`
	Ongoing        bool            `json:"ongoing"`
	Reason         string          `json:"reason"`
	Runs           []FleetAgentRun `json:"runs"`
}

// FleetAgentRun is one Agent start. First and Last are when the Hub received
// that run's first and last check-in.
type FleetAgentRun struct {
	StartedAt time.Time `json:"started_at"`
	First     time.Time `json:"first"`
	Last      time.Time `json:"last"`
	Checkins  int       `json:"checkins"`
}

type FleetHubEventSection struct {
	Available bool            `json:"available"`
	From      time.Time       `json:"from"`
	To        time.Time       `json:"to"`
	Total     int             `json:"total"`
	Truncated bool            `json:"truncated"`
	Items     []FleetHubEvent `json:"items"`
}

// FleetHubEvent is one line of the Hub's own log, oldest first.
type FleetHubEvent struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Detail string    `json:"detail"`
}

// FleetHealth reads the three fleet-wide checks at one evaluation instant.
// A section whose read fails is logged and returned with available false and
// no items.
func (s *Service) FleetHealth(evaluatedAt time.Time) (FleetHealthResult, error) {
	if s == nil || s.store == nil || evaluatedAt.IsZero() {
		return FleetHealthResult{}, fmt.Errorf("%w: store and evaluated_at are required", ErrInvalidFleetHealthRead)
	}
	evaluatedAt = evaluatedAt.UTC()
	result := FleetHealthResult{
		SchemaVersion: FleetHealthSchemaVersion,
		EvaluatedAt:   evaluatedAt,
		DeadSignals: FleetDeadSignalSection{
			WindowSeconds: int64(store.DeadSignalWindow / time.Second),
			MinRows:       store.DeadSignalMinRows,
			Items:         []FleetDeadSignal{},
		},
		DoubleAgents: FleetDoubleAgentSection{
			WindowSeconds:     int64(store.DoubleAgentWindow / time.Second),
			MinOverlapSeconds: int64(store.DoubleAgentMinOverlap / time.Second),
			Items:             []FleetDoubleAgent{},
		},
		HubEvents: FleetHubEventSection{
			From:  evaluatedAt.Add(-FleetHealthHubEventWindow),
			To:    evaluatedAt,
			Items: []FleetHubEvent{},
		},
	}

	if rows, err := s.store.DeadSignals(evaluatedAt); err != nil {
		log.Printf("fleet health: could not read dead evidence signals: %v", err)
	} else {
		result.DeadSignals.Available = true
		result.DeadSignals.Items = projectFleetDeadSignals(rows)
	}
	if rows, err := s.store.DoubleAgents(evaluatedAt); err != nil {
		log.Printf("fleet health: could not read duplicate Agents: %v", err)
	} else {
		result.DoubleAgents.Available = true
		result.DoubleAgents.Items = projectFleetDoubleAgents(rows)
	}
	if rows, err := s.store.HubEventsBetween(result.HubEvents.From, evaluatedAt); err != nil {
		log.Printf("fleet health: could not read the Hub's own log: %v", err)
	} else {
		result.HubEvents.Available = true
		result.HubEvents.Total = len(rows)
		if len(rows) > FleetHealthHubEventLimit {
			rows = rows[len(rows)-FleetHealthHubEventLimit:]
			result.HubEvents.Truncated = true
		}
		result.HubEvents.Items = projectFleetHubEvents(rows)
	}
	return result, nil
}

func projectFleetDeadSignals(rows []store.DeadSignal) []FleetDeadSignal {
	result := make([]FleetDeadSignal, 0, len(rows))
	for _, row := range rows {
		name, _ := safeMachineDisplayName(row.DisplayName)
		result = append(result, FleetDeadSignal{
			MachineID: row.MachineID, DisplayName: name, Table: row.Table, Column: row.Column,
			Rows: row.Rows, Reason: safeMachineDerivedText(row.Reason, nil),
		})
	}
	return result
}

func projectFleetDoubleAgents(rows []store.DoubleAgent) []FleetDoubleAgent {
	result := make([]FleetDoubleAgent, 0, len(rows))
	for _, row := range rows {
		name, _ := safeMachineDisplayName(row.DisplayName)
		runs := make([]FleetAgentRun, 0, len(row.Runs))
		for _, run := range row.Runs {
			runs = append(runs, FleetAgentRun{
				StartedAt: run.StartedAt.UTC(), First: run.First.UTC(), Last: run.Last.UTC(), Checkins: run.Checkins,
			})
		}
		result = append(result, FleetDoubleAgent{
			MachineID: row.MachineID, DisplayName: name, Peak: row.Peak,
			From: row.From.UTC(), Until: row.Until.UTC(), OverlapSeconds: int64(row.Overlap / time.Second),
			Ongoing: row.Ongoing, Reason: doubleAgentReasonWithSafeName(row.Reason, row.DisplayName, name),
			Runs: runs,
		})
	}
	return result
}

// doubleAgentReasonWithSafeName replaces the registry display name that the
// Store's sentence starts with. Replacing the field alone would leave a second
// copy of unsafe control or format characters in the sentence.
func doubleAgentReasonWithSafeName(reason, rawName, safeName string) string {
	if rawName != safeName {
		switch {
		case strings.TrimSpace(rawName) == "" && strings.HasPrefix(reason, rawName):
			suffix := strings.TrimLeftFunc(strings.TrimPrefix(reason, rawName), unicode.IsSpace)
			reason = safeName
			if suffix != "" {
				reason += " " + suffix
			}
		case strings.HasPrefix(reason, rawName):
			reason = safeName + strings.TrimPrefix(reason, rawName)
		case strings.TrimSpace(rawName) != "":
			reason = strings.ReplaceAll(reason, rawName, safeName)
		}
	}
	return safeMachineDerivedText(reason, nil)
}

func projectFleetHubEvents(rows []store.HubEvent) []FleetHubEvent {
	result := make([]FleetHubEvent, 0, len(rows))
	for _, row := range rows {
		result = append(result, FleetHubEvent{
			At: row.At.UTC(), Kind: safeMachineDerivedText(row.Kind, nil), Detail: safeMachineDerivedText(row.Detail, nil),
		})
	}
	return result
}
