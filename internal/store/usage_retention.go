package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

// UsageRetentionPolicy returns the day counts used for pruning. With multiple
// current policies each period takes its longest value independently.
func (s *Store) UsageRetentionPolicy() (UsagePolicy, error) {
	return usageRetentionPolicy(s.rdb)
}

type usagePolicyReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func usagePruneJobs(tx usagePolicyReader) ([]pruneJob, error) {
	p, err := usageRetentionPolicy(tx)
	if err != nil {
		return nil, err
	}
	return usageJobsForPolicy(p), nil
}

func usageRetentionPolicy(tx usagePolicyReader) (UsagePolicy, error) {
	p := DefaultUsagePolicy()
	rows, err := tx.Query(`SELECT body FROM ops_policies WHERE kind='usage' AND superseded_at IS NULL`)
	if err != nil {
		return UsagePolicy{}, err
	}
	defer rows.Close()
	first := true
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return UsagePolicy{}, err
		}
		var next UsagePolicy
		if err = json.Unmarshal([]byte(raw), &next); err != nil {
			return UsagePolicy{}, err
		}
		if err = next.validate(); err != nil {
			return UsagePolicy{}, err
		}
		if first {
			p = next
			first = false
		} else {
			p.DailyRetentionDays = max(p.DailyRetentionDays, next.DailyRetentionDays)
			p.WindowRetentionDays = max(p.WindowRetentionDays, next.WindowRetentionDays)
			p.SessionRetentionDays = max(p.SessionRetentionDays, next.SessionRetentionDays)
		}
	}
	return p, rows.Err()
}

func usageJobsForPolicy(p UsagePolicy) []pruneJob {
	var out []pruneJob
	for _, spec := range []struct {
		table, col string
		days       int
	}{
		{"usage_daily", "day", p.DailyRetentionDays}, {"usage_window", "hour", p.WindowRetentionDays},
		{"usage_sessions", "updated_at", p.SessionRetentionDays}, {"usage_jobs", "day", p.SessionRetentionDays},
		{"usage_accounts", "last_seen", p.DailyRetentionDays}, {"usage_upload_receipts", "received_at", p.DailyRetentionDays},
		{"usage_recommendations", "created_at", p.SessionRetentionDays},
	} {
		out = append(out, pruneJob{table: spec.table, cutCol: spec.col, protectExpr: "1", class: RetentionClass("usage"), usageHorizon: time.Duration(spec.days) * 24 * time.Hour})
	}
	out = append(out, pruneJob{table: "ops_approvals", cutCol: "created_at", protectExpr: "operation='usage-recommendation-v1'", class: RetentionClass("usage"), usageHorizon: time.Duration(p.SessionRetentionDays) * 24 * time.Hour})
	return out
}

func allPruneJobs(tx usagePolicyReader) ([]pruneJob, error) {
	usage, err := usagePruneJobs(tx)
	return append(append([]pruneJob(nil), pruneJobs...), usage...), err
}

func (j pruneJob) horizon(p RetentionPolicy) time.Duration {
	if j.usageHorizon != 0 {
		return j.usageHorizon
	}
	return j.class.horizon(p)
}
