package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"slices"
	"time"
)

const (
	UsageRateMinDataMinutes = 3
	usageStallLookback      = 8 * 24 * time.Hour
)

type UsageLights struct {
	Budget UsageBudgetLight `json:"budget"`
	Rate   UsageRateLight   `json:"rate"`
	Stall  UsageStallLight  `json:"stall"`
}

type UsageBudgetLight struct {
	State       string `json:"state"`
	TokensToday int64  `json:"tokens_today"`
	Threshold   *int64 `json:"threshold"`
}

type UsageRateLight struct {
	State       string `json:"state"`
	Tokens15m   int64  `json:"tokens_15m"`
	DataMinutes int    `json:"data_minutes"`
	Threshold   *int64 `json:"threshold"`
}

type UsageStallLight struct {
	State string   `json:"state"`
	Jobs  []string `json:"jobs"` // machine-scoped job references
}

// UsageJobRef identifies an OpenClaw job in usage reports and alerts.
func UsageJobRef(machineID, jobID string) string {
	sum := sha256.Sum256([]byte(machineID + "\x00" + jobID))
	return "job-" + hex.EncodeToString(sum[:4])
}

type usageReading struct {
	today, recent int64
	minutes       int
	jobs          map[string]*usageJob
}

type usageJob struct {
	runs   []usageRun // newest first
	lastOK time.Time
}

type usageRun struct {
	at     time.Time
	status string
	tokens int64
}

// Scan the union of today and the last hour. Keep individual timestamps until
// the sources are combined, since they can cover the same minute.
const usageTokenQuery = `WITH scope(machine,lo,hi) AS (VALUES (?,?,?))` + usageRankedRuns + `,
 samples(machine_id,at,tokens) AS (
   SELECT m.machine_id,w.window_start,w.input_uncached+w.cache_read+w.cache_write+w.output
   FROM scope s CROSS JOIN machine_registry m
   CROSS JOIN ai_usage_windows w INDEXED BY ix_ai_usage_windows_recent
   WHERE m.retired_at IS NULL AND (s.machine='' OR m.machine_id=s.machine)
   AND w.machine_id=m.machine_id AND w.window_start>=s.lo AND w.window_start<s.hi
   UNION ALL
   SELECT machine_id,measured_at,total_tokens FROM ranked WHERE position=1 AND total_tokens IS NOT NULL
 ), totals AS (
   SELECT machine_id,total(tokens) FILTER (WHERE at>=?) AS today,
   total(tokens) FILTER (WHERE at>=? AND at<?) AS recent,
   count(DISTINCT substr(at,1,16)) FILTER (WHERE at>=? AND at<?) AS minutes
   FROM samples GROUP BY machine_id
 )
 SELECT m.machine_id,ifnull(t.today,0),ifnull(t.recent,0),ifnull(t.minutes,0)
 FROM scope s CROSS JOIN machine_registry m LEFT JOIN totals t ON t.machine_id=m.machine_id
 WHERE m.retired_at IS NULL AND (s.machine='' OR m.machine_id=s.machine)`

// The latest success may be older than the retained runs.
const usageStallQuery = `WITH scope(machine,lo,hi) AS (VALUES (?,?,?))` + usageRankedRuns + `,
 jobs AS (
   SELECT *,row_number() OVER (PARTITION BY machine_id,job_id ORDER BY measured_at DESC) AS seq,
   max(measured_at) FILTER (WHERE run_status='ok') OVER (PARTITION BY machine_id,job_id) AS last_ok
   FROM ranked WHERE position=1 AND job_id<>''
 )
 SELECT machine_id,job_id,measured_at,ifnull(run_status,''),ifnull(total_tokens,0),ifnull(last_ok,'')
 FROM jobs WHERE seq<=? ORDER BY machine_id,job_id,seq`

func (s *Store) usageReadings(machine string, now time.Time, zone *time.Location, v UsageAlertValues) (map[string]usageReading, error) {
	_, today := usageDay(now, zone, 0)
	_, tomorrow := usageDay(now, zone, 1)
	start, end := fmtTime(today), fmtTime(tomorrow)
	hour := fmtTime(now.Add(-time.Hour))
	rows, err := s.rdb.Query(usageTokenQuery, machine, min(start, hour), end, start, fmtTime(now.Add(-15*time.Minute)), fmtTime(now), hour, fmtTime(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	readings := map[string]usageReading{}
	for rows.Next() {
		var id string
		var today, recent float64
		var minutes int
		if err := rows.Scan(&id, &today, &recent, &minutes); err != nil {
			return nil, err
		}
		// At sub-minute offsets the two partial minutes can span 61 labels.
		readings[id] = usageReading{usageValue(today), usageValue(recent), min(minutes, 60), map[string]*usageJob{}}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Stored timestamps have second precision. Include a run at now.
	runs, err := s.rdb.Query(usageStallQuery, machine, fmtTime(now.Add(-usageStallLookback)), fmtTime(now.Add(time.Second)), max(v.StallRuns, v.StallFailures))
	if err != nil {
		return nil, err
	}
	defer runs.Close()
	if err := groupUsageStallRuns(runs, readings, UsageJobRef); err != nil {
		return nil, err
	}
	return readings, nil
}

func groupUsageStallRuns(runs *sql.Rows, readings map[string]usageReading, jobRef func(string, string) string) error {
	var prevMachine, prevJob string
	var current *usageJob
	for runs.Next() {
		var id, jobID, at, lastOK string
		var run usageRun
		if err := runs.Scan(&id, &jobID, &at, &run.status, &run.tokens, &lastOK); err != nil {
			return err
		}
		// SQL orders each machine's runs by job ID. Only the first group
		// for a reference contributes runs or a last success.
		if id != prevMachine || jobID != prevJob {
			prevMachine, prevJob = id, jobID
			current = nil
			jobs := readings[id].jobs
			ref := jobRef(id, jobID)
			if jobs != nil && jobs[ref] == nil {
				current = &usageJob{lastOK: parseTime(lastOK)}
				jobs[ref] = current
			}
		}
		if current != nil {
			run.at = parseTime(at)
			current.runs = append(current.runs, run)
		}
	}
	return runs.Err()
}

func usageBudgetState(b *int64, today int64, open bool) string {
	switch {
	case b == nil:
		return "off"
	case open || today >= *b:
		return "over"
	default:
		return "within"
	}
}

func usageRateState(r *int64, recent int64, minutes int, open bool) string {
	switch {
	case r == nil:
		return "off"
	case open:
		return "high"
	case minutes < UsageRateMinDataMinutes:
		return "not_enough_data"
	case recent >= *r:
		return "high"
	default:
		return "below"
	}
}

func usageStalled(v UsageAlertValues, ref string, job *usageJob, now time.Time) bool {
	cutoff := now.Add(-time.Duration(v.StallHours) * time.Hour)
	if ref == "" || len(job.runs) < max(v.StallRuns, v.StallFailures) || !job.runs[0].at.After(cutoff) || job.lastOK.After(cutoff) {
		return false
	}
	for _, run := range job.runs[:v.StallRuns] {
		if run.tokens <= 0 {
			return false
		}
	}
	for _, run := range job.runs[:v.StallFailures] {
		if run.status != "error" {
			return false
		}
	}
	return true
}

func usageLights(v UsageAlertValues, r usageReading, open []usageEpisode, day string, now time.Time) UsageLights {
	var budget, rate bool
	jobs := []string{}
	for _, e := range open {
		switch e.light {
		case "budget":
			budget = budget || e.subject == day
		case "rate":
			rate = true
		case "stall":
			jobs = append(jobs, e.subject)
		}
	}
	for ref, job := range r.jobs {
		if usageStalled(v, ref, job, now) {
			jobs = append(jobs, ref)
		}
	}
	stall := "none"
	if len(jobs) > 0 {
		stall = "suspected"
		slices.Sort(jobs)
		jobs = slices.Compact(jobs)
	}
	return UsageLights{
		Budget: UsageBudgetLight{usageBudgetState(v.DailyBudgetTokens, r.today, budget), r.today, v.DailyBudgetTokens},
		Rate:   UsageRateLight{usageRateState(v.Rate15mTokens, r.recent, r.minutes, rate), r.recent, r.minutes, v.Rate15mTokens},
		Stall:  UsageStallLight{stall, jobs},
	}
}
