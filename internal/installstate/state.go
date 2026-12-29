// Package installstate compares software assignments with device observations.
package installstate

import (
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// State 是一台機器對一個資源、畫面上那一格的全部。
//
// ⚠ 十種互斥且窮盡，而且全部是正面陳述——沒有一個是「不是 X」。最重要的是後面四種
// 要分開：「指派了但這台說它沒有」「指派了但這台的回報裡沒有這個東西」「指派了但這
// 台從來沒回報過」「從來沒有被指派過」，下一步完全不同。把它們併成一個「沒有」，等
// 於讓沉默看起來像一個已知的答案。
type State string

const (
	// Matches：指派的版號跟看到的一樣。
	Matches State = "matches"
	// AssignedNewer：指派的版號比看到的新。
	AssignedNewer State = "assigned_newer"
	// AssignedOlder：指派的版號比看到的舊。
	AssignedOlder State = "assigned_older"
	// Incomparable：兩邊都有版號，但比不出先後。
	Incomparable State = "incomparable"
	// AssignedNoVersion：指派的那一筆沒有講版號。
	AssignedNoVersion State = "assigned_no_version"
	// ObservedNoVersion：這台上有這個東西，但問不到它的版號。
	ObservedNoVersion State = "observed_no_version"
	// Absent：指派過，而這台回報說它上面沒有。
	Absent State = "absent"
	// Unobserved：指派過，這台有在回報，但回報裡沒有這個東西。
	Unobserved State = "unobserved"
	// Unreported：指派過，但這台從來沒回報過任何東西。
	Unreported State = "unreported"
	// RemovalPending: the Hub last asked this device to remove
	// AI-Intune's copy, and its own measurement has not yet shown it gone.
	RemovalPending State = "removal_pending"
	// Removed: the Hub last asked this device to remove AI-Intune's copy,
	// and its own measurement no longer finds it. The removal job's evidence
	// alone never makes a cell removed.
	Removed State = "removed"
	// Unassigned：從來沒有被指派過這個東西。
	Unassigned State = "unassigned"
)

// RowState returns the install report state and whether a CLI tool was
// observed present. Zero values mean no intent, tool or managed measurement.
// anyTools distinguishes a missing subject from a device with no tool reports.
func RowState(intent Intent, tool model.CLITool, anyTools bool, managed model.ManagedPackage) (State, bool) {
	if intent.Kind == "" {
		return Unassigned, false
	}
	if intent.Kind == model.PackageRemovalJobKind {
		// A removal is confirmed only by the Agent's later measurement of the
		// managed root, never by the removal job's own evidence.
		if managed.PackageID != "" && managed.Error == "" && !managed.Present {
			return Removed, false
		}
		return RemovalPending, false
	}
	// ⚠ 觀測用 resource_id 對 cli_tool 的 subject。對不到就是「看不到這個東西」，
	// 不准退而求其次去猜別的 subject——猜出來的那一格會讓人以為 Hub 看得到它。
	switch {
	case tool.Name == "" && !anyTools:
		return Unreported, false
	case tool.Name == "":
		return Unobserved, false
	case !tool.Present:
		return Absent, false
	}
	observed, _ := ObservedVersion(tool)
	return Compare(intent.Version, observed), true
}

// ObservedVersion returns the version and whether it came from package.json.
func ObservedVersion(tool model.CLITool) (version string, fromDisk bool) {
	if tool.VersionReported == "" && tool.VersionPackageJSON != "" {
		// 檔案上讀到的算數，但要說清楚它不是它本人講的。
		return tool.VersionPackageJSON, true
	}
	return tool.VersionReported, false
}

// Compare 是「指派的是 X、看到的是 Y」那一句話的全部。
//
// ⚠ 兩邊都要有版號才比。指派沒講版號是一種狀態，看到的沒有版號是另一種——都不准
// 拿另一邊補上去。版號怎麼比走的是軟體清查那一份 CompareVersions：字串比
// 大小會說 1.0.3 比 1.0.13 新，然後叫人把一台其實比較新的機器降級。
func Compare(assigned, observed string) State {
	if assigned == "" {
		return AssignedNoVersion
	}
	if observed == "" {
		return ObservedNoVersion
	}
	cmp, ok := CompareVersions(assigned, observed)
	switch {
	case !ok:
		return Incomparable
	case cmp > 0:
		return AssignedNewer
	case cmp < 0:
		return AssignedOlder
	}
	return Matches
}

// CompareVersions 比兩個點分數字版號，回 (-1/0/+1, 比得出來嗎)。
//
// ⚠⚠ 不可以用字串比大小。實測 samplehub1 的 grok 自報 1.0.3、sampleagent2 是 1.0.13——
// 字串比會說 1.0.3 比較新，於是畫面會叫人把 sampleagent2 那台**降級**。openclaw 用日期
// 版號（2026.6.10、2026.5.20），同一套數字比法剛好也對。
//
// ⚠⚠ 比不出來就回 false，不准挑一個順序。這裡是整份報告唯一「憑空生出一個答案」
// 的機會，而一個猜出來的「落後」會讓人動手改一台其實沒問題的機器。
func CompareVersions(a, b string) (int, bool) {
	as, aok := softwareVersionParts(a)
	bs, bok := softwareVersionParts(b)
	if !aok || !bok {
		return 0, false
	}
	for i := 0; i < len(as) || i < len(bs); i++ {
		// ⚠ 段數不同時把缺的當 0：2.1 跟 2.1.0 是同一版。
		x, y := 0, 0
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x != y {
			if x < y {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// softwareVersionParts 把 "2.1.258" 拆成 [2 1 258]。有任何一段不是純數字就不算數。
//
// ⚠ 刻意嚴格。"1.0.3-beta" 這種東西**不要**去猜它跟 1.0.3 誰新——那正是上游會拿來
// 表達「這是 pre-release」的方式，而這個 Hub 沒有規則可以判。
func softwareVersionParts(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, false
	}
	segments := strings.Split(v, ".")
	out := make([]int, 0, len(segments))
	for _, segment := range segments {
		n, err := strconv.Atoi(segment)
		if err != nil || n < 0 || strconv.Itoa(n) != segment {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}
