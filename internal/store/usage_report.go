package store

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

const (
	UsageReportSchemaVersion = 2
	UsageTotalMax            = 1_000_000_000_000_000
	UsageReportMaxDays       = 30

	UsageStateData         = "data"
	UsageStateNoData       = "no_data"
	UsageStateOff          = "off"
	UsageStateNotInstalled = "not_installed"
	UsageStateNotReported  = "not_reported"
)

var ErrInvalidUsageReport = errors.New("store: invalid AI usage report request")

type UsageReport struct {
	SettingsRevision int64          `json:"settings_revision"`
	FirstDay         string         `json:"first_day"`
	LastDay          string         `json:"last_day"`
	SchemaVersion    int            `json:"schema_version"`
	EvaluatedAt      time.Time      `json:"evaluated_at"`
	Zone             string         `json:"zone"`
	Days             int            `json:"days"`
	From             time.Time      `json:"from"`
	To               time.Time      `json:"to"`
	Machines         []UsageMachine `json:"machines"`
	Totals           UsageTotals    `json:"totals"`
}

type UsageMachine struct {
	Lights      UsageLights    `json:"lights"`
	MachineID   string         `json:"machine_id"`
	DisplayName string         `json:"display_name"`
	Receiver    *UsageReceiver `json:"receiver"`
	Claude      UsageClaude    `json:"claude"`
	OpenClaw    UsageOpenClaw  `json:"openclaw"`
	TotalTokens *int64         `json:"total_tokens"`
	Partial     bool           `json:"partial"`
	ByDay       []UsageDay     `json:"by_day,omitempty"`
}

type UsageReceiver struct {
	State      string    `json:"state"`
	ReportedAt time.Time `json:"reported_at"`
}

type UsageClaude struct {
	State  string             `json:"state"`
	Counts *UsageClaudeCounts `json:"counts"`
}

type UsageClaudeCounts struct {
	InputUncached int64     `json:"input_uncached"`
	CacheRead     int64     `json:"cache_read"`
	CacheWrite    int64     `json:"cache_write"`
	Output        int64     `json:"output"`
	Total         int64     `json:"total"`
	Sessions      int64     `json:"sessions"`
	LastWindow    time.Time `json:"last_window"`
}

type UsageOpenClaw struct {
	State  string               `json:"state"`
	Counts *UsageOpenClawCounts `json:"counts"`
}

type UsageOpenClawCounts struct {
	Runs          int64      `json:"runs"`
	OK            int64      `json:"ok"`
	Failed        int64      `json:"failed"`
	Tokens        int64      `json:"tokens"`
	UnknownTokens int64      `json:"unknown_tokens"`
	LastOK        *time.Time `json:"last_ok"`
}

type UsageDay struct {
	Day         string               `json:"day"`
	Claude      *UsageClaudeCounts   `json:"claude"`
	OpenClaw    *UsageOpenClawCounts `json:"openclaw"`
	TotalTokens *int64               `json:"total_tokens"`
}

type UsageTotals struct {
	Claude      UsageClaude   `json:"claude"`
	OpenClaw    UsageOpenClaw `json:"openclaw"`
	TotalTokens *int64        `json:"total_tokens"`
	Partial     bool          `json:"partial"`
}

// Keep calendar labels independent of local midnight. A zone transition can
// skip midnight or repeat it. The boundary is the first instant of the day.
func usageDay(now time.Time, zone *time.Location, offset int) (string, time.Time) {
	y, m, d := now.In(zone).Date()
	date := time.Date(y, m, d+offset, 0, 0, 0, 0, time.UTC)
	label := date.Format(time.DateOnly)
	y, m, d = date.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, zone)
	switch {
	case start.Format(time.DateOnly) < label:
		// time.Date chose the side of the gap before the clock change.
		_, start = start.ZoneBounds()
	case start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0:
		start, _ = start.ZoneBounds()
	case start.Add(-time.Second).Format(time.DateOnly) == label:
		// The clock jumped back to midnight. Use its earlier occurrence.
		_, earlier := start.Add(-time.Second).Zone()
		start = date.Add(-time.Duration(earlier) * time.Second)
	}
	return label, start.UTC()
}

func (s *Store) UsageReport(machine string, days int, now time.Time, zone *time.Location) (UsageReport, error) {
	settings, err := s.UsageAlertSettings()
	if err != nil {
		return UsageReport{}, err
	}
	return s.UsageReportWithSettings(machine, days, now, zone, settings)
}

// UsageReportWithSettings binds the calendar and lights to one settings revision.
func (s *Store) UsageReportWithSettings(machine string, days int, now time.Time, zone *time.Location, settings UsageAlertSettings) (UsageReport, error) {
	if days < 1 || days > UsageReportMaxDays || zone == nil {
		return UsageReport{}, ErrInvalidUsageReport
	}
	first, from := usageDay(now, zone, 1-days)
	_, to := usageDay(now, zone, 1)
	report := UsageReport{
		SchemaVersion: UsageReportSchemaVersion, EvaluatedAt: now.UTC().Truncate(time.Second),
		Zone: zone.String(), Days: days, From: from, To: to,
		Machines: []UsageMachine{}, SettingsRevision: settings.Revision,
		FirstDay: first, LastDay: now.In(zone).Format(time.DateOnly),
	}
	if err := s.usageRoster(machine, &report); err != nil {
		return UsageReport{}, err
	}
	byID := make(map[string]*UsageMachine, len(report.Machines))
	for i := range report.Machines {
		m := &report.Machines[i]
		byID[m.MachineID] = m
	}
	if err := s.usageReceivers(machine, byID); err != nil {
		return UsageReport{}, err
	}
	tools, err := s.fleetTools(machine)
	if err != nil {
		return UsageReport{}, err
	}
	for _, tool := range tools {
		if m := byID[tool.MachineID]; m != nil && tool.Name == "openclaw" {
			m.OpenClaw.State = UsageStateNotInstalled
			if tool.Present {
				m.OpenClaw.State = UsageStateNoData
			}
		}
	}

	args := []any{machine, fmtTime(report.From), fmtTime(report.To)}
	dayRows := 0
	if machine != "" {
		dayRows = days
		m := byID[machine]
		end := report.To
		for i := range days {
			label, start := usageDay(now, zone, -i)
			m.ByDay = append(m.ByDay, UsageDay{Day: label})
			args = append(args, i, fmtTime(start), fmtTime(end))
			end = start
		}
	}
	if err := s.usageClaudeCounts(byID, dayRows, args); err != nil {
		return UsageReport{}, err
	}
	if err := s.usageOpenClawCounts(byID, dayRows, args); err != nil {
		return UsageReport{}, err
	}
	readings, err := s.usageReadings(machine, now, zone, settings.UsageAlertValues)
	if err != nil {
		return UsageReport{}, err
	}
	open, err := openUsageEpisodes(s.rdb, machine)
	if err != nil {
		return UsageReport{}, err
	}
	for id, m := range byID {
		m.Lights = usageLights(settings.UsageAlertValues, readings[id], open[id], report.LastDay, now)
	}
	report.summarize()
	return report, nil
}

func (s *Store) usageRoster(machine string, report *UsageReport) error {
	rows, err := s.rdb.Query(aiMachineQuery+`m.retired_at IS NULL AND (?='' OR m.machine_id=?) ORDER BY m.machine_id`, machine, machine)
	if err != nil {
		return err
	}
	defer rows.Close()
	type roleKey struct {
		role     string
		revision int64
	}
	var roles []roleKey
	for rows.Next() {
		var m aiMachine
		if err := m.scan(rows); err != nil {
			return err
		}
		e := m.effectiveRole()
		roles = append(roles, roleKey{e.Role, e.Revision})
		report.Machines = append(report.Machines, UsageMachine{
			MachineID: m.id, DisplayName: m.name,
			Claude: UsageClaude{State: UsageStateOff}, OpenClaw: UsageOpenClaw{State: UsageStateNotReported},
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if machine != "" && len(roles) == 0 {
		return operatorError(OperatorCodeMachineNotFound, "Machine not found.")
	}
	// Finish the roster read before borrowing another read connection.
	metrics := make(map[roleKey]bool)
	for i, key := range roles {
		if key.role == "" {
			continue
		}
		if _, read := metrics[key]; !read {
			var body []byte
			if err := s.rdb.QueryRow(`SELECT body FROM ai_roles WHERE role=? AND revision=?`, key.role, key.revision).Scan(&body); err != nil {
				return err
			}
			role, err := aipolicy.ParseCanonical(body)
			metrics[key] = err == nil && role.Requirements.Usage.ClaudeCodeMetrics
		}
		if metrics[key] {
			report.Machines[i].Claude.State = UsageStateNoData
		}
	}
	return nil
}

func (s *Store) usageReceivers(machine string, byID map[string]*UsageMachine) error {
	rows, err := s.rdb.Query(`SELECT machine_id, usage_receiver, ifnull(usage_receiver_at,'')
 FROM ai_policy_machine_state WHERE usage_receiver<>'' AND (?='' OR machine_id=?)`, machine, machine)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, state, at string
		if err := rows.Scan(&id, &state, &at); err != nil {
			return err
		}
		if m := byID[id]; m != nil {
			m.Receiver = &UsageReceiver{State: state, ReportedAt: parseTime(at).Truncate(time.Second)}
		}
	}
	return rows.Err()
}

// Day -1 is the whole period. Counting it independently keeps sessions
// spanning midnight distinct across the period. Fleet reads need only -1.
const usageRanges = `WITH scope(machine,lo,hi) AS (VALUES (?,?,?)),
 days(day,start,end) AS (VALUES %s),
 ranges(day,start,end) AS (
   SELECT -1,lo,hi FROM scope UNION ALL SELECT * FROM days WHERE day IS NOT NULL
 )
`

const usageClaudeQuery = usageRanges + `SELECT m.machine_id,d.day,
 total(w.input_uncached),total(w.cache_read),total(w.cache_write),total(w.output),
 count(DISTINCT nullif(w.session_ref,'')),max(w.window_start)
 FROM scope s CROSS JOIN machine_registry m CROSS JOIN ranges d
 CROSS JOIN ai_usage_windows w INDEXED BY ix_ai_usage_windows_recent
 WHERE m.retired_at IS NULL AND (s.machine='' OR m.machine_id=s.machine)
 AND w.machine_id=m.machine_id AND w.window_start>=d.start AND w.window_start<d.end
 GROUP BY m.machine_id,d.day`

// Both reports and alerts select one observation for each job at a given instant.
const usageRankedRuns = `, ranked AS (
 SELECT m.machine_id,ifnull(o.job_id,'') AS job_id,o.measured_at,o.run_status,o.total_tokens,
 row_number() OVER (PARTITION BY m.machine_id,ifnull(o.job_id,''),o.measured_at
 ORDER BY o.total_tokens IS NULL, (o.source='cron_run_logs') DESC, o.observation_id) AS position
 FROM scope s CROSS JOIN machine_registry m
 CROSS JOIN ticket_occupancy_observation o INDEXED BY ix_occupancy_machine
 WHERE m.retired_at IS NULL AND (s.machine='' OR m.machine_id=s.machine)
 AND o.machine_id=m.machine_id AND o.measured_at>=s.lo AND o.measured_at<s.hi
 )`

const usageOpenClawQuery = usageRanges + usageRankedRuns + `
 SELECT r.machine_id,d.day,count(*),count(*) FILTER (WHERE run_status='ok'),
 count(*) FILTER (WHERE run_status='error'),total(total_tokens),
 count(*) FILTER (WHERE total_tokens IS NULL),ifnull(max(measured_at) FILTER (WHERE run_status='ok'),'')
 FROM ranked r JOIN ranges d ON r.measured_at>=d.start AND r.measured_at<d.end
 WHERE r.position=1 GROUP BY r.machine_id,d.day`

func usageQuery(query string, days int) string {
	values := "(NULL,NULL,NULL)"
	if days > 0 {
		values = strings.TrimSuffix(strings.Repeat("(?,?,?),", days), ",")
	}
	return fmt.Sprintf(query, values)
}

func (s *Store) usageClaudeCounts(byID map[string]*UsageMachine, dayRows int, args []any) error {
	rows, err := s.rdb.Query(usageQuery(usageClaudeQuery, dayRows), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, last string
		var day int
		var input, read, write, output, sessions float64
		if err := rows.Scan(&id, &day, &input, &read, &write, &output, &sessions, &last); err != nil {
			return err
		}
		m := byID[id]
		if m == nil {
			continue // Added after the roster read.
		}
		c := &UsageClaudeCounts{
			InputUncached: usageValue(input), CacheRead: usageValue(read), CacheWrite: usageValue(write),
			Output: usageValue(output), Sessions: usageValue(sessions), LastWindow: parseTime(last).Truncate(time.Second),
		}
		c.Total = usageSum(c.InputUncached, c.CacheRead, c.CacheWrite, c.Output)
		if day < 0 {
			m.Claude = UsageClaude{State: UsageStateData, Counts: c}
		} else {
			m.ByDay[day].Claude = c
		}
	}
	return rows.Err()
}

func (s *Store) usageOpenClawCounts(byID map[string]*UsageMachine, dayRows int, args []any) error {
	rows, err := s.rdb.Query(usageQuery(usageOpenClawQuery, dayRows), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, lastOK string
		var day int
		var runs, ok, failed, tokens, unknown float64
		if err := rows.Scan(&id, &day, &runs, &ok, &failed, &tokens, &unknown, &lastOK); err != nil {
			return err
		}
		m := byID[id]
		if m == nil {
			continue
		}
		c := &UsageOpenClawCounts{
			Runs: usageValue(runs), OK: usageValue(ok), Failed: usageValue(failed),
			Tokens: usageValue(tokens), UnknownTokens: usageValue(unknown), LastOK: nilIfZero(parseTime(lastOK).Truncate(time.Second)),
		}
		if day < 0 {
			m.OpenClaw = UsageOpenClaw{State: UsageStateData, Counts: c}
		} else {
			m.ByDay[day].OpenClaw = c
		}
	}
	return rows.Err()
}

func usageValue(value float64) int64 {
	if value >= UsageTotalMax || math.IsNaN(value) {
		return UsageTotalMax
	}
	return int64(value)
}

func usageSum(values ...int64) int64 {
	var sum int64
	for _, v := range values {
		if v >= UsageTotalMax-sum {
			return UsageTotalMax
		}
		sum += v
	}
	return sum
}

func usageTokens(c *UsageClaudeCounts, o *UsageOpenClawCounts) *int64 {
	if c == nil && o == nil {
		return nil
	}
	var n int64
	if c != nil {
		n = c.Total
	}
	if o != nil {
		n = usageSum(n, o.Tokens)
	}
	return &n
}

func (r *UsageReport) summarize() {
	t := &r.Totals
	t.Claude.State, t.OpenClaw.State = UsageStateOff, UsageStateNotReported
	for i := range r.Machines {
		m := &r.Machines[i]
		c, o := m.Claude.Counts, m.OpenClaw.Counts
		m.TotalTokens = usageTokens(c, o)
		m.Partial = m.Claude.State == UsageStateNoData || m.OpenClaw.State == UsageStateNoData || (o != nil && o.UnknownTokens > 0)
		for j := range m.ByDay {
			d := &m.ByDay[j]
			d.TotalTokens = usageTokens(d.Claude, d.OpenClaw)
		}
		t.Partial = t.Partial || m.Partial
		if c != nil {
			if t.Claude.Counts == nil {
				t.Claude = UsageClaude{State: UsageStateData, Counts: &UsageClaudeCounts{}}
			}
			sum := t.Claude.Counts
			sum.InputUncached = usageSum(sum.InputUncached, c.InputUncached)
			sum.CacheRead = usageSum(sum.CacheRead, c.CacheRead)
			sum.CacheWrite = usageSum(sum.CacheWrite, c.CacheWrite)
			sum.Output = usageSum(sum.Output, c.Output)
			sum.Total = usageSum(sum.Total, c.Total)
			sum.Sessions = usageSum(sum.Sessions, c.Sessions)
			if c.LastWindow.After(sum.LastWindow) {
				sum.LastWindow = c.LastWindow
			}
		} else if t.Claude.Counts == nil && m.Claude.State == UsageStateNoData {
			t.Claude.State = UsageStateNoData
		}
		if o != nil {
			if t.OpenClaw.Counts == nil {
				t.OpenClaw = UsageOpenClaw{State: UsageStateData, Counts: &UsageOpenClawCounts{}}
			}
			sum := t.OpenClaw.Counts
			sum.Runs = usageSum(sum.Runs, o.Runs)
			sum.OK = usageSum(sum.OK, o.OK)
			sum.Failed = usageSum(sum.Failed, o.Failed)
			sum.Tokens = usageSum(sum.Tokens, o.Tokens)
			sum.UnknownTokens = usageSum(sum.UnknownTokens, o.UnknownTokens)
			if o.LastOK != nil && (sum.LastOK == nil || o.LastOK.After(*sum.LastOK)) {
				sum.LastOK = o.LastOK
			}
		} else if t.OpenClaw.Counts == nil && (m.OpenClaw.State == UsageStateNoData ||
			(m.OpenClaw.State == UsageStateNotInstalled && t.OpenClaw.State == UsageStateNotReported)) {
			t.OpenClaw.State = m.OpenClaw.State
		}
	}
	t.TotalTokens = usageTokens(t.Claude.Counts, t.OpenClaw.Counts)
}
