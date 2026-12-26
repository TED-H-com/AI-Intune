package store

import "encoding/json"

// FindingDecisionStates reads the reviewed item IDs in order, even after they
// leave the visible queue. An active decision may cover a later occurrence of
// the same finding, so never attach it to a resolved item.
func (s *Store) FindingDecisionStates(ids []int64) ([]FindingItem, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	rows, err := s.rdb.Query(`SELECT requested.value,COALESCE(i.machine_id,''),COALESCE(m.display_name,''),
 COALESCE(i.code,''),COALESCE(i.subject,''),COALESCE(i.severity,0),m.retired_at IS NOT NULL,
 i.resolved_at IS NOT NULL,COALESCE(i.resolution,''),
 COALESCE(d.decision_id,0),COALESCE(d.decision,''),COALESCE(d.actor,''),COALESCE(a.username,d.actor,''),
 COALESCE(d.decided_at,''),COALESCE(d.until,''),COALESCE(d.severity_at_decision,0)
 FROM json_each(?) requested LEFT JOIN finding_items i ON i.item_id=requested.value
 LEFT JOIN machine_registry m ON m.machine_id=i.machine_id
 LEFT JOIN finding_decisions d ON i.resolved_at IS NULL AND d.machine_id=i.machine_id AND d.finding_key=i.finding_key AND d.ended_at IS NULL
 `+findingActorJoin+` ORDER BY requested.key`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]FindingItem, 0, len(ids))
	for rows.Next() {
		var item FindingItem
		var d FindingDecision
		var retired, resolved bool
		var decided, until string
		if err := rows.Scan(&item.ItemID, &item.MachineID, &item.DisplayName, &item.Code, &item.Subject, &item.Severity,
			&retired, &resolved, &item.Resolution, &d.DecisionID, &d.Decision, &d.Actor, &d.ActorName, &decided, &until, &d.SeverityAtDecision); err != nil {
			return nil, err
		}
		switch {
		case item.MachineID == "":
			item.Status = "unavailable"
		case retired || item.Resolution == "retired":
			item.Status, item.Resolution = "resolved", "retired"
		case resolved:
			item.Status = "resolved"
		case d.DecisionID != 0 && decisionEnd(now, parseTime(until), item.Severity, d.SeverityAtDecision, false) == "":
			d.DecidedAt, d.Until = parseTime(decided), parseTime(until)
			item.Status, item.Decision = "quiet", &d
		default:
			item.Status = "needs-action"
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
