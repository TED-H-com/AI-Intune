package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// 這個 Hub 對一台機器留下了什麼。
//
// ⚠ 下面這張表就是揭露面本身。一張存著 machine_id 的表如果不在這裡，產品就會對
// 操作員少講一件它其實留著的東西 —— 而那正好是揭露面存在要防的那一件事。所以
// 這張表不是文件，是被驗證的宣告：`TestEveryMachineScopedTableIsDisclosed` 直接
// 問 SQLite 要所有帶 machine_id 的表，少一張或多一張都會紅。
//
// ⚠ timeCol 一律是 **Hub 自己的鐘**。理由跟 retention.go 的 cutCol 一樣：一台時鐘
// 歪掉的機器，用它自己的鐘去排「最舊 / 最新」，會在畫面上得到一段從來沒有發生過的
// 歷史。沒有 Hub 時刻的表就留空，畫面說它沒有自己的時間，不挑一個代替。

// MachineDataTable 是一張存著某台機器資料的表。
type MachineDataTable struct {
	// Table 是 SQLite 裡的表名。
	Table string
	// TimeCol 是 Hub 寫下這一列的時刻；空字串表示這張表沒有自己的時間。
	TimeCol  string
	errorsDB bool
}

// machineDataTables 依「先名冊、再機器自己送的、再 Hub 推出來的、最後人留下的」排。
var machineDataTables = []MachineDataTable{
	{Table: "machine_offline_alerts", TimeCol: "unreachable_since"},
	{Table: "fleet_host_profile", TimeCol: ""},
	{Table: "signin_sessions", TimeCol: "created_at"},
	{Table: "signin_notification_state", TimeCol: ""},
	{Table: "host_readiness_config", TimeCol: ""},
	{Table: "disk_setup_jobs", TimeCol: "created_at"},
	{Table: "channel_bots", TimeCol: ""},
	{Table: "channel_bindings", TimeCol: ""},
	{Table: "machine_registry", TimeCol: "created_at"},
	{Table: "machine_registry_lifecycle_events", TimeCol: "occurred_at"},
	{Table: "machine_credentials", TimeCol: "updated_at"},
	{Table: "agent_sessions", TimeCol: "opened_at"},
	{Table: "machine_identity_hints", TimeCol: "last_seen_at"},
	{Table: "machine_identity_decisions", TimeCol: "decided_at"},
	{Table: "machine_identity_reappearances", TimeCol: "seen_at"},
	{Table: "machine_checkins", TimeCol: "received_at"},
	{Table: "loop_streams", TimeCol: "last_seen_at"},
	{Table: "loop_samples", TimeCol: "received_at"},
	{Table: "loop_episodes", TimeCol: "last_seen_at"},
	// capability 沒有自己的 Hub 時刻；它跟 exact check-in 同生同滅，保留期由 FK cascade 繼承。
	{Table: "machine_job_capabilities", TimeCol: ""},
	// 每台一列：Hub 回覆最近一次報到的設定摘要，每次報到換掉；received_at 是 Hub 收到那次報到的時刻。
	{Table: "machine_checkin_answer", TimeCol: "received_at"},
	{Table: "observed_state", TimeCol: "received_at"},
	{Table: "observed_latest", TimeCol: "received_at"},
	{Table: "ticket_occupancy_observation", TimeCol: "received_at"},
	{Table: "credential_on_machine", TimeCol: "updated_at"},
	{Table: "verification_results", TimeCol: "received_at"},
	{Table: "error_records", TimeCol: "received_at", errorsDB: true},
	{Table: "error_ingest_limits", TimeCol: "hour", errorsDB: true},
	{Table: "machine_state_history", TimeCol: "entered_at"},
	{Table: "machine_state_transition_events", TimeCol: "entered_at"},
	{Table: "workload_observation_witness", TimeCol: "received_at"},
	{Table: "workload_observation_evidence", TimeCol: "received_at"},
	{Table: "finding_pending", TimeCol: "since"},
	{Table: "finding_items", TimeCol: "first_seen_at"},
	{Table: "finding_decisions", TimeCol: "decided_at"},
	{Table: "canary_silent_failures", TimeCol: "last_seen_at"},
	{Table: "jobs", TimeCol: "created_at"},
	{Table: "disk_reports", TimeCol: "created_at"},
	{Table: "disk_deep_trigger_slots", TimeCol: "slot"},
	{Table: "disk_ownership", TimeCol: "changed_at"},
	{Table: "disk_timer_observations", TimeCol: "received_at"},
	{Table: "disk_timer_ingestion", TimeCol: "received_at"},
	{Table: "disk_alert_delivery_reservations", TimeCol: "reserved_at"},
	{Table: "disk_alerts", TimeCol: "opened_at"},
	{Table: "disk_growth_samples", TimeCol: "received_at"},
	{Table: "disk_growth_evidence", TimeCol: "updated_at"},
	{Table: "disk_canary_days", TimeCol: "day"},
	{Table: "usage_accounts", TimeCol: ""},
	{Table: "usage_files", TimeCol: ""},
	{Table: "usage_upload_receipts", TimeCol: "received_at"},
	{Table: "usage_daily", TimeCol: ""},
	{Table: "usage_window", TimeCol: ""},
	{Table: "usage_sessions", TimeCol: "updated_at"},
	{Table: "usage_jobs", TimeCol: ""},
	{Table: "usage_recommendations", TimeCol: "created_at"},
	{Table: "usage_recommendation_cycles", TimeCol: ""},
	{Table: "ops_approvals", TimeCol: "created_at"},
	{Table: "ops_manifests", TimeCol: "created_at"},
	{Table: "disk_quarantine", TimeCol: "received_at"},
	{Table: "disk_action_receipts", TimeCol: "received_at"},
	{Table: "disk_action_items", TimeCol: "received_at"},
	{Table: "disk_expiry_jobs", TimeCol: "created_at"},

	{Table: "maintenance_summaries", TimeCol: "received_at"},
	{Table: "maintenance_rollout_targets", TimeCol: ""},
	{Table: "maintenance_assignments", TimeCol: "assigned_at"},
	{Table: "maintenance_alert_state", TimeCol: "updated_at"},
	{Table: "deployment_targets", TimeCol: ""},
	{Table: "machine_profile_assignments", TimeCol: "assigned_at"},
	{Table: "ticket_static_assignment", TimeCol: "assigned_at"},
	{Table: "credential_ledger_event", TimeCol: "received_at"},
	{Table: "audit_log", TimeCol: "at"},
}

// MachineDataTables 是宣告過的那張表，複製一份出去。
func MachineDataTables() []MachineDataTable {
	return append([]MachineDataTable(nil), machineDataTables...)
}

// MachineDataHolding 是一張表對一台機器實際存著的量。
type MachineDataHolding struct {
	Table string `json:"table"`
	// Rows 是這台機器在這張表裡的列數。
	Rows int64 `json:"rows"`
	// Dated 是其中帶著可用 Hub 時刻的列數。
	//
	// ⚠ Rows 減 Dated 不是零的時候，那些列真的存在、也真的留著，只是沒有人知道
	// 它們是什麼時候收到的。生產庫裡就有這種列（早期的 verification_results），
	// 把它們算進最舊那一格會憑空造出一段歷史，不算進列數又會少講留著的東西。
	Dated  int64      `json:"dated_rows"`
	Oldest *time.Time `json:"oldest,omitempty"`
	Newest *time.Time `json:"newest,omitempty"`
}

// MachineDataHoldings 量這個 Hub 現在替這台機器留著多少列。
//
// Each table is counted on its own database's read-only connection.
func (s *Store) MachineDataHoldings(machineID string) ([]MachineDataHolding, error) {
	if machineID == "" {
		return nil, fmt.Errorf("store: machine data holdings requires machine id")
	}
	var exists bool
	if err := s.rdb.QueryRow(
		`SELECT EXISTS(SELECT 1 FROM machine_registry WHERE machine_id = ?)`,
		machineID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	holdings := make([]MachineDataHolding, 0, len(machineDataTables))
	for _, table := range machineDataTables {
		holding, err := s.machineDataHolding(table, machineID)
		if err != nil {
			return nil, fmt.Errorf("store: read %s holdings: %w", table.Table, err)
		}
		holdings = append(holdings, holding)
	}
	return holdings, nil
}

func (s *Store) machineDataHolding(table MachineDataTable, machineID string) (MachineDataHolding, error) {
	holding := MachineDataHolding{Table: table.Table}
	if table.Table == "fleet_host_profile" {
		// Shared desired settings apply to every Linux machine, not a per-host copy.
		var osName string
		err := s.rdb.QueryRow(`SELECT COALESCE(os,'') FROM machine_registry WHERE machine_id=?`, machineID).Scan(&osName)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !linuxOS(osName)) {
			return holding, nil
		}
		if err != nil {
			return holding, err
		}
		err = s.rdb.QueryRow(`SELECT count(*) FROM fleet_host_profile WHERE singleton=1`).Scan(&holding.Rows)
		return holding, err
	}

	if table.Table == "usage_recommendation_cycles" {
		err := s.rdb.QueryRow(`SELECT count(*) FROM usage_recommendation_cycles c JOIN usage_recommendations r ON r.id=c.recommendation_id WHERE r.machine_id=?`, machineID).Scan(&holding.Rows)
		return holding, err
	}
	// Usage timestamps may have variable fractional precision; aggregate instants
	// after parsing rather than taking lexical TEXT minima and maxima.
	if table.Table == "usage_recommendations" || table.Table == "usage_sessions" {
		rows, err := s.rdb.Query(fmt.Sprintf(`SELECT %s FROM %s WHERE machine_id=?`, table.TimeCol, table.Table), machineID)
		if err != nil {
			return holding, err
		}
		defer rows.Close()
		for rows.Next() {
			var raw sql.NullString
			if err := rows.Scan(&raw); err != nil {
				return holding, err
			}
			holding.Rows++
			if !raw.Valid || raw.String == "" {
				continue
			}
			stamp, err := time.Parse(time.RFC3339Nano, raw.String)
			if err != nil {
				return holding, err
			}
			holding.Dated++
			if holding.Oldest == nil || stamp.Before(*holding.Oldest) {
				t := stamp
				holding.Oldest = &t
			}
			if holding.Newest == nil || stamp.After(*holding.Newest) {
				t := stamp
				holding.Newest = &t
			}
		}
		return holding, rows.Err()
	}
	db := s.rdb
	if table.errorsDB {
		db = s.errorsReader
	}
	if table.TimeCol == "" {
		err := db.QueryRow(
			fmt.Sprintf(`SELECT count(*) FROM %s WHERE machine_id = ?`, table.Table),
			machineID).Scan(&holding.Rows)
		return holding, err
	}
	// NULLIF 把空字串當成「沒記」，不是當成一個比任何時刻都早的時刻。少了它，
	// min() 會回一個空字串，畫面上那格就變成一個看起來很久以前的空白。
	var oldest, newest sql.NullString
	err := db.QueryRow(fmt.Sprintf(`
SELECT count(*),
       coalesce(sum(CASE WHEN %[1]s IS NOT NULL AND %[1]s <> '' THEN 1 ELSE 0 END), 0),
       min(NULLIF(%[1]s, '')),
       max(NULLIF(%[1]s, ''))
  FROM %[2]s WHERE machine_id = ?`, table.TimeCol, table.Table),
		machineID).Scan(&holding.Rows, &holding.Dated, &oldest, &newest)
	if err != nil {
		return MachineDataHolding{}, err
	}
	holding.Oldest = parseTimePtr(oldest)
	holding.Newest = parseTimePtr(newest)
	return holding, nil
}

// Shared approval storage is disclosed by operation, without double counting.
func (s *Store) MachineApprovalDataHolding(machine string, usage bool) (MachineDataHolding, error) {
	h := MachineDataHolding{Table: "ops_approvals"}
	op := "<>"
	if usage {
		op = "="
	}
	var oldest, newest sql.NullString
	err := s.rdb.QueryRow(`SELECT count(*),count(NULLIF(created_at,'')),min(NULLIF(created_at,'')),max(NULLIF(created_at,'')) FROM ops_approvals WHERE machine_id=? AND operation `+op+` 'usage-recommendation-v1'`, machine).Scan(&h.Rows, &h.Dated, &oldest, &newest)
	h.Oldest = parseTimePtr(oldest)
	h.Newest = parseTimePtr(newest)
	return h, err
}
