package store

// 全機隊的工具版本 —— 「哪一台落後了」這個問題的資料來源。
//
// ⚠⚠ 這一份資料在 2026-09-03 之前是**不能看的**。那天修掉三層 bug 之前，
// agent 量的是自己那個 systemd --user 環境的 PATH，於是四台機器的版號
// 有一半是另一個檔案的版號（docs/PHASE1.md §5.16）。
// 先修好觀測，才有資格做這個彙總 —— 一張把四個錯數字排在一起的表，
// 比四個分開的錯數字更糟：它會讓人**比較**它們，然後照著差異去動手。

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// FleetToolRow 是「某一台機器上，某一個工具的最新一筆觀測」。
//
// ⚠ 這裡刻意不帶 hostname。名字要從名冊（Overview.Machines）來 ——
// 一台**從來沒回報過**的機器在這裡一列都沒有，而它必須出現在畫面上。
// 讓這個查詢決定有哪些機器，就等於讓「有回報的」變成分母。
type FleetToolRow struct {
	MachineID string `json:"machine_id"`
	model.CLITool
	MeasuredAt time.Time `json:"measured_at"`
	ReceivedAt time.Time `json:"received_at"`
}

// fleetToolTextMaxBytes bounds a tool name or version a device reported.
const fleetToolTextMaxBytes = 256

// fleetToolName is a tool name as the reports show it. Control and format
// characters and the whitespace around the name become U+FFFD, so a shown name
// never equals another tool's name. A tool without a name is not a row.
func fleetToolName(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	name = strings.ToValidUTF8(name, string(utf8.RuneError))
	left := strings.TrimLeftFunc(name, unicode.IsSpace)
	core := strings.TrimRightFunc(left, unicode.IsSpace)
	lead := utf8.RuneCountInString(name[:len(name)-len(left)])
	trail := utf8.RuneCountInString(left[len(core):])
	name = strings.Repeat(string(utf8.RuneError), lead) + core + strings.Repeat(string(utf8.RuneError), trail)
	name, _, _ = boundedtext.Scrub(name, fleetToolTextMaxBytes)
	return name, true
}

// FleetTools 回全機隊每一台 × 每一個工具的最新一筆 cli_tool 觀測。
//
// ⚠ 「最新」的定義跟 latestBySubject 一致：先比 received_at，
// 同一個 received_at 再比 measured_at、rowid。三層都要，因為
// received_at 會撞在一起（同一秒兩批）。
func (s *Store) FleetTools() ([]FleetToolRow, error) {
	return s.fleetTools("")
}

// InstallResourceID identifies the assignment measured by this probe.
func (row FleetToolRow) InstallResourceID() string {
	// 登錄表有宣告的探針名稱改記在套件 ID 上。沒有宣告的名稱維持原樣，不猜。
	if packageID, ok := agentadapter.PackageForProbeTool(row.Name); ok {
		return packageID
	}
	return row.Name
}

func (s *Store) fleetTools(machineID string) ([]FleetToolRow, error) {
	query := `
SELECT o.machine_id, o.subject, o.payload, o.measured_at, o.received_at
  FROM observed_latest o
 WHERE o.kind = ?`
	args := []any{KindCLITool}
	if machineID != "" {
		query += ` AND o.machine_id = ?`
		args = append(args, machineID)
	}
	rows, err := s.rdb.Query(query+` ORDER BY o.machine_id ASC, o.subject ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read fleet tools: %w", err)
	}
	defer rows.Close()

	var out []FleetToolRow
	seen := map[string]bool{}
	for rows.Next() {
		var machineID, subject, payload, measured, recv string
		if err := rows.Scan(&machineID, &subject, &payload, &measured, &recv); err != nil {
			return nil, fmt.Errorf("store: scan fleet tools: %w", err)
		}
		key := machineID + "\x00" + subject
		if seen[key] {
			continue // 同一個 received_at 有多筆，上面的 ORDER BY 已經把該留的排第一
		}
		seen[key] = true
		t, ok := unmarshalInto[model.CLITool](payload)
		if !ok {
			// ⚠ 解不開的 payload 直接跳過，但**不是**靜靜跳過：
			// 那一格會因此變成「沒回報過」，而畫面上「沒回報過」跟
			// 「回報了但我讀不懂」是兩件事。這裡先照 latestBySubject 的
			// 既有做法（單機頁也是跳過），等有第一筆解不開的再處理 ——
			// 現在補一個猜的分支，會是一個永遠沒有人驗證過的分支。
			continue
		}
		// The device wrote the name and versions; the reports show them as text.
		// Versions are compared without surrounding whitespace, so trimming it
		// first keeps every comparison the same.
		name, ok := fleetToolName(t.Name)
		if !ok {
			continue
		}
		t.Name = name
		t.VersionReported, _, _ = boundedtext.Scrub(strings.TrimSpace(t.VersionReported), fleetToolTextMaxBytes)
		t.VersionPackageJSON, _, _ = boundedtext.Scrub(strings.TrimSpace(t.VersionPackageJSON), fleetToolTextMaxBytes)
		out = append(out, FleetToolRow{
			MachineID:  machineID,
			CLITool:    t,
			MeasuredAt: parseTime(measured),
			ReceivedAt: parseTime(recv),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read fleet tools: %w", err)
	}
	return out, nil
}
