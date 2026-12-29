package web

import (
	"encoding/csv"
	"html"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// softwarePageFleet 造出一台最新、一台落後、一台一筆觀測都沒有。
func softwarePageFleet(t *testing.T, st *store.Store) (newest, behind, silent string) {
	t.Helper()
	now := time.Now().UTC()
	newest = enroll(t, st, "samplehub1", now.Add(-time.Hour))
	behind = enroll(t, st, "sampleagent2", now.Add(-time.Hour))
	// ⚠ sampleagent4 刻意一筆觀測都沒有：它在分母裡，而它每一格都必須是「沒回報過」。
	silent = enroll(t, st, "sampleagent4", now.Add(-time.Hour))
	observe := func(id, version string) {
		t.Helper()
		if err := st.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-2 * time.Minute),
			CLITools: []model.CLITool{
				{Name: "claude", Present: true, OnPath: true,
					PresentEvidence: "path", VersionReported: version},
				{Name: "gemini", Present: false},
			},
		}, now.Add(-time.Minute)); err != nil {
			t.Fatalf("記觀測: %v", err)
		}
	}
	observe(newest, "2.1.195")
	observe(behind, "2.1.100")
	return newest, behind, silent
}

// softwarePageRunning 再加一台，形狀就是正式機隊 2026-09-12 的 openclaw：量版號的是人
// PATH 上那一份，活著的 process 跑的是 release 目錄底下那一份，而且 shadowed 是 false。
//
// ⚠ gemini 那一格刻意只有 running_exe=/usr/bin/node：那個欄位對 node CLI 一律是解譯器，
// 它對「跑的是哪一份」一點資訊都沒有。拿它去跟安裝路徑比，會憑一個解譯器的路徑宣布這台
// 上有第二份安裝。
func softwarePageRunning(t *testing.T, st *store.Store) (id, measured, running string) {
	t.Helper()
	now := time.Now().UTC()
	measured = "/home/example-user/.local/bin/claude"
	running = "/home/example-user/.local/share/clawctl/claude/releases/2.1.195/bin/claude"
	id = enroll(t, st, "sampleagent3", now.Add(-time.Hour))
	if err := st.RecordObservation(id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-2 * time.Minute),
		CLITools: []model.CLITool{
			{Name: "claude", Present: true, OnPath: true, PresentEvidence: "path",
				VersionReported: "2.1.195", Path: measured, RealPath: measured,
				PathSource: "login", RunningPID: 4242, RunningScript: running,
				RunningExe: "/usr/bin/node"},
			{Name: "gemini", Present: true, OnPath: true, PresentEvidence: "path",
				VersionReported: "0.9.0", Path: "/home/example-user/.local/bin/gemini",
				RealPath: "/home/example-user/.local/bin/gemini", PathSource: "login",
				RunningPID: 4243, RunningExe: "/usr/bin/node"},
		},
	}, now.Add(-time.Minute)); err != nil {
		t.Fatalf("記觀測: %v", err)
	}
	return id, measured, running
}

// ⚠⚠ 那一節排在版號不一致前面，而且要把兩個檔案都印出來。這一頁其他每一個「誰比較新」
// 都假設那個版號講的是機隊上真的在跑的東西。
func TestTheSoftwarePageLeadsWithTheVersionThatIsNotRunning(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	_, measured, running := softwarePageRunning(t, st)
	body := html.UnescapeString(getWithLanguage(t, s, "/reports/software", nil, "zh-Hant").Body.String())
	misattributed := strings.Index(body, `id="misattributed"`)
	drifted := strings.Index(body, `id="drifted"`)
	if misattributed < 0 || drifted < 0 || misattributed > drifted {
		t.Fatalf("錯歸因那一節不在版號不一致前面：misattributed=%d drifted=%d",
			misattributed, drifted)
	}
	section := body[misattributed:drifted]
	for _, want := range []string{
		"sampleagent3", "claude", measured, running,
		zhText(t, toolRuntimeText(operator.ToolRuntimeOtherFile).Title),
		zhText(t, toolRuntimeText(operator.ToolRuntimeOtherFile).NextStep),
	} {
		if !strings.Contains(section, want) {
			t.Errorf("那一節少了 %q：\n%s", want, section)
		}
	}
}

// ⚠ 一個解譯器不是第二份安裝。/usr/bin/node 被講成「正在跑的是另一個檔案」的話，畫面
// 會叫人去收掉一份不存在的安裝。
func TestTheSoftwarePageNeverCallsAnInterpreterASecondInstall(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	softwarePageRunning(t, st)
	body := html.UnescapeString(getWithLanguage(t, s, "/reports/software", nil, "zh-Hant").Body.String())
	misattributed := strings.Index(body, `id="misattributed"`)
	drifted := strings.Index(body, `id="drifted"`)
	if misattributed < 0 || drifted < 0 {
		t.Fatalf("錯歸因那一節不見了")
	}
	if section := body[misattributed:drifted]; strings.Contains(section, "/usr/bin/node") {
		t.Errorf("解譯器被算成第二份安裝：\n%s", section)
	}
	report, err := s.operator.SoftwareReport(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range report.Tools {
		if tool.Name != "gemini" {
			continue
		}
		for _, row := range tool.Rows {
			if row.DisplayName != "sampleagent3" {
				continue
			}
			if row.Runtime == nil || row.Runtime.State != operator.ToolRuntimeUnattributed {
				t.Fatalf("gemini × sampleagent3 的那一軸是 %+v", row.Runtime)
			}
			if row.Runtime.RunningFile != "" {
				t.Errorf("說不出跑的是哪一個檔案，卻給了 %q", row.Runtime.RunningFile)
			}
		}
	}
}

// ⚠⚠ 這一頁的空狀態講的是「沒有一格的版號量的是沒在跑的那一份」，不是「每一格量的
// 都是正在跑的那一份」。機隊上大多數的格子根本沒有找到在跑它的 process——後面那句話
// 會把一堆「不知道」講成「確認過了」。
func TestTheSoftwarePageDoesNotTurnSilenceIntoConfirmation(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	body := html.UnescapeString(getWithLanguage(t, s, "/reports/software", nil, "zh-Hant").Body.String())
	if !strings.Contains(body, "沒有一格的版號量的是沒在跑的那一份") {
		t.Errorf("空狀態那一句不在畫面上")
	}
	if strings.Contains(body, "每一格的版號量的都是正在跑的那一份") {
		t.Errorf("畫面把沉默講成確認過了")
	}
	report, err := s.operator.SoftwareReport(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if report.Misattributed != 0 {
		t.Fatalf("fixture 造出了錯歸因，這支測試沒有在測空狀態：%d", report.Misattributed)
	}
	for _, tool := range report.Tools {
		for _, row := range tool.Rows {
			if row.Runtime != nil && row.Runtime.State == operator.ToolRuntimeSameFile {
				t.Fatalf("%s × %s 被講成量的就是跑的", tool.Name, row.DisplayName)
			}
		}
	}
}

func TestDashboardToolVersionFootnote(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	enroll(t, st, "silent", now.Add(-time.Hour))
	var ids []string
	for stage, version := range []string{"", "1.2.3", "1.2.4"} {
		id := enroll(t, st, "device-"+strconv.Itoa(stage), now.Add(-time.Hour))
		ids = append(ids, id)
		device1 := ""
		if len(ids) > 1 {
			device1 = ids[1]
		}
		behind := `<a href="/machines/` + device1 + `#cli-tools">device-1</a>`
		if err := st.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-time.Minute),
			CLITools: []model.CLITool{{Name: "claude", Present: version != "", VersionReported: version}},
		}, now); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			lang, absent, silent string
			footnotes            []string
			behind, link, count  string
		}{
			{"en", "Not installed", "Never reported", []string{"No tool versions reported yet.", "Tool versions match.", `<p class="small footnote">claude: ` + behind + ` behind 1.2.4.</p>`},
				`<span class="st amber">1.2.3 · behind 1.2.4</span>`, `<a href="/reports/software#drifted">Software inventory →</a>`, "Tools with version differences"},
			{"zh-Hant", "沒有", "沒回報過", []string{"還沒有裝置回報工具版本。", "工具版本一致。", `<p class="small footnote">claude：` + behind + ` 落後 1.2.4。</p>`},
				`<span class="st amber">1.2.3 · 落後 1.2.4</span>`, `<a href="/reports/software#drifted">軟體清查 →</a>`, "個工具有版本差異"},
		} {
			body := getInLanguage(t, s, "/", tc.lang)
			for _, cell := range []string{tc.absent, tc.silent} {
				if !strings.Contains(body, ">"+cell+"</span>") {
					t.Errorf("%s missing cell %q", tc.lang, cell)
				}
			}
			for i, text := range tc.footnotes {
				if strings.Contains(body, text) != (stage == i) {
					t.Errorf("%s with %d versions: expected %q, presence of %q incorrect", tc.lang, stage, tc.footnotes[stage], text)
				}
			}
			for _, text := range []string{tc.behind, tc.link} {
				if strings.Contains(body, text) != (stage == 2) {
					t.Errorf("%s with %d versions: presence of %q incorrect", tc.lang, stage, text)
				}
			}
			if strings.Contains(body, tc.count) {
				t.Errorf("%s with %d versions: the drift is a count, not named tools and devices", tc.lang, stage)
			}
		}
	}
}

// Under the tool table, the dashboard names each tool on more than one
// version with the devices behind the fleet's newest version: three tools at
// most, then how many more.
func TestDashboardNamesDriftingTools(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	versions := map[string][]string{
		"sample-a": {"1.0.0", "2.0.0", "3.0", "4.0", "5.0", "2.1"},
		"sample-b": {"1.0.1", "2.0.0", "3.1", "4.1", "5.1", "2.1.0"},
		"sample-c": {"1.0.1", "2.1.0", "3.1", "", "", ""},
	}
	link := map[string]string{}
	for _, name := range []string{"sample-a", "sample-b", "sample-c"} {
		id := enroll(t, st, name, now.Add(-time.Hour))
		link[name] = `<a href="/machines/` + id + `#cli-tools">` + name + `</a>`
		var tools []model.CLITool
		for i, tool := range []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot"} {
			if version := versions[name][i]; version != "" {
				tools = append(tools, model.CLITool{Name: tool, Present: true, VersionReported: version})
			}
		}
		if err := st.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-time.Minute), CLITools: tools,
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		lang  string
		lines []string
		cell  string
	}{
		{"en", []string{
			`<p class="small footnote">alpha: ` + link["sample-a"] + ` behind 1.0.1.</p>`,
			`<p class="small footnote">bravo: ` + link["sample-a"] + `, ` + link["sample-b"] + ` behind 2.1.0.</p>`,
			`<p class="small footnote">charlie: ` + link["sample-a"] + ` behind 3.1.</p>`,
			`<p class="small footnote">+3 more</p>`,
			`<p class="small footnote"><a href="/reports/software#drifted">Software inventory →</a></p>`,
		}, `<span class="st amber">2.0.0 · behind 2.1.0</span>`},
		{"zh-Hant", []string{
			`<p class="small footnote">alpha：` + link["sample-a"] + ` 落後 1.0.1。</p>`,
			`<p class="small footnote">bravo：` + link["sample-a"] + `、` + link["sample-b"] + ` 落後 2.1.0。</p>`,
			`<p class="small footnote">charlie：` + link["sample-a"] + ` 落後 3.1。</p>`,
			`<p class="small footnote">另 3 項</p>`,
			`<p class="small footnote"><a href="/reports/software#drifted">軟體清查 →</a></p>`,
		}, `<span class="st amber">2.0.0 · 落後 2.1.0</span>`},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/", tc.lang))
		at := 0
		for _, line := range tc.lines {
			next := strings.Index(body[at:], line)
			if next < 0 {
				t.Fatalf("%s: dashboard lacks %s after the previous line", tc.lang, line)
			}
			at += next + len(line)
		}
		for _, line := range []string{"delta:", "delta：", "echo:", "echo：", "foxtrot:", "foxtrot："} {
			if strings.Contains(body, `<p class="small footnote">`+line) {
				t.Errorf("%s: dashboard names a fourth tool: %s", tc.lang, line)
			}
		}
		if strings.Count(body, tc.cell) != 2 {
			t.Errorf("%s: want two cells %s", tc.lang, tc.cell)
		}
	}
}

// A tool whose versions differ only in how they are written has no device
// behind; the dashboard counts it and links to the inventory.
func TestDashboardCountsDriftWithNoDeviceBehind(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	for name, version := range map[string]string{"sample-a": "2.1", "sample-b": "2.1.0"} {
		id := enroll(t, st, name, now.Add(-time.Hour))
		if err := st.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-time.Minute),
			CLITools: []model.CLITool{{Name: "alpha", Present: true, VersionReported: version}},
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	for lang, want := range map[string][]string{
		"en":      {`<p class="small footnote">Tools with version differences: 1.</p>`, `<a href="/reports/software#drifted">Software inventory →</a>`},
		"zh-Hant": {`<p class="small footnote">1 個工具有版本差異。</p>`, `<a href="/reports/software#drifted">軟體清查 →</a>`},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/", lang))
		for _, text := range want {
			if !strings.Contains(body, text) {
				t.Errorf("%s: dashboard lacks %s", lang, text)
			}
		}
		if strings.Contains(body, "+1 more") || strings.Contains(body, "另 1 項") {
			t.Errorf("%s: dashboard counts more tools than it names", lang)
		}
	}
}

// ⚠⚠ 總覽是最多人看的那一頁。一張「工具版本一致」的表講的是一批沒有人在跑的檔案時，
// 那一頁就變成了一個讓人放心的謊。
func TestTheDashboardDoesNotCallTheFleetConsistentWhenTheVersionIsNotRunning(t *testing.T) {
	s, st := newServer(t)
	softwarePageRunning(t, st)
	report, err := s.operator.SoftwareReport(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if report.Drifted != 0 || report.Misattributed == 0 {
		t.Fatalf("fixture 要的是「版號一致但有錯歸因」：drifted=%d misattributed=%d",
			report.Drifted, report.Misattributed)
	}
	body := html.UnescapeString(getInLanguage(t, s, "/", "zh-Hant"))
	if !strings.Contains(body, "版號不是跑的那一份") {
		t.Errorf("總覽上那張表沒有標出那一格")
	}
	if !strings.Contains(body, strconv.Itoa(report.Misattributed)+" 格的版號量的是沒在跑的那一份") {
		t.Errorf("總覽的結論那一句沒有講出那幾格")
	}
}

func TestTheSoftwarePageLeadsWithTheToolsThatDisagree(t *testing.T) {
	s, st := newServer(t)
	_, behind, _ := softwarePageFleet(t, st)
	rec := getWithLanguage(t, s, "/reports/software", nil, "zh-Hant")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := html.UnescapeString(rec.Body.String())
	drifted := strings.Index(body, `id="drifted"`)
	missing := strings.Index(body, `id="missing"`)
	matrix := strings.Index(body, `id="matrix"`)
	if drifted < 0 || missing < 0 || matrix < 0 || drifted > missing || missing > matrix {
		t.Fatalf("三節的順序不對：drifted=%d missing=%d matrix=%d", drifted, missing, matrix)
	}
	section := body[drifted:missing]
	if !strings.Contains(section, "claude") {
		t.Errorf("版號不一致的工具不在那一節裡：\n%s", section)
	}
	// gemini 三台都沒裝，版號沒有不一致，不該混進這一節。
	if strings.Contains(section, "gemini") {
		t.Error("每一台都沒裝的工具被列進「版號不一致」")
	}
	// 反過來也要成立：「還沒回報過」那一節講的是沉默，不是版號差距。
	if silence := body[missing:matrix]; !strings.Contains(silence, "gemini") {
		t.Errorf("有機器沒回報過的工具不在「還沒回報過」那一節：\n%s", silence)
	}
	if !strings.Contains(body, "/machines/"+behind) {
		t.Error("落後的機器沒有連到它自己那一頁")
	}
}

// ⚠⚠ 這一頁沒有上游的版本來源。那句限制必須在畫面上，不是只在程式碼的註解裡：
// 一張全綠的表沒有那句話會被讀成「都是最新的」。
func TestTheSoftwarePageSaysWhatItCannotKnow(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	body := html.UnescapeString(getWithLanguage(t, s, "/reports/software", nil, "zh-Hant").Body.String())
	if !strings.Contains(body, mustText(t, navigationLocaleTraditionalChinese, "reports.software.caveat")) {
		t.Errorf("這一頁沒有講出它講得出口的極限：\n%s", body)
	}
	dashboard := html.UnescapeString(getInLanguage(t, s, "/", "zh-Hant"))
	if !strings.Contains(dashboard, mustText(t, navigationLocaleTraditionalChinese, "reports.software.caveat")) {
		t.Errorf("總覽上那張表沒有帶著同一句限制：\n%s", dashboard)
	}
}

// ⚠ 「沒回報過」跟「這台上沒有」下一步完全不同，畫面上要看得出是兩件事。
func TestTheSoftwarePageKeepsSilenceApartFromAbsence(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	body := html.UnescapeString(getWithLanguage(t, s, "/reports/software", nil, "zh-Hant").Body.String())
	for _, want := range []string{
		zhText(t, softwareStateText(operator.SoftwareUnreported).Title),
		zhText(t, softwareStateText(operator.SoftwareAbsent).Title),
		zhText(t, softwareStateText(operator.SoftwareUnreported).NextStep),
		zhText(t, softwareStateText(operator.SoftwareAbsent).NextStep),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("畫面上沒有 %q：\n%s", want, body)
		}
	}
	if !strings.Contains(body, "「沒回報過」跟「這台上沒有」是兩件事") {
		t.Error("這一頁沒有講出沉默與「沒有」的差別")
	}
}

// 摘要卡上的數字必須跟下面的表數得出來的一樣。
func TestTheSoftwareSummaryMatchesTheRowsBelowIt(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	body := html.UnescapeString(getWithLanguage(t, s, "/reports/software", nil, "zh-Hant").Body.String())
	report, err := s.operator.SoftwareReport(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if report.Machines == 0 || report.Drifted == 0 || report.Reporting == report.Machines {
		t.Fatalf("fixture 沒有造出該有的狀態：%+v", report)
	}
	if !strings.Contains(body, metricValue(report.Machines)) {
		t.Errorf("摘要卡上沒有分母 %d", report.Machines)
	}
	if want := metricValue(report.Drifted); !strings.Contains(body, want) {
		t.Errorf("摘要卡上沒有版號不一致的工具數 %d", report.Drifted)
	}
	if want := strconv.Itoa(report.Reporting) + " / " + strconv.Itoa(report.Machines); !strings.Contains(body, want) {
		t.Errorf("摘要卡上沒有 %q", want)
	}
	for _, tool := range report.Tools {
		for _, row := range tool.Rows {
			if !strings.Contains(body, row.DisplayName) {
				t.Errorf("%s 這個工具的表上少了 %s", tool.Name, row.DisplayName)
			}
		}
	}
}

// ⚠⚠ 總覽上那張表跟這一頁讀的必須是同一份報告。兩邊各算一次的話，漂掉的樣子是
// 同一台機器在兩頁上有兩個版本答案，而那種分岔沒有人會發現。
func TestTheDashboardMatrixAndTheReportAgreeOnEveryCell(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	softwarePageRunning(t, st)
	report, err := s.operator.SoftwareReport(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	matrix := s.softwareMatrix(time.Now().UTC())
	if len(matrix.Rows) != len(report.Tools) {
		t.Fatalf("總覽列了 %d 個工具，報告有 %d 個", len(matrix.Rows), len(report.Tools))
	}
	if len(matrix.Columns) != report.Machines {
		t.Fatalf("總覽有 %d 欄，分母是 %d 台", len(matrix.Columns), report.Machines)
	}
	if matrix.Misattributed != report.Misattributed || matrix.Misattributed == 0 {
		t.Fatalf("總覽說 %d 格錯歸因，報告說 %d 格", matrix.Misattributed, report.Misattributed)
	}
	for i, row := range matrix.Rows {
		tool := report.Tools[i]
		if row.Name != tool.Name || row.Newest != tool.Newest || row.Spread != tool.Spread {
			t.Errorf("第 %d 列：總覽說 %+v，報告說 %s/%s/%d",
				i, row, tool.Name, tool.Newest, tool.Spread)
		}
		if len(row.Cells) != len(matrix.Columns) {
			t.Fatalf("%s 有 %d 格，表頭有 %d 欄", row.Name, len(row.Cells), len(matrix.Columns))
		}
		for j, cell := range row.Cells {
			// ⚠ 第 j 格永遠是表頭第 j 欄那一台。一張對不上欄位的表等於沒有。
			if cell.DisplayName != matrix.Columns[j].DisplayName || cell.MachineID != matrix.Columns[j].MachineID {
				t.Errorf("%s 第 %d 格是 %s/%s，表頭那一欄是 %s/%s",
					row.Name, j, cell.DisplayName, cell.MachineID, matrix.Columns[j].DisplayName, matrix.Columns[j].MachineID)
			}
			if cell.State != tool.Rows[j].State || cell.Version != tool.Rows[j].Version {
				t.Errorf("%s/%s：總覽 %s %q，報告 %s %q", row.Name, cell.DisplayName,
					cell.State, cell.Version, tool.Rows[j].State, tool.Rows[j].Version)
			}
			// ⚠ 第二軸也要對得上。總覽上少標一格「版號不是跑的那一份」，等於那一頁
			// 上有一個版號替另一份安裝發言。
			if softwareCellRuntime(cell) != softwareCellRuntime(tool.Rows[j]) {
				t.Errorf("%s/%s：總覽那一軸是 %q，報告是 %q", row.Name, cell.DisplayName,
					softwareCellRuntime(cell), softwareCellRuntime(tool.Rows[j]))
			}
		}
	}
}

// softwareCellRuntime 把一格的第二軸壓成一個可以比的字串。沒有那一軸跟落在某一種
// 狀態上是兩件事，所以留白有自己的寫法。
func softwareCellRuntime(row operator.SoftwareRow) string {
	if row.Runtime == nil {
		return "（沒有這一軸）"
	}
	return string(row.Runtime.State) + " " + row.Runtime.MeasuredFile + " " + row.Runtime.RunningFile
}

func TestTheSoftwareCSVExportsOneRowPerMachinePerTool(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	rec := webRequest(t, s, "/reports/software.csv")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("content-type=%q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "software") {
		t.Errorf("content-disposition=%q", got)
	}
	rows, err := csv.NewReader(strings.NewReader(
		strings.TrimPrefix(rec.Body.String(), "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.operator.SoftwareReport(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	cells := 0
	for _, tool := range report.Tools {
		cells += len(tool.Rows)
	}
	if cells == 0 {
		t.Fatal("fixture 一格都沒有，這支測試沒有在測東西")
	}
	if len(rows) != cells+1 {
		t.Fatalf("CSV %d 列（含表頭），畫面上有 %d 格", len(rows), cells)
	}
	// ⚠⚠ 最後一欄是那句限制，而且每一列都帶著它。一列「比機隊裡最新的舊」離開
	// Hub 之後，讀它的人會以為那是「該升級了」——而這個 Hub 沒有上游版本來源，
	// 從來沒有資格講那句話。
	if rows[0][0] != "Tool" || rows[0][len(rows[0])-1] != "Limits of this report" {
		t.Fatalf("表頭=%v", rows[0])
	}
	for index, row := range rows[1:] {
		if row[len(row)-1] != operator.SoftwareReportCaveat {
			t.Fatalf("第 %d 列沒有帶那句限制：%v", index+1, row)
		}
	}
	// 匯出的檔案要答得出「哪一台落後」——把版本分佈壓成一格就答不出來了。
	found := false
	for _, row := range rows[1:] {
		if row[0] == "claude" && row[1] == "sampleagent2" {
			found = true
			if row[4] != "2.1.100" {
				t.Errorf("sampleagent2 那一列的版號是 %q", row[4])
			}
			if row[3] != operator.SoftwareStateTitle(operator.SoftwareBehind) {
				t.Errorf("sampleagent2 那一列是 %q，該是落後", row[3])
			}
		}
	}
	if !found {
		t.Errorf("CSV 裡沒有 claude × sampleagent2 那一列：%v", rows)
	}
}

// ⚠⚠ 匯出的那一列要自己講得出「這個版號是從哪一個檔案量的」。一份只有版號的 CSV 離開
// Hub 之後，讀它的人沒有辦法知道那個版號講的是機隊上在跑的那一份，還是旁邊那一份。
func TestTheSoftwareCSVSaysWhichFileEachVersionCameFrom(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	_, measured, running := softwarePageRunning(t, st)
	rec := webRequest(t, s, "/reports/software.csv")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(
		strings.TrimPrefix(rec.Body.String(), "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	for index, header := range map[int]string{
		7: "Version source", 8: "File the version was measured on", 9: "Running file",
	} {
		if rows[0][index] != header {
			t.Fatalf("第 %d 欄是 %q，該是 %q", index, rows[0][index], header)
		}
	}
	wanted := map[string][]string{
		// 那一台有兩份，而版號量的是沒在跑的那一份。
		"sampleagent3": {operator.ToolRuntimeTitle(operator.ToolRuntimeOtherFile), measured, running},
		// sampleagent4 一筆觀測都沒有，所以沒有版號，也就沒有這一軸——三格留白。
		"sampleagent4": {"", "", ""},
	}
	seen := map[string]bool{}
	for _, row := range rows[1:] {
		if row[0] != "claude" {
			continue
		}
		want, ok := wanted[row[1]]
		if !ok {
			continue
		}
		seen[row[1]] = true
		if got := row[7:10]; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Errorf("claude × %s 的那三欄是 %v，該是 %v", row[1], got, want)
		}
	}
	for machine := range wanted {
		if !seen[machine] {
			t.Errorf("CSV 裡沒有 claude × %s 那一列", machine)
		}
	}
}

// 這份報告只講「現在」，沒有範圍好挑。
func TestTheSoftwarePageRejectsAQueryItCannotHonour(t *testing.T) {
	s, st := newServer(t)
	softwarePageFleet(t, st)
	for _, target := range []string{
		"/reports/software?days=7", "/reports/software.csv?tool=claude",
	} {
		if rec := webRequest(t, s, target); rec.Code != http.StatusBadRequest {
			t.Errorf("%s status=%d，應該拒絕", target, rec.Code)
		}
	}
}

func TestSoftwareReportVersionCoverage(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC()
	check := func(en, zh string) {
		t.Helper()
		for lang, want := range map[string]string{"en": en, "zh-Hant": zh} {
			body := getInLanguage(t, s, "/reports/software", lang)
			if !strings.Contains(body, want) {
				t.Errorf("%s missing headline %q", lang, want)
			}
			for _, wrong := range []string{"each on one version", "Every tool is on one version", "的版號在機隊上都一致", "每一個工具在機隊上都是同一版"} {
				if strings.Contains(body, wrong) {
					t.Errorf("%s claims %q", lang, wrong)
				}
			}
		}
	}
	check("No devices on the roster, so there is nothing to inventory.", "名冊上沒有機器，沒有東西可以清查。")
	enroll(t, st, "Solo", now)
	observe := func(name string, tools ...model.CLITool) {
		t.Helper()
		id := enroll(t, st, name, now)
		if err := st.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now, CLITools: tools,
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	observe("Ash", model.CLITool{Name: "gemini"}, model.CLITool{Name: "codex"})
	check("2 devices counted, tools reported from 1 device; 2 tools, none with a reported version.",
		"分母 2 台，1 台回報過；2 個工具都沒有回報版本。")
	observe("Elm", model.CLITool{Name: "claude", Present: true, VersionReported: "1.0"},
		model.CLITool{Name: "codex", Present: true})
	check("3 devices counted, tools reported from 2 devices; 3 tools, 1 on one version across the fleet, 2 with no reported version.",
		"分母 3 台，2 台回報過；3 個工具裡有 1 個的版號在機隊上一致、2 個沒有回報版本。")
	observe("Oak", model.CLITool{Name: "claude", Present: true, VersionReported: "2.0"})
	check("4 devices counted, tools reported from 3 devices; 3 tools, 1 of them on more than one version across the fleet, 2 with no reported version.",
		"分母 4 台，3 台回報過；3 個工具裡有 1 個的版號在機隊上不一致、2 個沒有回報版本。")
}

// Every place that names a tool's drift links the device behind to the CLI
// tools on its page: the dashboard and device list line, the drifted table's
// next step and the device's own row, which says which version it is behind.
func TestEveryToolDriftLinksTheDeviceBehind(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	ids := map[string]string{}
	for name, version := range map[string]string{"sample-old": "1.2.3", "sample-new": "1.2.4"} {
		ids[name] = enroll(t, st, name, now.Add(-time.Hour))
		if err := st.RecordObservation(ids[name], model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-time.Minute),
			CLITools: []model.CLITool{{Name: "claude", Present: true, VersionReported: version}},
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	old := `<a href="/machines/` + ids["sample-old"] + `#cli-tools">sample-old</a>`
	for _, tc := range []struct{ lang, line, next, heading, behind, marker string }{
		{"en", `<p class="small footnote">claude: ` + old + ` behind 1.2.4.</p>`,
			`<td class="small">Upgrade ` + old + ` to 1.2.4.</td>`,
			`<h2 id="cli-tools" class="section-anchor" tabindex="-1">CLI tools</h2>`,
			`<span class="mono">1.2.3</span> · <span class="st amber">behind 1.2.4</span>`, ` · <span class="st amber">behind `},
		{"zh-Hant", `<p class="small footnote">claude：` + old + ` 落後 1.2.4。</p>`,
			`<td class="small">把 ` + old + ` 升到 1.2.4。</td>`,
			`<h2 id="cli-tools" class="section-anchor" tabindex="-1">CLI 工具</h2>`,
			`<span class="mono">1.2.3</span> · <span class="st amber">落後 1.2.4</span>`, ` · <span class="st amber">落後 `},
	} {
		for _, path := range []string{"/", "/machines"} {
			if body := getInLanguage(t, s, path, tc.lang); !strings.Contains(body, tc.line) {
				t.Errorf("%s %s lacks %s", tc.lang, path, tc.line)
			}
		}
		drifted := sectionOf(t, getInLanguage(t, s, "/reports/software", tc.lang), `<h2 id="drifted"`, "</table>")
		if !strings.Contains(drifted, tc.next) || strings.Contains(drifted, ids["sample-new"]) {
			t.Errorf("%s drifted table does not name only the device behind:\n%s", tc.lang, drifted)
		}
		for name, behind := range map[string]bool{"sample-old": true, "sample-new": false} {
			body := getInLanguage(t, s, "/machines/"+ids[name], tc.lang)
			if strings.Count(body, tc.heading) != 1 {
				t.Errorf("%s %s page lacks one %s", tc.lang, name, tc.heading)
			}
			if strings.Contains(body, tc.behind) != behind || strings.Contains(body, tc.marker) != behind {
				t.Errorf("%s %s page: behind marker present = %v, want %v", tc.lang, name, !behind, behind)
			}
		}
	}
}
