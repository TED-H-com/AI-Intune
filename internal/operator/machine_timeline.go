package operator

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// 一台機器的事件時間軸。
//
// 這一頁存在的理由是：同一台機器的故事目前散在四個地方——名冊說它什麼時候進來、
// 健康判定說它什麼時候變壞、工作單說派了什麼給它、稽核說有人對它做過什麼。要回答
// 「這台是從哪一刻開始不對的」得開四頁再自己在腦子裡照時間排一次，而那一次排序
// 沒有人檢查得到。
//
// ⚠ 這裡不新增任何一次查詢。每一列都來自別的頁面已經在用的那個讀取器，所以時間軸
// 說某張工作單什麼時候收尾，跟工作單頁說的是同一個時刻。自己重查一次就會漂，而漂
// 掉的樣子是兩頁對同一件事講不同的時間——操作員會相信先看到的那一個。
const MachineTimelineSchemaVersion = 1

const (
	DefaultMachineTimelineDays = 7
	MaxMachineTimelineDays     = 30

	// 每一個來源一次讀這麼多。時間軸不再自己截斷合併後的清單：讀進來的每一列都
	// 會出現，而每一個來源各自說清楚它在這段期間裡有沒有讀完。
	machineTimelineSourceLimit = store.MaxAuditReadPageSize
)

var ErrInvalidMachineTimeline = errors.New("operator: invalid machine timeline request")

// MachineTimelineSource 是一次讀取。完不完整是每一個來源各自的性質，所以「讀到
// 幾列」與「有沒有讀完」都掛在來源上，不是掛在合併後的總數上。
type MachineTimelineSource string

const (
	MachineTimelineSourceRegistry MachineTimelineSource = "registry"
	MachineTimelineSourceState    MachineTimelineSource = "state"
	MachineTimelineSourceJob      MachineTimelineSource = "job"
	MachineTimelineSourceAction   MachineTimelineSource = "action"
)

// MachineTimelineKind 是一列。它比來源細：同一次工作單讀取會生出開單與收尾兩種列。
type MachineTimelineKind string

const (
	MachineTimelineEnrolled       MachineTimelineKind = "enrolled"
	MachineTimelineRetired        MachineTimelineKind = "retired"
	MachineTimelineStateEntered   MachineTimelineKind = "state_entered"
	MachineTimelineJobOpened      MachineTimelineKind = "job_opened"
	MachineTimelineJobFinished    MachineTimelineKind = "job_finished"
	MachineTimelineOperatorAction MachineTimelineKind = "operator_action"
)

var machineTimelineSourceOf = map[MachineTimelineKind]MachineTimelineSource{
	MachineTimelineEnrolled:       MachineTimelineSourceRegistry,
	MachineTimelineRetired:        MachineTimelineSourceRegistry,
	MachineTimelineStateEntered:   MachineTimelineSourceState,
	MachineTimelineJobOpened:      MachineTimelineSourceJob,
	MachineTimelineJobFinished:    MachineTimelineSourceJob,
	MachineTimelineOperatorAction: MachineTimelineSourceAction,
}

var machineTimelineSourceOrder = []MachineTimelineSource{
	MachineTimelineSourceRegistry,
	MachineTimelineSourceState,
	MachineTimelineSourceJob,
	MachineTimelineSourceAction,
}

// MachineTimelineSources 是來源的固定順序。每一個讀時間軸的面都照這個順序交代
// 它讀了什麼，所以兩個面不會把同一份讀取講成不同的排法。
func MachineTimelineSources() []MachineTimelineSource {
	return append([]MachineTimelineSource(nil), machineTimelineSourceOrder...)
}

// MachineTimelineSourceOf 說一種列來自哪一個來源。認不得的列沒有來源。
func MachineTimelineSourceOf(kind MachineTimelineKind) (MachineTimelineSource, bool) {
	source, known := machineTimelineSourceOf[kind]
	return source, known
}

// MachineTimelineSourceLabel 是操作員看到的來源名字。
func MachineTimelineSourceLabel(source MachineTimelineSource) string {
	switch source {
	case MachineTimelineSourceRegistry:
		return "Registry"
	case MachineTimelineSourceState:
		return "Health state"
	case MachineTimelineSourceJob:
		return "Jobs"
	case MachineTimelineSourceAction:
		return "Operator actions"
	default:
		return string(source)
	}
}

// MachineTimelineSourceEvidence 說這個來源的列是誰寫下的。
func MachineTimelineSourceEvidence(source MachineTimelineSource) string {
	switch source {
	case MachineTimelineSourceRegistry:
		return "The two moments the registry records: enrollment and retirement."
	case MachineTimelineSourceState:
		return "Each state the Hub judged this device to be in, and why."
	case MachineTimelineSourceJob:
		return "When each job sent to this device opened and finished."
	case MachineTimelineSourceAction:
		return "What operators did to this device through the Hub."
	default:
		return ""
	}
}

type MachineTimelineWindow struct {
	Days int       `json:"days"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// MachineTimelineSourceRead 是一個來源在這段期間的交代。
//
// Complete 只有一種成立方式：這次讀取要嘛把它手上的東西讀完了，要嘛讀到的最舊
// 一列已經在窗開始之前。兩個都不成立就表示窗的前半段還有沒讀到的列，而一個不說
// 這件事的總數，會被當成「這段期間就只發生了這些」。
type MachineTimelineSourceRead struct {
	Source    MachineTimelineSource `json:"source"`
	Label     string                `json:"label"`
	Evidence  string                `json:"evidence"`
	Count     int                   `json:"count"`
	Complete  bool                  `json:"complete"`
	NextStep  string                `json:"next_step,omitempty"`
	Truncated bool                  `json:"truncated,omitempty"`
}

// IncompleteNextStep describes what remains available at the selected period.
func (read MachineTimelineSourceRead) IncompleteNextStep(days int) string {
	switch read.Source {
	case MachineTimelineSourceAction:
		return "Read every operator action for this period in Audit"
	case MachineTimelineSourceState:
		if days == 1 {
			return fmt.Sprintf("Showing the newest %d state changes of this period.", read.Count)
		}
		return "Choose a shorter period to read every state change."
	case MachineTimelineSourceJob:
		if days == 1 {
			// Jobs are limited by creation time. Each can contribute two events.
			return fmt.Sprintf("Showing %d events from the newest jobs of this period.", read.Count)
		}
		return "Choose a shorter period to read every job."
	case MachineTimelineSourceRegistry:
		if days == 1 {
			return fmt.Sprintf("Showing the newest %d registry rows of this period.", read.Count)
		}
		return "Choose a shorter period to read every registry row."
	default:
		return ""
	}
}

// MachineTimelineEntry 是一列。Href 只在那一列真的有自己的證據頁時才有。
//
// StateSpan, Job and Action hold the record a state, job or operator action
// row was read from, for a surface that words the row in its own language.
// They stay out of the JSON and the export, which carry Summary and Detail.
type MachineTimelineEntry struct {
	At      time.Time             `json:"at"`
	Kind    MachineTimelineKind   `json:"kind"`
	Source  MachineTimelineSource `json:"source"`
	Summary string                `json:"summary"`
	Detail  string                `json:"detail,omitempty"`
	Href    string                `json:"href,omitempty"`

	StateSpan *MachineStateSpan `json:"-"`
	Job       *JobSummary       `json:"-"`
	Action    *AuditEvent       `json:"-"`
}

type MachineTimelineResult struct {
	SchemaVersion int                         `json:"schema_version"`
	EvaluatedAt   time.Time                   `json:"evaluated_at"`
	MachineID     string                      `json:"machine_id"`
	DisplayName   string                      `json:"display_name"`
	Window        MachineTimelineWindow       `json:"window"`
	Total         int                         `json:"total"`
	Complete      bool                        `json:"complete"`
	Sources       []MachineTimelineSourceRead `json:"sources"`
	Entries       []MachineTimelineEntry      `json:"entries"`
}

type MachineTimelineRequest struct {
	MachineID string
	Days      int
}

// NormalizeMachineTimelineRequest fills in the default window and refuses one
// the Hub cannot read.
func NormalizeMachineTimelineRequest(request MachineTimelineRequest) (MachineTimelineRequest, error) {
	if request.MachineID == "" {
		return MachineTimelineRequest{}, fmt.Errorf("%w: machine id is required", ErrInvalidMachineTimeline)
	}
	if request.Days == 0 {
		request.Days = DefaultMachineTimelineDays
	}
	if request.Days < 1 || request.Days > MaxMachineTimelineDays {
		return MachineTimelineRequest{}, fmt.Errorf("%w: days is %d, allowed range is 1-%d",
			ErrInvalidMachineTimeline, request.Days, MaxMachineTimelineDays)
	}
	return request, nil
}

// MachineTimeline merges what the Hub itself recorded about one machine.
func (s *Service) MachineTimeline(request MachineTimelineRequest, evaluatedAt time.Time) (MachineTimelineResult, error) {
	normalized, err := NormalizeMachineTimelineRequest(request)
	if err != nil {
		return MachineTimelineResult{}, err
	}
	if evaluatedAt.IsZero() {
		return MachineTimelineResult{}, fmt.Errorf("%w: evaluated_at is required", ErrInvalidMachineTimeline)
	}
	evaluatedAt = evaluatedAt.UTC()
	// 稽核的時間篩選只收整秒，而窗的兩端必須是同一種東西，否則「時間軸說的期間」
	// 與「稽核真的讀的期間」會差一個不到一秒的縫。往上取整讓評估的那一刻一定在
	// 窗裡面。
	to := evaluatedAt.Truncate(time.Second)
	if to.Before(evaluatedAt) {
		to = to.Add(time.Second)
	}
	window := MachineTimelineWindow{
		Days: normalized.Days,
		From: to.Add(-time.Duration(normalized.Days) * 24 * time.Hour),
		To:   to,
	}

	detail, err := s.MachineDetail(normalized.MachineID, evaluatedAt)
	if err != nil {
		return MachineTimelineResult{}, err
	}
	audit, err := s.ListAudit(AuditListRequest{
		MachineID: normalized.MachineID, From: &window.From, To: &window.To,
		Denials: AuditDenialsAll, Limit: machineTimelineSourceLimit,
	}, evaluatedAt)
	if err != nil {
		return MachineTimelineResult{}, err
	}
	jobs, err := s.ListJobs(JobListRequest{
		MachineID: normalized.MachineID, Limit: machineTimelineSourceLimit,
	}, evaluatedAt)
	if err != nil {
		return MachineTimelineResult{}, err
	}

	result := MachineTimelineResult{
		SchemaVersion: MachineTimelineSchemaVersion,
		EvaluatedAt:   evaluatedAt,
		MachineID:     detail.Item.MachineID,
		DisplayName:   detail.Item.DisplayName,
		Window:        window,
		Complete:      true,
		// ⚠ 空時間軸由 Total=0 與各來源的 Count、Complete 明確表達；留成 nil 會輸出 JSON null，讓 Hub 自己的 strict client 拒收整頁。
		Entries: []MachineTimelineEntry{},
	}
	if result.MachineID != normalized.MachineID {
		return MachineTimelineResult{}, errors.New("operator: machine timeline read a different machine")
	}

	reads := map[MachineTimelineSource]*MachineTimelineSourceRead{}
	for _, source := range machineTimelineSourceOrder {
		reads[source] = &MachineTimelineSourceRead{
			Source: source, Label: MachineTimelineSourceLabel(source),
			Evidence: MachineTimelineSourceEvidence(source), Complete: true,
		}
	}

	add := func(entry MachineTimelineEntry) {
		if entry.At.Before(window.From) || entry.At.After(window.To) {
			return
		}
		entry.At = entry.At.UTC()
		entry.Source = machineTimelineSourceOf[entry.Kind]
		result.Entries = append(result.Entries, entry)
		reads[entry.Source].Count++
	}

	// 名冊：進名冊與退役是名冊自己記下的兩個時刻。
	if detail.Item.EnrolledAt != nil {
		add(MachineTimelineEntry{At: *detail.Item.EnrolledAt, Kind: MachineTimelineEnrolled, Summary: "Enrolled"})
	}
	if detail.Item.RetiredAt != nil {
		add(MachineTimelineEntry{At: *detail.Item.RetiredAt, Kind: MachineTimelineRetired, Summary: "Retired"})
	}

	// 健康判定：每一段狀態的起點。
	oldestState := time.Time{}
	for _, span := range detail.StateHistory.Items {
		if oldestState.IsZero() || span.EnteredAt.Before(oldestState) {
			oldestState = span.EnteredAt
		}
		add(MachineTimelineEntry{
			At: span.EnteredAt, Kind: MachineTimelineStateEntered,
			Summary: "State: " + string(span.State), Detail: span.Reason.Text, StateSpan: &span,
		})
	}
	reads[MachineTimelineSourceState].Truncated = detail.StateHistory.Truncated
	reads[MachineTimelineSourceState].Complete = machineTimelineSourceComplete(
		detail.StateHistory.Truncated, oldestState, window.From)

	// 工作單：開單與收尾。
	oldestJob := time.Time{}
	for _, job := range jobs.Items {
		if oldestJob.IsZero() || job.CreatedAt.Before(oldestJob) {
			oldestJob = job.CreatedAt
		}
		href := "/jobs/" + job.JobID
		resource := job.ResourceKind + ": " + job.ResourceID
		add(MachineTimelineEntry{
			At: job.CreatedAt, Kind: MachineTimelineJobOpened,
			Summary: "Job opened", Detail: resource, Href: href, Job: &job,
		})
		if job.TerminalAt != nil {
			add(MachineTimelineEntry{
				At: *job.TerminalAt, Kind: MachineTimelineJobFinished,
				Summary: machineTimelineJobOutcome(job.State), Detail: resource, Href: href, Job: &job,
			})
		}
	}
	reads[MachineTimelineSourceJob].Truncated = jobs.NextCursor != nil
	reads[MachineTimelineSourceJob].Complete = machineTimelineSourceComplete(
		jobs.NextCursor != nil, oldestJob, window.From)

	// 操作員動作：稽核已經照這台機器與這段期間篩過了。
	for _, event := range audit.Items {
		// 稽核讀取已經照時間篩過，所以每一列都有時間。一列沒有時間卻通過了時間
		// 篩選，表示讀取器跟它自己的條件對不起來——那種矛盾要停下來，不能挑一個
		// 時刻把它放上去。
		if event.At == nil {
			return MachineTimelineResult{}, fmt.Errorf(
				"operator: audit row %d passed a time filter without a time", event.AuditID)
		}
		at := event.At.UTC()
		add(MachineTimelineEntry{
			At: at, Kind: MachineTimelineOperatorAction, Summary: machineTimelineActionSummary(event),
			Detail: machineTimelineActionDetail(event),
			Href:   machineTimelineActionHref(normalized.MachineID, event, window), Action: &event,
		})
	}
	reads[MachineTimelineSourceAction].Truncated = audit.NextCursor != nil
	// Audit already applies both inclusive bounds. Even when the last action
	// is at From, the next page contains more actions in this window.
	reads[MachineTimelineSourceAction].Complete = audit.NextCursor == nil

	sort.SliceStable(result.Entries, func(i, j int) bool {
		if !result.Entries[i].At.Equal(result.Entries[j].At) {
			return result.Entries[i].At.After(result.Entries[j].At)
		}
		return machineTimelineKindOrder(result.Entries[i].Kind) < machineTimelineKindOrder(result.Entries[j].Kind)
	})
	result.Total = len(result.Entries)
	for _, source := range machineTimelineSourceOrder {
		read := reads[source]
		if !read.Complete {
			read.NextStep = read.IncompleteNextStep(window.Days)
			result.Complete = false
		}
		result.Sources = append(result.Sources, *read)
	}
	return result, nil
}

// machineTimelineSourceComplete says whether this window has anything the read
// could not reach. A read that returned everything it had is complete; so is
// one whose oldest row already predates the window.
func machineTimelineSourceComplete(truncated bool, oldest, from time.Time) bool {
	if !truncated {
		return true
	}
	return !oldest.IsZero() && !oldest.After(from)
}

func machineTimelineKindOrder(kind MachineTimelineKind) int {
	switch kind {
	case MachineTimelineEnrolled:
		return 0
	case MachineTimelineRetired:
		return 1
	case MachineTimelineStateEntered:
		return 2
	case MachineTimelineOperatorAction:
		return 3
	case MachineTimelineJobOpened:
		return 4
	default:
		return 5
	}
}

func machineTimelineJobOutcome(jobState deploy.JobState) string {
	switch jobState {
	case deploy.Succeeded:
		return "Job succeeded"
	case deploy.Failed:
		return "Job failed"
	case deploy.Rejected:
		return "Job rejected"
	case deploy.LeaseExpired:
		return "Job lease expired"
	case deploy.ManualIntervention:
		return "Job needs manual intervention"
	default:
		return "Job ended (" + string(jobState) + ")"
	}
}

// machineTimelineActionSummary uses the same name for an action that the audit
// page uses. A second vocabulary for the same rows would let the two pages
// disagree about what happened.
func machineTimelineActionSummary(event AuditEvent) string {
	if event.Action == "" {
		return "Action unreadable"
	}
	return event.Action
}

func machineTimelineActionDetail(event AuditEvent) string {
	outcome := "Outcome not recorded"
	if event.OutcomeKnown() {
		outcome = string(*event.Outcome)
	}
	parts := []string{outcome}
	if who := event.WhoLabel(); who != "" {
		parts = append(parts, who)
	}
	if event.Action == string(store.AuditIdentityAccept) {
		if event.Subject != "" {
			parts = append(parts, event.Subject)
		}
		if event.Reason != nil {
			parts = append(parts, *event.Reason)
		}
		if evidence := event.IdentityEvidence(); evidence != "" {
			parts = append(parts, evidence)
		}
	}
	return strings.Join(parts, ", ")
}

func machineTimelineAuditQuery(machineID string, window MachineTimelineWindow) url.Values {
	values := url.Values{}
	values.Set("machine_id", machineID)
	values.Set("from", window.From.UTC().Format(time.RFC3339))
	values.Set("to", window.To.UTC().Format(time.RFC3339))
	values.Set("denials", string(AuditDenialsAll))
	return values
}

// IncompleteSourceHref opens all actions for the device and period without selecting a single event.
func (result MachineTimelineResult) IncompleteSourceHref(source MachineTimelineSource) string {
	if source != MachineTimelineSourceAction {
		return ""
	}
	return "/audit?" + machineTimelineAuditQuery(result.MachineID, result.Window).Encode()
}

func machineTimelineActionHref(machineID string, event AuditEvent, window MachineTimelineWindow) string {
	values := machineTimelineAuditQuery(machineID, window)
	id := strconv.FormatInt(event.AuditID, 10)
	values.Set("audit_id", id)
	if store.IsKnownAuditAction(store.AuditAction(event.Action)) {
		values.Set("action", event.Action)
	}
	return "/audit?" + values.Encode() + "#audit-" + id
}

// MachineTimelineCSV exports the events followed by one notice per incomplete source.
func MachineTimelineCSV(result MachineTimelineResult) ReportCSVDocument {
	doc := ReportCSVDocument{
		Filename: "ai-intune-timeline-" + result.MachineID + ".csv",
		Columns: []ReportCSVColumn{
			{Key: "at", Header: "Time (UTC)"},
			{Key: "source", Header: "Source"},
			{Key: "kind", Header: "Kind"},
			{Key: "summary", Header: "What happened"},
			{Key: "detail", Header: "Detail"},
			{Key: "evidence", Header: "Evidence"},
		},
	}
	for _, entry := range result.Entries {
		doc.Rows = append(doc.Rows, []string{
			ReportCSVTime(entry.At), MachineTimelineSourceLabel(entry.Source), string(entry.Kind),
			entry.Summary, entry.Detail, entry.Href,
		})
	}
	for _, read := range result.Sources {
		if read.Complete {
			continue
		}
		doc.Rows = append(doc.Rows, []string{
			ReportCSVTime(result.Window.To), read.Label, "incomplete",
			read.NextStep, "", result.IncompleteSourceHref(read.Source),
		})
	}
	return doc
}

// MachineTimelineExportPath is where one machine's timeline export lives.
func MachineTimelineExportPath(machineID string) string {
	return "/machines/" + machineID + "/timeline.csv"
}

// MachineTimelinePath is where one machine's timeline lives.
func MachineTimelinePath(machineID string) string {
	return "/machines/" + machineID + "/timeline"
}
