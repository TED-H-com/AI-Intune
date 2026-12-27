package operator

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// 這個 Hub 對每一台機器留了什麼。
//
// 這一頁存在的理由很窄：保留期那一頁講得出「observed_state 留 30 天」，但沒有
// 任何一頁講得出 observed_state 裡面是什麼、那些字是誰寫的、退役之後還剩下什麼。
// 一個管理平面如果答不出「你手上有我的什麼」，它就不能宣稱自己是可被稽核的。
//
// TestEveryMachineScopedTableIsDisclosed checks the fleet and error schemas.
// Single cutoffs come from store.RetentionClassOf. Mixed categories use the
// periods from their cleanup routines and the policies currently in force.
const DataDisclosureSchemaVersion = 1

var ErrInvalidDataDisclosure = errors.New("operator: invalid data disclosure request")

// DataSource 說這些列是誰產生的。
type DataSource string

const (
	// DataSourceMachine：機器自己送上來的。它可能是錯的，也可能含機器上的自由文字。
	DataSourceMachine DataSource = "machine"
	// DataSourceHub：Hub 自己量到或判定出來的。
	DataSourceHub DataSource = "hub"
	// DataSourceOperator：人輸入的，或人按下去留下的。
	DataSourceOperator DataSource = "operator"
)

// DataSourceSentence 說這一類資料是誰產生的。
func DataSourceSentence(source DataSource) string {
	switch source {
	case DataSourceMachine:
		return "Sent by the device itself."
	case DataSourceHub:
		return "Measured or judged by the Hub itself."
	case DataSourceOperator:
		return "Entered or triggered by operators."
	default:
		return ""
	}
}

// DataRetentionKind 說這一類資料會不會被清掉。
type DataRetentionKind string

const (
	// DataRetentionTimed：共用一條清除界線，保護規則依類別而定。
	DataRetentionTimed DataRetentionKind = "timed"
	// DataRetentionKept：不按時間清。
	DataRetentionKept        DataRetentionKind = "kept"
	DataRetentionUsagePolicy DataRetentionKind = "usage_policy"
	DataRetentionDiskClean   DataRetentionKind = "disk_clean"
	DataRetentionLoops       DataRetentionKind = "loops"
)

// PrunesByAge includes categories with several periods and no single cutoff.
func (k DataRetentionKind) PrunesByAge() bool { return k != DataRetentionKept }

// DataRetention 是一類資料留多久。
type DataRetention struct {
	Kind DataRetentionKind `json:"kind"`
	// Class 是保留期政策裡管著它的那一格；Kind 是 timed 時才有值。
	Class string `json:"class,omitempty"`
	// Days 是現行保留期算出來的天數，不是預設值。
	Days int `json:"days,omitempty"`
	// Live usage policy periods and loop sampling window.
	DailyDays     int `json:"daily_days,omitempty"`
	WindowDays    int `json:"window_days,omitempty"`
	SessionDays   int `json:"session_days,omitempty"`
	WindowSeconds int `json:"window_seconds,omitempty"`
	// RingRows 大於 0 表示這一類裡有一種列只留最近固定筆數。
	RingRows int `json:"ring_rows,omitempty"`
	// RingSubject 是那一種列的名字。
	RingSubject string `json:"ring_subject,omitempty"`
}

// PeriodArgs supplies the same periods to the API, CSV, CLI and both web locales.
func (r DataRetention) PeriodArgs() []any {
	switch r.Kind {
	case DataRetentionDiskClean:
		return []any{store.DiskReportRetentionDays, store.DiskUploadRetentionHours,
			store.DiskTimerHistoryLimit, store.DiskTimerHistoryDays,
			store.DiskAlertClearedRetentionDays, store.DiskCanaryRetentionDays,
			store.DiskAlertBudgetRetentionHours, store.DiskGrowthRetentionHours}
	case DataRetentionLoops:
		return []any{r.WindowSeconds, store.LoopStreamRetentionHours}
	case DataRetentionUsagePolicy:
		return []any{r.DailyDays, r.WindowDays, r.SessionDays, r.SessionDays}
	default:
		return nil
	}
}

// DataRetentionSentence 說這一類留多久。
func DataRetentionSentence(retention DataRetention) string {
	var head string
	switch retention.Kind {
	case DataRetentionTimed:
		switch retention.Class {
		case string(store.RetentionErrorRecords):
			return fmt.Sprintf("Kept %d days after the Hub receives them.", retention.Days)
		case string(store.RetentionFindings):
			return fmt.Sprintf("Kept for %d days after resolution or the end of a decision.", retention.Days)
		}
		head = fmt.Sprintf("Kept %d days; the newest row of each group is always kept.", retention.Days)
	case DataRetentionDiskClean:
		return fmt.Sprintf("Reports and pressure records last %d days from creation, incomplete uploads %d hours. Timer history per device and scope keeps up to %d entries for %d days, always the latest. Cleared alerts last %d days, canary results %d days including today. New reservations clear notification budgets over %d hours old. Growth samples last %d hours from receipt. Approvals, manifests, quarantine and restore records, expiry jobs, summaries, assignments, ownership, open alerts and latest mount rates are not removed by age.", retention.PeriodArgs()...)
	case DataRetentionLoops:
		return fmt.Sprintf("When the Hub receives activity from any device, it removes samples at least %d seconds old and stream baselines inactive for more than %d hours. Progress or resolution clears the matching samples. Episode history is not removed by age.", retention.PeriodArgs()...)
	case DataRetentionUsagePolicy:
		return fmt.Sprintf("Daily totals, accounts and upload receipts: %d days after the day, last seen or receipt. Hourly windows: %d days after the hour. Sessions, jobs, recommendations and their approvals: %d days after the last update, the day or creation. While snoozed, recommendations and their current approvals expire %d days after the scheduled reopening time. File replay checkpoints are kept. Task labels are not stored.", retention.PeriodArgs()...)
	case DataRetentionKept:
		head = "Not removed by age."
	default:
		return ""
	}
	if retention.RingRows > 0 {
		return fmt.Sprintf("%s %s: only the latest %d are kept.",
			head, retention.RingSubject, retention.RingRows)
	}
	return head
}

// DataRetirementSentence 說退役之後這一類還剩什麼。
func DataRetirementSentence(retention DataRetention) string {
	switch retention.Kind {
	case DataRetentionTimed:
		return "Retirement deletes no rows, but no new rows arrive; existing rows expire after the period above."
	case DataRetentionDiskClean:
		return "Retirement deletes no rows. The periods above keep running and other records stay, including rollout targets, the last timer receipt and alert delivery status."
	case DataRetentionLoops:
		return "Retirement deletes no rows. Activity from other devices still clears expired samples and baselines. Episode history stays."
	case DataRetentionUsagePolicy:
		return "Expired usage rows continue to be pruned after retirement; file replay checkpoints remain."
	case DataRetentionKept:
		return "Retirement deletes no rows and no new rows arrive; existing rows are kept."
	default:
		return ""
	}
}

// DataCategoryKey 是一類資料的穩定識別字。
type DataCategoryKey string

const (
	DataCategoryRegistry             DataCategoryKey = "registry"
	DataCategoryIdentity             DataCategoryKey = "identity"
	DataCategoryCheckins             DataCategoryKey = "checkins"
	DataCategoryObservations         DataCategoryKey = "observations"
	DataCategoryObservedLatest       DataCategoryKey = "observed_latest"
	DataCategoryTickets              DataCategoryKey = "tickets"
	DataCategoryCredentials          DataCategoryKey = "credentials"
	DataCategoryVerifications        DataCategoryKey = "verifications"
	DataCategoryErrorRecords         DataCategoryKey = "error_records"
	DataCategoryState                DataCategoryKey = "state"
	DataCategoryWorkload             DataCategoryKey = "workload"
	DataCategoryFindings             DataCategoryKey = "findings"
	DataCategoryCanary               DataCategoryKey = "canary"
	DataCategoryLoops                DataCategoryKey = "loops"
	DataCategoryJobs                 DataCategoryKey = "jobs"
	DataCategoryDiskClean            DataCategoryKey = "disk_clean"
	DataCategoryAssignments          DataCategoryKey = "assignments"
	DataCategoryAudit                DataCategoryKey = "audit"
	DataCategoryUsageRecords         DataCategoryKey = "usage_records"
	DataCategoryUsageRecommendations DataCategoryKey = "usage_recommendations"
)

// DataCategory 是揭露面上的一列。
type DataCategory struct {
	Key      DataCategoryKey `json:"key"`
	Title    string          `json:"title"`
	Holds    string          `json:"holds"`
	Source   DataSource      `json:"source"`
	Tables   []string        `json:"tables"`
	FreeText string          `json:"free_text,omitempty"`
	// Capability 是讀得到這一類所需要的最低權限。
	Capability string `json:"capability"`
	// Path 是機隊層看得到這一類的那一頁。
	Path string `json:"path"`

	Retention DataRetention `json:"retention"`

	SourceSentence     string `json:"source_sentence"`
	RetentionSentence  string `json:"retention_sentence"`
	RetirementSentence string `json:"retirement_sentence"`
	FreeTextSentence   string `json:"free_text_sentence"`
}

// DataFreeTextSentence 說這一類裡有沒有自由文字，有的話是什麼。
//
// 自由文字是這份揭露面唯一真正敏感的部分：其餘欄位都是 Hub 自己的詞彙，長度與
// 取值都受控；自由文字是別人寫的，長度不受控，內容也不受控。
func DataFreeTextSentence(freeText string) string {
	if freeText == "" {
		return "No free text; every field uses the Hub's own vocabulary."
	}
	return "Contains free text: " + freeText
}

type dataCategoryShape struct {
	title, holds, freeText, path string
	source                       DataSource
	tables                       []string
	liveTables                   []string // Current state measured alongside history, outside its age policy.
	ringRows                     int
	ringSubject                  string
}

// 依「先名冊、再機器自己送的、再 Hub 推出來的、最後人留下的」排。
var dataCategoryOrder = []DataCategoryKey{
	DataCategoryRegistry, DataCategoryIdentity,
	DataCategoryCheckins, DataCategoryObservations, DataCategoryObservedLatest, DataCategoryTickets,
	DataCategoryCredentials, DataCategoryVerifications, DataCategoryErrorRecords,
	DataCategoryState, DataCategoryWorkload, DataCategoryCanary, DataCategoryFindings,
	DataCategoryLoops, DataCategoryJobs, DataCategoryDiskClean, DataCategoryAssignments,
	DataCategoryUsageRecords, DataCategoryUsageRecommendations, DataCategoryAudit,
}

var dataCategoryShapes = map[DataCategoryKey]dataCategoryShape{
	DataCategoryObservedLatest: {
		title:    "Latest observations",
		holds:    "The latest observation for each device, kind and subject, with its raw payload and both clocks. Not removed by age; removed with the device.",
		source:   DataSourceMachine,
		tables:   []string{"observed_latest"},
		freeText: "Latest observation payloads (the device's own text).",
		path:     "/machines",
	},
	DataCategoryUsageRecords: {
		title:  "AI usage records",
		holds:  "Hashed account membership and session or job identifiers, token and call counts, usage estimates, collection freshness, and upload replay receipts. No credentials, prompts, paths, or task labels are stored.",
		source: DataSourceMachine,
		tables: []string{
			"usage_accounts", "usage_files", "usage_upload_receipts",
			"usage_daily", "usage_window", "usage_sessions", "usage_jobs",
		},
		path: "/machines",
	},
	DataCategoryUsageRecommendations: {
		title:    "AI usage recommendations",
		freeText: "Human review decisions and snooze reasons for usage recommendations.",
		holds:    "Recommendation evidence digests, rule versions, estimated savings, confidence, and review or snooze status, and lifecycle approval identifiers and generations. These records never apply a configuration change.",
		source:   DataSourceHub,
		tables:   []string{"usage_recommendations", "usage_recommendation_cycles", "ops_approvals"},
		path:     "/machines",
	},
	DataCategoryRegistry: {
		title:    "Registry",
		holds:    "The device's display name, hostname, operating system, architecture, Tailscale address, run-as identity and channel, when it was enrolled and retired, and when its Agent credential was issued, rotated or revoked. Credentials are kept only as hashes. Each identity decision records the chosen machine ID, operator, time and reason.",
		source:   DataSourceOperator,
		tables:   []string{"machine_registry", "machine_registry_lifecycle_events", "machine_credentials", "machine_identity_decisions"},
		freeText: "Registry notes and reasons for accepting an identity.",
		path:     "/machines",
	},
	DataCategoryIdentity: {
		title:  "Device identity hints",
		holds:  "Reported machine IDs, report counts, first and last reports, and identities that reported again after an operator decision.",
		source: DataSourceMachine,
		tables: []string{"machine_identity_hints", "machine_identity_reappearances"},
		path:   "/machines",
	},
	DataCategoryCheckins: {
		title:  "Check-ins",
		holds:  "One every two minutes: agent version, boot ID, sequence number, uptime, free and total disk, observation age, clock skew, configuration digest, and the fixed job primitives that check-in declares. For the latest check-in, the configuration digest the Hub answered with.",
		source: DataSourceMachine,
		tables: []string{"machine_checkins", "machine_job_capabilities", "machine_checkin_answer"},
		path:   "/machines",
	},
	DataCategoryObservations: {
		title:    "Observations",
		holds:    "Everything the agent measures, by kind and subject; each payload is the device's own text.",
		source:   DataSourceMachine,
		tables:   []string{"observed_state"},
		freeText: "The Hub keeps the text in each observation payload as the device sent it. Open Changes to review differences between observations.",
		path:     "/reports/changes",
	},
	DataCategoryTickets: {
		title:    "Ticket usage",
		holds:    "Usage observations for each provider: turns, token counts, last success and failure, and model name.",
		source:   DataSourceMachine,
		tables:   []string{"ticket_occupancy_observation"},
		freeText: "Usage evidence, the last error as written, and model names.",
		path:     "/reports/tickets",
	},
	DataCategoryCredentials: {
		title:    "Credential status",
		holds:    "Each provider's credential status, reported expiry, last renewal and last actual use, and how it was verified.",
		source:   DataSourceMachine,
		tables:   []string{"credential_on_machine", "credential_ledger_event"},
		freeText: "The last error as written and notes people left. Credentials themselves are not stored, only their status.",
		path:     "/machines",
	},
	DataCategoryVerifications: {
		title:    "Verification evidence",
		holds:    "Each verification's rule, exit code and result, who produced it, and when the Hub received it.",
		source:   DataSourceMachine,
		tables:   []string{"verification_results"},
		freeText: "Verification commands and excerpts of stdout and stderr.",
		path:     "/jobs",
	},
	DataCategoryErrorRecords: {
		title:    "Error records",
		holds:    fmt.Sprintf("Warnings and errors the device reported, one row per fingerprint and device time: component, version, level, code, message, count and context. Hourly counts cover records and occurrences not stored above the limit of %d records per device in a rolling hour.", errlog.MaxMachineRecordsPerHour),
		source:   DataSourceMachine,
		tables:   []string{"error_records", "error_ingest_limits"},
		freeText: "Messages and context as the device wrote them, after Hub redaction.",
		path:     "/reports/errors",
	},
	DataCategoryState: {
		title:    "Health state",
		holds:    "Which state the Hub judged the device to be in, and when it entered and left it. Offline alerts keep at most one event and its delivery status per device until it recovers or retires.",
		source:   DataSourceHub,
		tables:   []string{"machine_state_history", "machine_state_transition_events", "machine_offline_alerts"},
		freeText: "Judgement reasons (sentences the Hub writes, with no length limit).",
		path:     "/machines",
	},
	DataCategoryWorkload: {
		title:  "Workload evidence",
		holds:  "Workload verdicts the Hub derives from observations: whether OpenClaw is present, which version runs, and which policy it matches.",
		source: DataSourceHub,
		tables: []string{"workload_observation_witness", "workload_observation_evidence"},
		path:   "/machines",
	},
	DataCategoryFindings: {
		title:      "Health history",
		holds:      "Health conditions, severity, dates and operator decisions. Pending times are kept until confirmation or cancellation.",
		source:     DataSourceHub,
		tables:     []string{"finding_items", "finding_decisions"},
		liveTables: []string{"finding_pending"},
		freeText:   "Operator reasons.",
		path:       "/machines",
	},
	DataCategoryCanary: {
		title:    "Silent failures",
		holds:    "When the Hub judged that the device is alive but not finishing its work, and since when.",
		source:   DataSourceHub,
		tables:   []string{"canary_silent_failures"},
		freeText: "Judgement reasons (sentences the Hub writes).",
		path:     "/deployments",
	},
	DataCategoryLoops: {
		title:  "No-progress loop evidence",
		holds:  "Process and call hashes, cumulative call and progress counts, samples and loop episodes with acknowledgement and resolution times.",
		source: DataSourceHub,
		tables: []string{"loop_streams", "loop_samples", "loop_episodes"},
		path:   "/attention/loops",
	},
	DataCategoryJobs: {
		title:  "Jobs",
		holds:  "Every job sent to this device: state, revision, lease, timeout and artifact digest, and which batch of which deployment it belongs to. New disk setup jobs keep the approved identity, settings, state and result without automatic pruning; view them on the device's Disks panel.",
		source: DataSourceOperator,
		tables: []string{"jobs", "deployment_targets", "disk_setup_jobs"},
		path:   "/jobs",
	},
	DataCategoryDiskClean: {
		title:    "Disk cleanup",
		holds:    "Cleanup summaries, assignments, approvals, private reports, pressure records, manifests, quarantine and restore records, expiry jobs, timer evidence, ownership, canary results, alerts, notification budgets, growth samples and mount rates.",
		source:   DataSourceHub,
		tables:   []string{"disk_reports", "disk_deep_trigger_slots", "ops_approvals", "ops_manifests", "disk_quarantine", "disk_action_receipts", "disk_action_items", "disk_expiry_jobs", "maintenance_summaries", "maintenance_rollout_targets", "maintenance_assignments", "maintenance_alert_state", "disk_timer_observations", "disk_timer_ingestion", "disk_ownership", "disk_alerts", "disk_alert_delivery_reservations", "disk_canary_days", "disk_growth_samples", "disk_growth_evidence"},
		freeText: "Hostnames, users, attention notes, category notes, report paths and alert acknowledgement reasons in summaries.",
		path:     "/tenant/maintenance",
	},
	DataCategoryAssignments: {
		title:    "Assignments",
		holds:    "Profiles and tickets assigned to this device, who assigned them, when and the profile digest. Channel bindings and bot inventory (name, kind, host, agent type, token reference, status and notes) stay until removed and route no messages. Readiness settings, the fleet readiness profile and the setup profile shared by Linux hosts. Sign-in metadata and logout deduplication state are kept. Sign-in URLs, codes and credentials are not stored.",
		source:   DataSourceOperator,
		tables:   []string{"machine_profile_assignments", "ticket_static_assignment", "channel_bindings", "channel_bots", "host_readiness_config", "fleet_host_profile", "signin_sessions", "signin_notification_state"},
		freeText: "Bot inventory names, token references and notes; resolved tokens are not stored.",
		path:     "/machines/configuration",
	},
	DataCategoryAudit: {
		title:       "Audit log",
		holds:       "Every operation on this device and every approved live session: action, outcome, source address, Tailscale node and user, permission decision, and when it opened and closed.",
		source:      DataSourceOperator,
		tables:      []string{"audit_log", "agent_sessions"},
		freeText:    "Operation reasons, session close reasons, request details and User-Agent. This category stores operator identities, not device identities.",
		path:        "/audit",
		ringRows:    store.OperatorDenialAuditLimit,
		ringSubject: "Denied requests",
	},
}

// DataCategoryKeys returns every category in canonical order.
func DataCategoryKeys() []DataCategoryKey {
	return append([]DataCategoryKey(nil), dataCategoryOrder...)
}

// DataDisclosure 是整份揭露面。
type DataDisclosure struct {
	SchemaVersion int       `json:"schema_version"`
	EvaluatedAt   time.Time `json:"evaluated_at"`
	// Categories 是每一類資料。
	Categories []DataCategory `json:"categories"`
	// Tables 是這些類別合起來涵蓋的表數。
	Tables int `json:"tables"`
	// Timed 是其中會被保留期清掉的類別數。
	Timed int `json:"timed"`
}

// DataDisclosure 用現行保留期算出整份揭露面。
func (s *Service) DataDisclosure(policy store.RetentionPolicy, evaluatedAt time.Time) (DataDisclosure, error) {
	if evaluatedAt.IsZero() {
		return DataDisclosure{}, fmt.Errorf("%w: evaluated_at is required", ErrInvalidDataDisclosure)
	}
	if err := policy.Validate(); err != nil {
		return DataDisclosure{}, fmt.Errorf("%w: %v", ErrInvalidDataDisclosure, err)
	}
	usage, err := s.store.UsageRetentionPolicy()
	if err != nil {
		return DataDisclosure{}, err
	}
	loops, err := s.store.LoopPolicy()
	if err != nil {
		return DataDisclosure{}, err
	}
	disclosure := DataDisclosure{
		SchemaVersion: DataDisclosureSchemaVersion,
		EvaluatedAt:   evaluatedAt.UTC(),
	}
	seenTables := map[string]bool{}
	for _, key := range dataCategoryOrder {
		category, err := dataCategoryFor(key, policy, usage, loops)
		if err != nil {
			return DataDisclosure{}, err
		}
		disclosure.Categories = append(disclosure.Categories, category)
		for _, table := range category.Tables {
			if !seenTables[table] {
				disclosure.Tables++
				seenTables[table] = true
			}
		}
		if category.Retention.Kind.PrunesByAge() {
			disclosure.Timed++
		}
	}
	return disclosure, nil
}

func dataCategoryFor(key DataCategoryKey, policy store.RetentionPolicy, usage store.UsagePolicy, loops store.LoopPolicy) (DataCategory, error) {
	shape, known := dataCategoryShapes[key]
	if !known {
		return DataCategory{}, fmt.Errorf("%w: unknown data category %q", ErrInvalidDataDisclosure, key)
	}
	retention, err := dataRetentionFor(shape, policy)
	if err != nil {
		return DataCategory{}, err
	}
	category := DataCategory{
		Key: key, Title: shape.title, Holds: shape.holds, Source: shape.source,
		Tables: slices.Concat(shape.tables, shape.liveTables), FreeText: shape.freeText,
		Capability: "view", Path: shape.path, Retention: retention,
	}
	switch key {
	case DataCategoryUsageRecords, DataCategoryUsageRecommendations:
		category.Retention = DataRetention{Kind: DataRetentionUsagePolicy,
			DailyDays: usage.DailyRetentionDays, WindowDays: usage.WindowRetentionDays, SessionDays: usage.SessionRetentionDays}
	case DataCategoryDiskClean:
		category.Retention.Kind = DataRetentionDiskClean
	case DataCategoryLoops:
		category.Retention = DataRetention{Kind: DataRetentionLoops, WindowSeconds: loops.WindowSeconds}
	}
	category.SourceSentence = DataSourceSentence(category.Source)
	category.RetentionSentence = DataRetentionSentence(category.Retention)
	category.RetirementSentence = DataRetirementSentence(category.Retention)
	category.FreeTextSentence = DataFreeTextSentence(category.FreeText)
	return category, nil
}

// Only a common retention class can supply a single cutoff. Categories with
// separate cleanup rules describe their periods individually in dataCategoryFor.
func dataRetentionFor(shape dataCategoryShape, policy store.RetentionPolicy) (DataRetention, error) {
	retention := DataRetention{
		Kind: DataRetentionKept, RingRows: shape.ringRows, RingSubject: shape.ringSubject,
	}
	var classes []store.RetentionClass
	for _, table := range shape.tables {
		class, timed := store.RetentionClassOf(table)
		if !timed {
			continue
		}
		classes = append(classes, class)
	}
	if len(classes) == 0 {
		return retention, nil
	}
	if len(classes) != len(shape.tables) {
		return DataRetention{}, fmt.Errorf(
			"%w: some tables in %q are pruned by time while others are not; a single retention statement cannot describe both treatments",
			ErrInvalidDataDisclosure, shape.title)
	}
	for _, class := range classes[1:] {
		if class != classes[0] {
			return DataRetention{}, fmt.Errorf(
				"%w: tables in %q use two different retention classes (%q and %q)",
				ErrInvalidDataDisclosure, shape.title, classes[0], class)
		}
	}
	horizon, known := store.RetentionHorizon(classes[0], policy)
	if !known {
		return DataRetention{}, fmt.Errorf(
			"%w: unknown retention class %q", ErrInvalidDataDisclosure, classes[0])
	}
	retention.Kind = DataRetentionTimed
	retention.Class = string(classes[0])
	retention.Days = int(horizon / (24 * time.Hour))
	return retention, nil
}

// MachineDataResult 是一台機器的揭露面：同一份目錄，加上這台實際留著多少列。
type MachineDataResult struct {
	SchemaVersion int       `json:"schema_version"`
	EvaluatedAt   time.Time `json:"evaluated_at"`
	MachineID     string    `json:"machine_id"`
	DisplayName   string    `json:"display_name"`
	// Retired 為 true 時不會再有新的一列進來。
	Retired    bool                  `json:"retired"`
	RetiredAt  *time.Time            `json:"retired_at,omitempty"`
	Categories []MachineDataCategory `json:"categories"`
	// Rows 是這台機器在 Hub 裡的總列數。
	Rows int64 `json:"rows"`
	// Undated 是其中沒有 Hub 時刻的列數。
	Undated int64 `json:"undated_rows"`
}

// MachineDataCategory 是一類資料對這一台的實際留存量。
type MachineDataCategory struct {
	Category DataCategory `json:"category"`
	Rows     int64        `json:"rows"`
	Undated  int64        `json:"undated_rows"`
	Oldest   *time.Time   `json:"oldest,omitempty"`
	Newest   *time.Time   `json:"newest,omitempty"`
	// CutoffAt 是現行保留期現在會清掉的界線；Kind 是 timed 時才有值。
	CutoffAt *time.Time `json:"cutoff_at,omitempty"`
}

// MachineData 量這個 Hub 現在替一台機器留著什麼。
func (s *Service) MachineData(machineID string, policy store.RetentionPolicy, evaluatedAt time.Time) (MachineDataResult, error) {
	trimmed := strings.TrimSpace(machineID)
	if trimmed == "" || trimmed != machineID {
		return MachineDataResult{}, fmt.Errorf("%w: machine id must be canonical", ErrInvalidDataDisclosure)
	}
	disclosure, err := s.DataDisclosure(policy, evaluatedAt)
	if err != nil {
		return MachineDataResult{}, err
	}
	detail, err := s.MachineDetail(machineID, evaluatedAt)
	if err != nil {
		return MachineDataResult{}, err
	}
	holdings, err := s.store.MachineDataHoldings(machineID)
	if err != nil {
		return MachineDataResult{}, err
	}
	byTable := make(map[string]store.MachineDataHolding, len(holdings))
	for _, holding := range holdings {
		byTable[holding.Table] = holding
	}
	result := MachineDataResult{
		SchemaVersion: DataDisclosureSchemaVersion,
		EvaluatedAt:   disclosure.EvaluatedAt,
		MachineID:     detail.Item.MachineID,
		DisplayName:   detail.Item.DisplayName,
		Retired:       detail.Item.RetiredAt != nil,
		RetiredAt:     detail.Item.RetiredAt,
	}
	for _, category := range disclosure.Categories {
		if category.Key == DataCategoryUsageRecommendations || category.Key == DataCategoryDiskClean {
			holding, err := s.store.MachineApprovalDataHolding(machineID, category.Key == DataCategoryUsageRecommendations)
			if err != nil {
				return MachineDataResult{}, err
			}
			byTable["ops_approvals"] = holding
		}
		measured, err := machineDataCategory(category, byTable, disclosure.EvaluatedAt)
		if err != nil {
			return MachineDataResult{}, err
		}
		result.Categories = append(result.Categories, measured)
		result.Rows += measured.Rows
		result.Undated += measured.Undated
	}
	return result, nil
}

func machineDataCategory(category DataCategory, byTable map[string]store.MachineDataHolding,
	evaluatedAt time.Time) (MachineDataCategory, error) {
	measured := MachineDataCategory{Category: category}
	for _, table := range category.Tables {
		holding, known := byTable[table]
		if !known {
			return MachineDataCategory{}, fmt.Errorf(
				"%w: disclosure surface specifies %q, but nothing measures it", ErrInvalidDataDisclosure, table)
		}
		measured.Rows += holding.Rows
		measured.Undated += holding.Rows - holding.Dated
		measured.Oldest = earlierTime(measured.Oldest, holding.Oldest)
		measured.Newest = laterTime(measured.Newest, holding.Newest)
	}
	if category.Retention.Kind == DataRetentionTimed {
		cutoff := evaluatedAt.Add(-time.Duration(category.Retention.Days) * 24 * time.Hour)
		measured.CutoffAt = &cutoff
	}
	return measured, nil
}

func earlierTime(current, candidate *time.Time) *time.Time {
	if candidate == nil {
		return current
	}
	if current == nil || candidate.Before(*current) {
		return candidate
	}
	return current
}

func laterTime(current, candidate *time.Time) *time.Time {
	if candidate == nil {
		return current
	}
	if current == nil || candidate.After(*current) {
		return candidate
	}
	return current
}

// MachineDataExportPath is where that page's CSV lives.
func MachineDataExportPath(machineID string) string {
	return "/machines/" + machineID + "/data.csv"
}

// MachineDataCSV 匯出的就是畫面上那些列，一列不多一列不少。
func MachineDataCSV(result MachineDataResult) ReportCSVDocument {
	document := ReportCSVDocument{
		Filename: "ai-intune-data-" + result.MachineID + ".csv",
		Columns: []ReportCSVColumn{
			{Key: "category", Header: "Category"},
			{Key: "source", Header: "Source"},
			{Key: "tables", Header: "Tables"},
			{Key: "rows", Header: "Rows"},
			{Key: "undated_rows", Header: "Undated rows"},
			{Key: "oldest", Header: "Oldest"},
			{Key: "newest", Header: "Newest"},
			{Key: "retention", Header: "Kept for"},
			{Key: "cutoff_at", Header: "Current cutoff"},
			{Key: "retirement", Header: "After retirement"},
			{Key: "free_text", Header: "Free text"},
			{Key: "holds", Header: "What it holds"},
		},
	}
	for _, measured := range result.Categories {
		tables := append([]string(nil), measured.Category.Tables...)
		sort.Strings(tables)
		document.Rows = append(document.Rows, []string{
			measured.Category.Title,
			DataSourceSentence(measured.Category.Source),
			strings.Join(tables, " "),
			fmt.Sprintf("%d", measured.Rows),
			fmt.Sprintf("%d", measured.Undated),
			ReportCSVOptionalTime(measured.Oldest),
			ReportCSVOptionalTime(measured.Newest),
			measured.Category.RetentionSentence,
			ReportCSVOptionalTime(measured.CutoffAt),
			measured.Category.RetirementSentence,
			measured.Category.FreeTextSentence,
			measured.Category.Holds,
		})
	}
	return document
}
