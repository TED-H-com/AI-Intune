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

func (f FindingFilter) inScope(i FindingItem) bool {
	return (f.Code == "" || i.Code == f.Code) &&
		(f.Machine == "" || i.MachineID == f.Machine || i.DisplayName == f.Machine)
}

// FindingScopeMachine is one registration selected by a findings machine filter.
type FindingScopeMachine struct {
	MachineID   string `json:"machine_id"`
	DisplayName string `json:"display_name"`
	Retired     bool   `json:"retired"`
}

// FindingScope lists the registrations a findings machine filter selects: an
// exact machine ID or an exact current display name, retired ones included. It
// is the registry side of FindingFilter.inScope, so an empty result means the
// value names no device, not that the device has no items.
func (s *Store) FindingScope(machine string) ([]FindingScopeMachine, error) {
	if machine == "" {
		return nil, nil
	}
	rows, err := s.rdb.Query(`SELECT machine_id,display_name,retired_at IS NOT NULL FROM machine_registry
 WHERE machine_id=? OR display_name=? ORDER BY machine_id`, machine, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FindingScopeMachine
	for rows.Next() {
		var m FindingScopeMachine
		if err := rows.Scan(&m.MachineID, &m.DisplayName, &m.Retired); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type FindingCounts struct {
	NeedsAction  int        `json:"needs-action"`
	Quiet        int        `json:"quiet"`
	Resolved     int        `json:"resolved"`
	Confirming   int        `json:"confirming"`
	ConfirmingAt *time.Time `json:"confirming_at,omitempty"`
}

type FindingPageCounts struct {
	FindingCounts
	Fleet FindingCounts
}

func (c *FindingCounts) count(status string) {
	switch status {
	case "resolved":
		c.Resolved++
	case "quiet":
		c.Quiet++
	case "needs-action":
		c.NeedsAction++
	}
}

// Match the local-user: prefix and look up the account by primary key, including disabled accounts.
const findingActorJoin = ` LEFT JOIN hub_accounts a ON substr(d.actor,1,11)='local-user:' AND a.account_id=substr(d.actor,12) `

type FindingDecision struct {
	DecisionID         int64      `json:"decision_id"`
	Decision           string     `json:"decision"`
	Reason             string     `json:"reason"`
	Actor              string     `json:"actor"`
	ActorName          string     `json:"actor_name"`
	DecidedAt          time.Time  `json:"decided_at"`
	Until              time.Time  `json:"until"`
	SeverityAtDecision int        `json:"severity_at_decision"`
	EndedAt            *time.Time `json:"ended_at,omitempty"`
	EndReason          string     `json:"end_reason,omitempty"`
}

type FindingSyncJob struct {
	JobID      string     `json:"job_id"`
	State      string     `json:"state"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type FindingItem struct {
	ItemID        int64            `json:"item_id"`
	MachineID     string           `json:"machine_id"`
	DisplayName   string           `json:"display_name"`
	Kind          string           `json:"kind"`
	Code          string           `json:"code"`
	Subject       string           `json:"subject"`
	Severity      int              `json:"severity"`
	Status        string           `json:"status"`
	DeviceState   state.State      `json:"device_state,omitempty"`
	Message       string           `json:"message,omitempty"`
	FirstSeenAt   time.Time        `json:"first_seen_at"`
	ChangedAt     time.Time        `json:"changed_at"`
	EvidenceState string           `json:"evidence_state,omitempty"`
	AbsentSince   *time.Time       `json:"absent_since,omitempty"`
	ClearsAfter   *time.Time       `json:"clears_after,omitempty"`
	LastContactAt *time.Time       `json:"last_contact_at,omitempty"`
	Decision      *FindingDecision `json:"decision,omitempty"`
	LastDecision  *FindingDecision `json:"last_decision,omitempty"`
	ResolvedAt    *time.Time       `json:"resolved_at,omitempty"`
	Resolution    string           `json:"resolution,omitempty"`
	SyncJob       *FindingSyncJob  `json:"sync_job,omitempty"`
}

type AbsentFinding struct {
	Code, Subject, EvidenceState string
	Severity                     int
	// ClearsAfter is when a clearing item leaves the queue if its finding
	// stays absent. It is zero when the Hub has not timed the absence.
	ClearsAfter time.Time
}

// QuietDevices returns the earliest decision deadline for each device with
// at least one open item and active decisions on all open items. It also
// returns each device's decided keys and absent open items without decisions.
// Decided keys include clearing items and live recurrences before an item opens.
func (s *Store) QuietDevices(now time.Time, machines []MachineRow) (map[string]time.Time, map[string]map[string]bool, map[string][]AbsentFinding, error) {
	absences := s.findings.absences.Load()
	rows, err := s.rdb.Query(`SELECT i.item_id,i.machine_id,i.finding_key,i.code,i.subject,i.severity,COALESCE(d.until,''),COALESCE(d.severity_at_decision,0)
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 WHERE i.resolved_at IS NULL AND m.retired_at IS NULL
 UNION ALL
 SELECT 0,d.machine_id,d.finding_key,'','',NULL,d.until,d.severity_at_decision
 FROM finding_decisions d JOIN machine_registry m USING(machine_id)
 WHERE d.ended_at IS NULL AND m.retired_at IS NULL AND NOT EXISTS (
 SELECT 1 FROM finding_items i WHERE i.machine_id=d.machine_id AND i.finding_key=d.finding_key AND i.resolved_at IS NULL)`)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	states := make(map[string]state.State, len(machines))
	for _, m := range machines {
		states[m.MachineID] = m.State
	}
	live := currentFindings(machines)
	absent := map[string][]AbsentFinding{}
	quiet := map[string]time.Time{}
	decided := map[string]map[string]bool{}
	for rows.Next() {
		var machine, key, code, subject, raw string
		var itemID int64
		var severity sql.NullInt64
		var atDecision int
		if err := rows.Scan(&itemID, &machine, &key, &code, &subject, &severity, &raw, &atDecision); err != nil {
			return nil, nil, nil, err
		}
		finding, present := live[findingIdentity{machine, key}]
		until := parseTime(raw)
		if decisionEnd(now, until, max(int(severity.Int64), finding.Severity), atDecision, false) != "" {
			until = time.Time{}
		} else if severity.Valid || present {
			if decided[machine] == nil {
				decided[machine] = make(map[string]bool)
			}
			decided[machine][key] = true
		}
		if !severity.Valid {
			continue
		}
		if !present && until.IsZero() {
			item := AbsentFinding{
				Code: code, Subject: subject, Severity: int(severity.Int64), EvidenceState: absentEvidence(code, states[machine]),
			}
			if item.EvidenceState == "clearing" && absences != nil {
				if since, ok := (*absences)[itemID]; ok {
					item.ClearsAfter = since.Add(findingDelay)
				}
			}
			absent[machine] = append(absent[machine], item)
		}
		if prior, ok := quiet[machine]; !ok || until.Before(prior) {
			quiet[machine] = until
		}
	}
	for id, until := range quiet {
		if until.IsZero() {
			delete(quiet, id)
		}
	}
	return quiet, decided, absent, rows.Err()
}

// ListFindings counts the fleet and the machine/code scope before filtering
// by status or cursor, from the same snapshot as the selected decisions.
func (s *Store) ListFindings(now time.Time, filter FindingFilter) ([]FindingItem, FindingPageCounts, bool, error) {
	return s.listFindings(now, filter, nil)
}
func (s *Store) listFindings(now time.Time, filter FindingFilter, selectRows func([]FindingItem) []FindingItem) ([]FindingItem, FindingPageCounts, bool, error) {
	var counts FindingPageCounts
	ov, err := s.Overview(now)
	if err != nil {
		return nil, counts, false, err
	}
	machines := make(map[string]MachineRow, len(ov.Machines))
	for _, m := range ov.Machines {
		machines[m.MachineID] = m
	}
	live := currentFindings(ov.Machines)
	confirming := s.confirmingCandidates()
	tx, err := s.rdb.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, counts, false, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT i.item_id,i.machine_id,m.display_name,m.retired_at IS NOT NULL,i.finding_key,
 i.kind,i.code,i.subject,i.severity,i.first_seen_at,i.changed_at,i.resolved_at,COALESCE(i.resolution,''),
 COALESCE(d.decision_id,0),COALESCE(d.decision,''),COALESCE(d.actor,''),COALESCE(a.username,d.actor,''),COALESCE(d.reason,''),
 COALESCE(d.decided_at,''),COALESCE(d.until,''),COALESCE(d.severity_at_decision,0)
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON i.resolved_at IS NULL AND d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 `+findingActorJoin+` WHERE (i.resolved_at IS NULL AND m.retired_at IS NULL) OR i.resolved_at>=? ORDER BY i.item_id DESC`, fmtTime(now.Add(-14*24*time.Hour)))
	if err != nil {
		return nil, counts, false, err
	}
	defer rows.Close()
	absences := s.findings.absences.Load()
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
			&d.DecisionID, &d.Decision, &d.Actor, &d.ActorName, &d.Reason, &decided, &until, &d.SeverityAtDecision); err != nil {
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
		case item.Decision != nil:
			item.Status = "quiet"
		default:
			item.Status = "needs-action"
		}
		if !resolved.Valid {
			delete(confirming, findingIdentity{item.MachineID, key})
		}
		counts.Fleet.count(item.Status)
		if !filter.inScope(item) {
			continue
		}
		counts.count(item.Status)
		if (filter.BeforeID != 0 && item.ItemID >= filter.BeforeID) || (filter.Status != "" && item.Status != filter.Status) {
			continue
		}
		if filter.Limit > 0 && len(items) >= filter.Limit {
			more = true
			continue
		}
		item.FirstSeenAt, item.ChangedAt, item.ResolvedAt = parseTime(first), parseTime(changed), parseTimePtr(resolved)
		m, known := machines[item.MachineID]
		if !resolved.Valid && known {
			item.DeviceState = m.State
			if at := m.Facts.LastCheckinReceived; !at.IsZero() {
				item.LastContactAt = &at
			}
			if f, present := live[findingIdentity{item.MachineID, key}]; present {
				item.Message = f.Message
				item.EvidenceState = "current"
			} else {
				item.EvidenceState = absentEvidence(item.Code, m.State)
				if item.EvidenceState == "clearing" && absences != nil {
					if since, ok := (*absences)[item.ItemID]; ok {
						after := since.Add(findingDelay)
						item.AbsentSince, item.ClearsAfter = &since, &after
					}
				}
			}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, counts, false, err
	}
	for k, p := range confirming {
		if _, present := live[k]; !present {
			continue
		}
		counts.Fleet.confirm(p.since)
		if filter.inScope(FindingItem{MachineID: k.machine, DisplayName: machines[k.machine].DisplayName, Code: p.code}) {
			counts.confirm(p.since)
		}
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

// An open item's sync comes from the device's own sync requests, so the
// lookup costs what operators requested, not every job the device ran.
func findingHistoryQuery(size int) string {
	return `WITH page AS (SELECT item_id FROM finding_items WHERE item_id IN (?` + strings.Repeat(",?", size-1) + `))
 SELECT c.item_id,c.job_id,COALESCE(j.state,c.job_state),c.created_at,COALESCE(j.terminal_at,c.finished_at),
 c.decision_id,c.decision,c.reason,c.actor,c.actor_name,c.decided_at,c.until,c.severity_at_decision,c.ended_at,c.end_reason
 FROM finding_closures c LEFT JOIN jobs j ON j.job_id=c.job_id WHERE c.item_id IN page
 UNION ALL
 SELECT i.item_id,j.job_id,j.state,j.created_at,j.terminal_at,
 d.decision_id,d.decision,d.reason,d.actor,COALESCE(a.username,d.actor),d.decided_at,d.until,d.severity_at_decision,d.ended_at,d.end_reason
 FROM finding_items i
 LEFT JOIN jobs j ON j.job_id=(SELECT j2.job_id FROM desired_state ds CROSS JOIN jobs j2
 WHERE ds.resource_kind='device' AND ds.resource_id='sync' AND ds.scope_type='machine' AND ds.scope_id=i.machine_id
 AND j2.desired_id=ds.desired_id AND +j2.machine_id=i.machine_id
 ORDER BY j2.created_at DESC,j2.revision DESC,j2.job_id DESC LIMIT 1)
 AND (j.created_at>=i.first_seen_at OR j.terminal_at IS NULL OR j.terminal_at>=i.first_seen_at)
 LEFT JOIN finding_decisions d ON d.decision_id=(SELECT decision_id FROM finding_decisions
 WHERE machine_id=i.machine_id AND finding_key=i.finding_key AND decided_at>=i.first_seen_at AND ended_at IS NOT NULL
 ORDER BY decided_at DESC,decision_id DESC LIMIT 1)
 ` + findingActorJoin + ` WHERE i.resolved_at IS NULL AND i.item_id IN page`
}

// Only look up job and decision history for the returned page. A resolved
// item keeps the job and decision recorded at closure; the job's state is the
// job's own, so a sync that ends after closure shows how it ended.
func findingHistory(tx *sql.Tx, items []FindingItem) error {
	args := make([]any, len(items))
	byID := map[int64]*FindingItem{}
	for i := range items {
		args[i] = items[i].ItemID
		byID[items[i].ItemID] = &items[i]
	}
	rows, err := tx.Query(findingHistoryQuery(len(items)), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var job, status, created, finished, decision, reason, actor, actorName, decided, until, ended, endReason sql.NullString
		var decisionID, severity sql.NullInt64
		if err := rows.Scan(&id, &job, &status, &created, &finished, &decisionID, &decision, &reason, &actor, &actorName,
			&decided, &until, &severity, &ended, &endReason); err != nil {
			return err
		}
		item := byID[id]
		if job.Valid {
			item.SyncJob = &FindingSyncJob{JobID: job.String, State: status.String, CreatedAt: parseTimeNull(created), FinishedAt: parseTimePtr(finished)}
		}
		if decisionID.Valid && item.LastDecision == nil {
			item.LastDecision = &FindingDecision{
				DecisionID: decisionID.Int64, Decision: decision.String, Reason: reason.String, Actor: actor.String, ActorName: actorName.String,
				DecidedAt: parseTimeNull(decided), Until: parseTimeNull(until), SeverityAtDecision: int(severity.Int64),
				EndedAt: parseTimePtr(ended), EndReason: endReason.String,
			}
		}
	}
	return rows.Err()
}

// AttentionItems orders each section before fetching history for the visible rows.
func (s *Store) AttentionItems(now time.Time, machine string) ([]FindingItem, FindingCounts, error) {
	items, totals, _, err := s.listFindings(now, FindingFilter{Machine: machine}, func(rows []FindingItem) []FindingItem {
		var active, quiet, done []FindingItem
		for _, item := range rows {
			switch item.Status {
			case "needs-action":
				active = append(active, item)
			case "quiet":
				quiet = append(quiet, item)
			case "resolved":
				done = append(done, item)
			}
		}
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
	return items, totals.FindingCounts, err
}

const AttentionLimit = 200

// OpenFindingSummary reads only the open keys needed for the dashboard or one device.
func (s *Store) OpenFindingSummary(now time.Time, machine string) (int, map[string]FindingDecision, error) {
	n, _, decided, err := s.openFindingSummary(now, machine, nil)
	decisions := decided[machine]
	if decisions == nil {
		decisions = map[string]FindingDecision{}
	}
	return n, decisions, err
}

// FindingDecisionsByMachine holds, for each active device, the open finding
// keys whose acknowledgement or deferral is still in effect.
type FindingDecisionsByMachine map[string]map[string]FindingDecision

func (s *Store) openFindingSummary(now time.Time, machine string, confirming confirmingFindings) (int, map[string]int, FindingDecisionsByMachine, error) {
	query := `SELECT i.machine_id,i.finding_key,i.severity,d.decision,d.actor,COALESCE(a.username,d.actor),d.decided_at,d.until,d.severity_at_decision
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 ` + findingActorJoin + ` WHERE i.resolved_at IS NULL AND m.retired_at IS NULL`
	var args []any
	if machine != "" {
		query += " AND i.machine_id=?"
		args = append(args, machine)
	}
	rows, err := s.rdb.Query(query, args...)
	if err != nil {
		return 0, nil, nil, err
	}
	defer rows.Close()
	n := 0
	byMachine := map[string]int{}
	decided := FindingDecisionsByMachine{}
	for rows.Next() {
		var id, key string
		var severity int
		var action, actor, actorName, decidedAt, until sql.NullString
		var at sql.NullInt64
		if err := rows.Scan(&id, &key, &severity, &action, &actor, &actorName, &decidedAt, &until, &at); err != nil {
			return 0, nil, nil, err
		}
		delete(confirming, findingIdentity{id, key})
		deadline := parseTimeNull(until)
		if decisionEnd(now, deadline, severity, int(at.Int64), false) != "" {
			n++
			byMachine[id]++
			continue
		}
		if decided[id] == nil {
			decided[id] = map[string]FindingDecision{}
		}
		decided[id][key] = FindingDecision{Decision: action.String, Actor: actor.String, ActorName: actorName.String, DecidedAt: parseTimeNull(decidedAt), Until: deadline}
	}
	return n, byMachine, decided, rows.Err()
}

// Count live join requests that may wait for approval without running
// ListJoins' housekeeping. Attention narrows a non-zero count to the
// requests the join page counts.
func (s *Store) AttentionQueueCounts(now time.Time) (loops, joins int, emptyFleet bool, err error) {
	err = s.rdb.QueryRow(`SELECT (SELECT COUNT(*) FROM loop_episodes WHERE resolved_at IS NULL),
 (SELECT COUNT(*) FROM join_requests WHERE state IN ('pending','approval_expired') AND expires_at>?),
 NOT EXISTS (SELECT 1 FROM machine_registry m WHERE `+enrollmentDenominatorPredicate+`)`, fmtTime(now)).Scan(&loops, &joins, &emptyFleet)
	return
}
