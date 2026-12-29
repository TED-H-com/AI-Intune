package operator

import (
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// 報告的落地頁。
//
// 它回答的是操作員在點進任何一份報告之前真正想知道的三件事：這份報告算的是什麼、
// 它看得到多遠、能不能把列帶走。前兩件事目前只有讀過原始碼的人知道——保留期會
// 把量測清掉，而一份「最近 30 天」的報告在保留期只剩 14 天的時候，其實只看得到
// 14 天。
//
// ⚠ 這一頁不重算任何一份報告的數字。四個讀取器裡有三個是分頁的、有一個有並行
// 上限，把它們全部跑一遍只為了在落地頁印一個數字，會讓這一頁比它要導向的每一份
// 報告都慢，而且會因為別人正在讀而失敗。範圍與保留期則是直接讀那些報告自己的
// 上限與現行保留期，所以改了哪一個常數，這一頁就跟著改。
const ReportIndexSchemaVersion = 7

var ErrInvalidReportIndex = errors.New("operator: invalid report index request")

type ReportKind string

const (
	ReportChanges         ReportKind = "changes"
	ReportTickets         ReportKind = "tickets"
	ReportUsage           ReportKind = "usage"
	ReportAudit           ReportKind = "audit"
	ReportEnrollment      ReportKind = "enrollment"
	ReportSoftware        ReportKind = "software"
	ReportInstall         ReportKind = "install"
	ReportErrors          ReportKind = "errors"
	ReportUpdates         ReportKind = "updates"
	ReportProfile         ReportKind = "profile"
	ReportMachineTimeline ReportKind = "machine_timeline"
	ReportMachineData     ReportKind = "machine_data"
)

var reportOrder = []ReportKind{
	ReportChanges, ReportTickets, ReportUsage, ReportEnrollment, ReportSoftware, ReportInstall,
	ReportUpdates, ReportErrors, ReportProfile, ReportAudit, ReportMachineTimeline, ReportMachineData,
}

// ReportKinds returns the available reports in canonical order.
func ReportKinds(errorIngest bool) []ReportKind {
	var kinds []ReportKind
	for _, kind := range reportOrder {
		if kind != ReportErrors || errorIngest {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// ReportExportState 是「能不能把整份帶走」。
//
// 只有在窗裡是完整的報告才匯得出來。一份分頁讀的報告匯出的是當下那一頁，而那個
// 檔案打開之後看起來跟整份報告一模一樣——它會被當成整份報告引用。
type ReportExportState string

const (
	ReportExportWholeWindow ReportExportState = "whole_window"
	ReportExportPagedOnly   ReportExportState = "paged_only"
)

// ReportScope 是這份報告一次講幾台機器。機隊層的報告在落地頁就點得進去；單機
// 的報告要先挑一台，所以它的匯出連結只存在於那一台的頁面上。
type ReportScope string

const (
	ReportScopeFleet   ReportScope = "fleet"
	ReportScopeMachine ReportScope = "machine"
)

// ReportScopeSentence says what the operator has to pick before reading.
func ReportScopeSentence(scope ReportScope) string {
	switch scope {
	case ReportScopeFleet:
		return "One report for the whole fleet."
	case ReportScopeMachine:
		return "One report per device; choose a device first."
	default:
		return ""
	}
}

// ReportExportSentence is what the operator is told about taking rows away.
//
// ⚠ 它同時看範圍與對象。一份不是期間的報告匯不出「這個範圍裡的全部」，而單機的
// 報告不只有時間軸一份——把某一份報告的形狀寫進共用句子，下一份就會在落地頁上
// 被講成它不是的東西。
func ReportExportSentence(state ReportExportState, scope ReportScope, rangeValue ReportRange) string {
	switch state {
	case ReportExportWholeWindow:
		whole := "Exports everything in the range"
		if rangeValue.Instant {
			whole = "Exports everything the Hub holds now"
		}
		if scope == ReportScopeMachine {
			return whole + ", for that device only."
		}
		return whole + "."
	case ReportExportPagedOnly:
		return "Read one page at a time; no full export."
	default:
		return ""
	}
}

// ReportRange 是這份報告一次看得了多長。DefaultDays 為 0 表示範圍由操作員自己
// 指定，沒有預設的天數；Instant 表示它根本不是一段期間。
type ReportRange struct {
	DefaultDays int  `json:"default_days,omitempty"`
	MaxDays     int  `json:"max_days,omitempty"`
	Instant     bool `json:"instant,omitempty"`
}

// ReportRangeSentence describes the range in one line.
func ReportRangeSentence(value ReportRange) string {
	if value.Instant {
		return "Not a period: everything the Hub holds now."
	}
	if value.DefaultDays == 0 {
		return "You choose the range."
	}
	return fmt.Sprintf("%s by default, up to %s.", reportCount(value.DefaultDays, "day"), reportCount(value.MaxDays, "day"))
}

// reportCount writes a count with its noun, singular for one: "1 device",
// "3 devices". Every noun the reports count takes a plain s.
func reportCount(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// ReportHorizonKind 是「看得回去多遠」的三種答案。
//
// ⚠ 第三種不是偷懶。資料揭露面一次講十三類資料，每一類的保留期都不一樣；挑其中
// 一個數字印在落地頁上，對另外十二類都是假的。
type ReportHorizonKind string

const (
	// ReportHorizonUnbounded：這份報告讀的列沒有任何一條保留期在清。
	ReportHorizonUnbounded ReportHorizonKind = "unbounded"
	// ReportHorizonRetention：保留期會把它讀的列清掉，Days 是現行保留期算出來的。
	ReportHorizonRetention ReportHorizonKind = "retention"
	// ReportHorizonPerCategory：這份報告自己逐類講出各自的保留期。
	ReportHorizonPerCategory ReportHorizonKind = "per_category"
	// ReportHorizonNewestKept：這份報告只讀每一組最新的那一筆，而保留期永遠留著
	// 那一筆。
	//
	// ⚠ 它跟 unbounded 不一樣，而那個差別要講出來：unbounded 是「這張表根本沒有
	// 人在清」，newest_kept 是「這張表天天在清，但它讀的那一列被保護著」。說成
	// unbounded 會讓人以為翻得到版號的歷史；說成 retention 則會印出一個對這份報告
	// 完全不適用的天數。
	ReportHorizonNewestKept ReportHorizonKind = "newest_kept"
)

// ReportHorizon 是這份報告的列還在不在。
type ReportHorizon struct {
	Kind ReportHorizonKind `json:"kind"`
	Days int               `json:"days,omitempty"`
}

// ReportHorizonSentence says how far back this report can still see.
func ReportHorizonSentence(value ReportHorizon) string {
	switch value.Kind {
	case ReportHorizonUnbounded:
		return "Complete since the Hub's first day."
	case ReportHorizonRetention:
		return fmt.Sprintf("Covers up to the last %s.", reportCount(value.Days, "day"))
	case ReportHorizonPerCategory:
		return "Differs by data category; the report states each one."
	case ReportHorizonNewestKept:
		return "Reads each device's newest row. Retention always keeps that row."
	default:
		return ""
	}
}

type ReportEntry struct {
	Kind     ReportKind  `json:"kind"`
	Title    string      `json:"title"`
	Question string      `json:"question"`
	Evidence string      `json:"evidence"`
	Scope    ReportScope `json:"scope"`
	Path     string      `json:"path"`

	Range           ReportRange   `json:"range"`
	RangeSentence   string        `json:"range_sentence"`
	Horizon         ReportHorizon `json:"horizon"`
	HorizonSentence string        `json:"horizon_sentence"`

	ScopeSentence string `json:"scope_sentence"`

	Export         ReportExportState `json:"export"`
	ExportPath     string            `json:"export_path,omitempty"`
	ExportSentence string            `json:"export_sentence"`
}

type ReportIndex struct {
	SchemaVersion int           `json:"schema_version"`
	EvaluatedAt   time.Time     `json:"evaluated_at"`
	Total         int           `json:"total"`
	Exportable    int           `json:"exportable"`
	Entries       []ReportEntry `json:"entries"`
}

type reportShape struct {
	title, question, evidence, path string
	scope                           ReportScope
	rangeValue                      ReportRange
	// retained 指向保留期政策裡真正管著這份報告的那一個期限。nil 表示這份報告
	// 讀的列沒有任何一條保留期在清。
	retained func(store.RetentionPolicy) time.Duration
	// perCategory 表示這份報告讀的列分屬好幾種保留期，由它自己逐類講。
	perCategory bool
	// newestKept 表示這份報告只讀每一組最新的那一筆，而 pruneJobs 永遠留著那一筆。
	newestKept bool
	exportPath string
	// exportable 讓單機的報告也宣告得了「整份匯得出來」，即使那個連結要先挑一台
	// 機器才生得出來。
	exportable bool
}

var reportShapes = map[ReportKind]reportShape{
	ReportChanges: {
		title:    "Changes",
		question: "What changed on which devices during this period.",
		evidence: "Every measurement the Hub received, plus its own state judgements and roster changes.",
		scope:    ReportScopeFleet,
		path:     "/reports/changes",
		rangeValue: ReportRange{
			DefaultDays: int(DefaultChangeWindow / (24 * time.Hour)),
			MaxDays:     int(MaxChangeWindow / (24 * time.Hour)),
		},
		retained: func(policy store.RetentionPolicy) time.Duration { return policy.Observations },
	},
	ReportTickets: {
		title:      "Ticket usage",
		question:   "How many turns each provider ran, and how many failed, during this period.",
		evidence:   "Ticket occupancy observations reported by agents, totaled by provider.",
		scope:      ReportScopeFleet,
		path:       "/reports/tickets",
		rangeValue: ReportRange{DefaultDays: DefaultTicketReadDays, MaxDays: MaxTicketReadDays},
		retained:   func(policy store.RetentionPolicy) time.Duration { return policy.Occupancy },
		exportPath: "/reports/tickets.csv",
	},
	ReportUsage: {
		title:      "AI usage",
		question:   "How many tokens Claude Code and OpenClaw used on each machine, by day.",
		evidence:   "Claude Code usage collected by agents and OpenClaw scheduled runs, totaled by machine.",
		scope:      ReportScopeFleet,
		path:       "/reports/usage",
		rangeValue: ReportRange{DefaultDays: DefaultUsageReportDays, MaxDays: MaxUsageReportDays},
		retained:   func(policy store.RetentionPolicy) time.Duration { return min(store.UsageRetention, policy.Occupancy) },
		exportPath: "/reports/usage.csv",
	},
	ReportEnrollment: {
		title:    "Enrollment",
		question: "Whether the devices you planned to manage have arrived.",
		evidence: "When each device joined the registry, its ticket status and whether it has checked in.",
		scope:    ReportScopeFleet,
		path:     "/reports/enrollment",
		// 名冊不按時間清，所以這份報告看得到第一天；它問的也不是一段期間，
		// 而是「現在名冊上這些列各自走到哪一步」。
		rangeValue: ReportRange{Instant: true},
		exportPath: "/reports/enrollment.csv",
	},
	ReportSoftware: {
		title:    "Software inventory",
		question: "What is installed across the fleet, which version each device has, which devices lack it, and whether that version comes from the running copy.",
		evidence: "Each device's latest tool observation, plus the roster devices that have never reported.",
		scope:    ReportScopeFleet,
		path:     "/reports/software",
		// 它問的不是一段期間，而是「現在機隊上有什麼」。
		rangeValue: ReportRange{Instant: true},
		newestKept: true,
		exportPath: "/reports/software.csv",
	},
	ReportInstall: {
		title:    "Per-device installation status",
		question: "Whether what you assigned matches what the Hub sees, and whether the seen version comes from the running copy.",
		evidence: "Each device's last installation intent, compared with its latest tool observation.",
		scope:    ReportScopeFleet,
		path:     "/reports/install",
		// 它問的不是一段期間，而是「現在指派的跟看到的對不對得上」。
		rangeValue: ReportRange{Instant: true},
		// ⚠ 意圖那一半（desired_state）沒有保留期在清，觀測那一半只讀最新一筆。
		// 兩半之中受限的是觀測，所以這份報告的極限跟軟體清查同一句。
		newestKept: true,
		exportPath: "/reports/install.csv",
	},
	ReportErrors: {
		title:      "Error records",
		question:   "Which errors recur most often and which devices are affected?",
		evidence:   "Stored records, occurrences and counts of records the Hub did not store.",
		scope:      ReportScopeFleet,
		path:       "/reports/errors",
		rangeValue: ReportRange{DefaultDays: 1, MaxDays: 30},
		retained:   func(store.RetentionPolicy) time.Duration { return 30 * 24 * time.Hour },
	},
	ReportUpdates: {
		title:    "Update status",
		question: "Which OpenClaw version each device's ring asks for, which one it runs, where its last deployment stands and what holds it back.",
		evidence: "Each device's ring, its last OpenClaw install intent, its newest running-version report and its place in the newest OpenClaw deployment.",
		scope:    ReportScopeFleet,
		path:     "/reports/updates",
		// Not a period: where each device stands now.
		rangeValue: ReportRange{Instant: true},
		// The running version is the newest observation, which retention keeps.
		newestKept: true,
		exportPath: "/reports/updates.csv",
	},
	ReportProfile: {
		title:    "Published and assigned",
		question: "What happened after a profile was published.",
		evidence: "Every published profile revision, compared with which devices wear it now and whether this Hub assigned and saw the versions it names.",
		scope:    ReportScopeFleet,
		path:     "/reports/profile",
		// 它問的不是一段期間，而是「現在發佈的那幾版各自走到哪一步」。
		rangeValue: ReportRange{Instant: true},
		// ⚠ 目錄與指派那兩半（machine_profiles、machine_profile_assignments、
		// desired_state）都沒有保留期在清，受限的只有觀測那一側，而它只讀最新一筆。
		newestKept: true,
		exportPath: "/reports/profile.csv",
	},
	ReportAudit: {
		title:    "Audit log",
		question: "Who did what to what, when, and through which path.",
		evidence: "Every request that crossed the operator boundary, accepted or refused.",
		scope:    ReportScopeFleet,
		path:     "/audit",
	},
	ReportMachineTimeline: {
		title:      "Device event timeline",
		question:   "What happened on one device, in order, during this period.",
		evidence:   "Roster, health judgements, jobs and operator actions on one timeline.",
		scope:      ReportScopeMachine,
		path:       "/machines",
		rangeValue: ReportRange{DefaultDays: DefaultMachineTimelineDays, MaxDays: MaxMachineTimelineDays},
		exportable: true,
	},
	ReportMachineData: {
		title:       "Data kept for a device",
		question:    "What data the Hub keeps for a device, for how long, and what remains after retirement.",
		evidence:    "Every table that stores a device ID, with row counts and the oldest and newest row per category.",
		scope:       ReportScopeMachine,
		path:        "/tenant/data",
		rangeValue:  ReportRange{Instant: true},
		perCategory: true,
		exportable:  true,
	},
}

// ReportIndexFor describes every report this Hub can produce.
func ReportIndexFor(policy store.RetentionPolicy, evaluatedAt time.Time, errorIngest bool) (ReportIndex, error) {
	if evaluatedAt.IsZero() {
		return ReportIndex{}, fmt.Errorf("%w: evaluated_at is required", ErrInvalidReportIndex)
	}
	if err := policy.Validate(); err != nil {
		return ReportIndex{}, fmt.Errorf("%w: %v", ErrInvalidReportIndex, err)
	}
	kinds := ReportKinds(errorIngest)
	index := ReportIndex{
		SchemaVersion: ReportIndexSchemaVersion,
		EvaluatedAt:   evaluatedAt.UTC(),
		Total:         len(kinds),
	}
	for _, kind := range kinds {
		shape := reportShapes[kind]
		entry := ReportEntry{
			Kind: kind, Title: shape.title, Question: shape.question,
			Evidence: shape.evidence, Scope: shape.scope, Path: shape.path,
			Range: shape.rangeValue, Export: ReportExportPagedOnly, ExportPath: shape.exportPath,
		}
		entry.Horizon = ReportHorizon{Kind: ReportHorizonUnbounded}
		switch {
		case shape.retained != nil:
			entry.Horizon = ReportHorizon{
				Kind: ReportHorizonRetention,
				Days: reportHorizonDays(shape.retained(policy), shape.rangeValue),
			}
		case shape.perCategory:
			entry.Horizon = ReportHorizon{Kind: ReportHorizonPerCategory}
		case shape.newestKept:
			entry.Horizon = ReportHorizon{Kind: ReportHorizonNewestKept}
		}
		if shape.exportPath != "" || shape.exportable {
			entry.Export = ReportExportWholeWindow
			index.Exportable++
		}
		entry.ScopeSentence = ReportScopeSentence(entry.Scope)
		entry.RangeSentence = ReportRangeSentence(entry.Range)
		entry.HorizonSentence = ReportHorizonSentence(entry.Horizon)
		entry.ExportSentence = ReportExportSentence(entry.Export, entry.Scope, entry.Range)
		index.Entries = append(index.Entries, entry)
	}
	return index, nil
}

// reportHorizonDays is the smaller of what the ledger still holds and what this
// report will read in one go. Printing the retention horizon alone would
// promise a year of tickets from a report that never asks for more than a
// month.
func reportHorizonDays(retained time.Duration, rangeValue ReportRange) int {
	days := int(retained / (24 * time.Hour))
	if rangeValue.MaxDays > 0 && rangeValue.MaxDays < days {
		return rangeValue.MaxDays
	}
	return days
}

// ReportIndexFor is also reachable through the service so every surface reaches
// the report catalogue the same way it reaches everything else.
func (s *Service) ReportIndex(policy store.RetentionPolicy, evaluatedAt time.Time) (ReportIndex, error) {
	return ReportIndexFor(policy, evaluatedAt, s.errorIngestEnabled)
}
