package store

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

type FindingFilter struct {
	Status, Machine, Code string
	Limit                 int
	BeforeID              int64
}

func (f FindingFilter) matches(i FindingItem) bool {
	return (f.BeforeID == 0 || i.ItemID < f.BeforeID) &&
		(f.Status == "" || i.Status == f.Status) &&
		(f.Code == "" || i.Code == f.Code) &&
		(f.Machine == "" || i.MachineID == f.Machine || i.DisplayName == f.Machine)
}

type FindingCounts struct {
	NeedsAction int `json:"needs-action"`
	Quiet       int `json:"quiet"`
	Resolved    int `json:"resolved"`
}

type FindingDecision struct {
	DecisionID         int64      `json:"decision_id"`
	Decision           string     `json:"decision"`
	Reason             string     `json:"reason"`
	Actor              string     `json:"actor"`
	DecidedAt          time.Time  `json:"decided_at"`
	Until              time.Time  `json:"until"`
	SeverityAtDecision int        `json:"severity_at_decision"`
	EndedAt            *time.Time `json:"ended_at,omitempty"`
	EndReason          string     `json:"end_reason,omitempty"`
}

type FindingSyncJob struct {
	JobID     string    `json:"job_id"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

type FindingItem struct {
	ItemID       int64            `json:"item_id"`
	MachineID    string           `json:"machine_id"`
	DisplayName  string           `json:"display_name"`
	Kind         string           `json:"kind"`
	Code         string           `json:"code"`
	Subject      string           `json:"subject"`
	Severity     int              `json:"severity"`
	Status       string           `json:"status"`
	DeviceState  state.State      `json:"device_state"`
	Message      string           `json:"message,omitempty"`
	FirstSeenAt  time.Time        `json:"first_seen_at"`
	ChangedAt    time.Time        `json:"changed_at"`
	EvidenceAt   *time.Time       `json:"evidence_at,omitempty"`
	Decision     *FindingDecision `json:"decision,omitempty"`
	LastDecision *FindingDecision `json:"last_decision,omitempty"`
	ResolvedAt   *time.Time       `json:"resolved_at,omitempty"`
	Resolution   string           `json:"resolution,omitempty"`
	SyncJob      *FindingSyncJob  `json:"sync_job,omitempty"`
}

// QuietDevices returns the earliest deadline only for fully quiet devices.
func (s *Store) QuietDevices(now time.Time, machines []MachineRow) (map[string]time.Time, error) {
	rows, err := s.rdb.Query(`SELECT i.machine_id,i.finding_key,i.severity,COALESCE(d.until,''),COALESCE(d.severity_at_decision,0)
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 WHERE i.resolved_at IS NULL AND m.retired_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live := currentFindings(machines)
	quiet := map[string]time.Time{}
	for rows.Next() {
		var machine, key, raw string
		var severity, atDecision int
		if err := rows.Scan(&machine, &key, &severity, &raw, &atDecision); err != nil {
			return nil, err
		}
		k := findingIdentity{machine, key}
		severity = max(severity, live[k].Severity)
		delete(live, k)
		until := parseTime(raw)
		if decisionEnd(now, until, severity, atDecision, false) != "" {
			until = time.Time{}
		}
		if prior, ok := quiet[machine]; !ok || until.Before(prior) {
			quiet[machine] = until
		}
	}
	// Unmatched findings can still be inside the tracker delay.
	for k := range live {
		delete(quiet, k.machine)
	}
	for id, until := range quiet {
		if until.IsZero() {
			delete(quiet, id)
		}
	}
	return quiet, rows.Err()
}

// ListFindings counts the entire fleet before applying the cursor and filters.
// Both the count and the selected decisions come from the same reader snapshot.
func (s *Store) ListFindings(now time.Time, filter FindingFilter) ([]FindingItem, FindingCounts, bool, error) {
	return s.listFindings(now, filter, nil)
}
func (s *Store) listFindings(now time.Time, filter FindingFilter, selectRows func([]FindingItem) []FindingItem) ([]FindingItem, FindingCounts, bool, error) {
	var counts FindingCounts
	ov, err := s.Overview(now)
	if err != nil {
		return nil, counts, false, err
	}
	machines := make(map[string]MachineRow, len(ov.Machines))
	for _, m := range ov.Machines {
		machines[m.MachineID] = m
	}
	live := currentFindings(ov.Machines)
	tx, err := s.rdb.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, counts, false, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT i.item_id,i.machine_id,m.display_name,m.retired_at IS NOT NULL,i.finding_key,
 i.kind,i.code,i.subject,i.severity,i.first_seen_at,i.changed_at,i.resolved_at,COALESCE(i.resolution,''),
 COALESCE(d.decision_id,0),COALESCE(d.decision,''),COALESCE(d.actor,''),COALESCE(d.reason,''),
 COALESCE(d.decided_at,''),COALESCE(d.until,''),COALESCE(d.severity_at_decision,0)
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON i.resolved_at IS NULL AND d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 WHERE i.resolved_at IS NULL OR i.resolved_at>=? ORDER BY i.item_id DESC`, fmtTime(now.Add(-14*24*time.Hour)))
	if err != nil {
		return nil, counts, false, err
	}
	defer rows.Close()
	items := []FindingItem{}
	more := false
	for rows.Next() {
		var item FindingItem
		var d FindingDecision
		var key, first, changed, decided, until string
		var resolved sql.NullString
		var retired bool
		if err := rows.Scan(&item.ItemID, &item.MachineID, &item.DisplayName, &retired, &key,
			&item.Kind, &item.Code, &item.Subject, &item.Severity, &first, &changed, &resolved, &item.Resolution,
			&d.DecisionID, &d.Decision, &d.Actor, &d.Reason, &decided, &until, &d.SeverityAtDecision); err != nil {
			return nil, counts, false, err
		}
		if d.DecisionID != 0 {
			d.DecidedAt, d.Until = parseTime(decided), parseTime(until)
			d.EndReason = decisionEnd(now, d.Until, item.Severity, d.SeverityAtDecision, retired)
			if d.EndReason == "" {
				item.Decision = &d
			} else {
				ended := now
				if d.EndReason == "expired" {
					ended = d.Until
				}
				d.EndedAt = &ended
				item.LastDecision = &d
			}
		}
		switch {
		case resolved.Valid:
			item.Status = "resolved"
			counts.Resolved++
		case item.Decision != nil:
			item.Status = "quiet"
			counts.Quiet++
		default:
			item.Status = "needs-action"
			counts.NeedsAction++
		}
		if !filter.matches(item) {
			continue
		}
		if filter.Limit > 0 && len(items) >= filter.Limit {
			more = true
			continue
		}
		item.FirstSeenAt, item.ChangedAt, item.ResolvedAt = parseTime(first), parseTime(changed), parseTimePtr(resolved)
		m := machines[item.MachineID]
		item.DeviceState = m.State
		if retired {
			item.DeviceState = "Retired"
		}
		if !resolved.Valid {
			item.Message = live[findingIdentity{item.MachineID, key}].Message
		}
		evidence := m.Facts.LastCheckinReceived
		if m.Facts.LastObservation.After(evidence) {
			evidence = m.Facts.LastObservation
		}
		if !evidence.IsZero() {
			item.EvidenceAt = &evidence
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, counts, false, err
	}
	if selectRows != nil {
		items = selectRows(items)
	}
	if len(items) > 0 {
		if err := findingHistory(tx, items); err != nil {
			return nil, counts, false, err
		}
	}
	return items, counts, more, tx.Commit()
}

// Only look up job and decision history for the returned page.
func findingHistory(tx *sql.Tx, items []FindingItem) error {
	args := make([]any, len(items))
	byID := map[int64]*FindingItem{}
	for i := range items {
		args[i] = items[i].ItemID
		byID[items[i].ItemID] = &items[i]
	}
	rows, err := tx.Query(`SELECT i.item_id,j.job_id,j.state,j.created_at,
 d.decision_id,d.decision,d.reason,d.actor,d.decided_at,d.until,d.severity_at_decision,d.ended_at,d.end_reason,
 CASE WHEN m.retired_at IS NOT NULL THEN (SELECT MAX(received_at) FROM machine_checkins WHERE machine_id=i.machine_id) END,
 CASE WHEN m.retired_at IS NOT NULL THEN (SELECT MAX(received_at) FROM observed_state WHERE machine_id=i.machine_id) END
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN jobs j ON j.job_id=(SELECT j2.job_id FROM jobs j2 JOIN desired_state ds ON ds.desired_id=j2.desired_id
 WHERE j2.machine_id=i.machine_id AND ds.resource_kind='device' AND ds.resource_id='sync'
 AND j2.created_at>=i.first_seen_at ORDER BY j2.created_at DESC,j2.revision DESC,j2.job_id DESC LIMIT 1)
 LEFT JOIN finding_decisions d ON d.decision_id=(SELECT decision_id FROM finding_decisions
 WHERE machine_id=i.machine_id AND finding_key=i.finding_key
 AND decided_at>=i.first_seen_at
 AND ((i.resolved_at IS NULL AND ended_at IS NOT NULL) OR decided_at<=i.resolved_at)
 ORDER BY decided_at DESC,decision_id DESC LIMIT 1)
 WHERE i.item_id IN (?`+strings.Repeat(",?", len(items)-1)+")", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var job, status, created, decision, reason, actor, decided, until, ended, endReason, checkin, obs sql.NullString
		var decisionID, severity sql.NullInt64
		if err := rows.Scan(&id, &job, &status, &created, &decisionID, &decision, &reason, &actor,
			&decided, &until, &severity, &ended, &endReason, &checkin, &obs); err != nil {
			return err
		}
		item := byID[id]
		if item.DeviceState == "Retired" {
			item.EvidenceAt = parseTimePtr(checkin)
			if item.EvidenceAt == nil || parseTimeNull(obs).After(*item.EvidenceAt) {
				item.EvidenceAt = parseTimePtr(obs)
			}
		}
		if job.Valid {
			item.SyncJob = &FindingSyncJob{job.String, status.String, parseTimeNull(created)}
		}
		if decisionID.Valid && item.LastDecision == nil {
			item.LastDecision = &FindingDecision{
				DecisionID: decisionID.Int64, Decision: decision.String, Reason: reason.String, Actor: actor.String,
				DecidedAt: parseTimeNull(decided), Until: parseTimeNull(until), SeverityAtDecision: int(severity.Int64),
				EndedAt: parseTimePtr(ended), EndReason: endReason.String,
			}
		}
	}
	return rows.Err()
}

// AttentionItems orders each section before fetching history for the visible rows.
func (s *Store) AttentionItems(now time.Time, machine string) ([]FindingItem, FindingCounts, error) {
	var totals FindingCounts
	items, _, _, err := s.listFindings(now, FindingFilter{}, func(rows []FindingItem) []FindingItem {
		var active, quiet, done []FindingItem
		for _, item := range rows {
			if machine != "" && item.MachineID != machine {
				continue
			}
			switch item.Status {
			case "needs-action":
				active = append(active, item)
			case "quiet":
				quiet = append(quiet, item)
			case "resolved":
				done = append(done, item)
			}
		}
		totals = FindingCounts{len(active), len(quiet), len(done)}
		sort.SliceStable(active, func(i, j int) bool {
			a, b := active[i], active[j]
			if a.Severity != b.Severity {
				return a.Severity > b.Severity
			}
			return a.FirstSeenAt.Before(b.FirstSeenAt)
		})
		sort.SliceStable(quiet, func(i, j int) bool { return quiet[i].Decision.Until.Before(quiet[j].Decision.Until) })
		sort.SliceStable(done, func(i, j int) bool { return done[i].ResolvedAt.After(*done[j].ResolvedAt) })
		// Keep device groups in the order of their highest priority item.
		groups := map[string][]FindingItem{}
		var devices []string
		for _, a := range active[:min(len(active), AttentionLimit)] {
			if _, ok := groups[a.MachineID]; !ok {
				devices = append(devices, a.MachineID)
			}
			groups[a.MachineID] = append(groups[a.MachineID], a)
		}
		result := rows[:0]
		for _, id := range devices {
			result = append(result, groups[id]...)
		}
		result = append(result, quiet[:min(len(quiet), AttentionLimit)]...)
		return append(result, done[:min(len(done), AttentionLimit)]...)
	})
	return items, totals, err
}

const AttentionLimit = 200

// OpenFindingSummary reads only the open keys needed for the dashboard or one device.
func (s *Store) OpenFindingSummary(now time.Time, machine string) (int, map[string]FindingDecision, error) {
	query := `SELECT i.finding_key,i.severity,d.decision,d.actor,d.until,d.severity_at_decision
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 WHERE i.resolved_at IS NULL AND m.retired_at IS NULL`
	var args []any
	if machine != "" {
		query += " AND i.machine_id=?"
		args = append(args, machine)
	}
	rows, err := s.rdb.Query(query, args...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	n := 0
	decisions := map[string]FindingDecision{}
	for rows.Next() {
		var key string
		var severity int
		var action, actor, until sql.NullString
		var at sql.NullInt64
		if err := rows.Scan(&key, &severity, &action, &actor, &until, &at); err != nil {
			return 0, nil, err
		}
		deadline := parseTimeNull(until)
		if decisionEnd(now, deadline, severity, int(at.Int64), false) != "" {
			n++
		} else if machine != "" {
			decisions[key] = FindingDecision{Decision: action.String, Actor: actor.String, Until: deadline}
		}
	}
	return n, decisions, rows.Err()
}

// Count pending requests without running ListJoins' housekeeping or limiting the result to its first page.
func (s *Store) AttentionQueueCounts(now time.Time) (loops, joins int, err error) {
	err = s.rdb.QueryRow(`SELECT (SELECT COUNT(*) FROM loop_episodes WHERE resolved_at IS NULL),
 (SELECT COUNT(*) FROM join_requests WHERE state='pending' AND expires_at>?)`, fmtTime(now)).Scan(&loops, &joins)
	return
}
