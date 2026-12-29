package web

import (
	"encoding/csv"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func dataRow(t *testing.T, body, title string) string {
	t.Helper()
	for _, row := range strings.Split(body, "</tr>") {
		if strings.Contains(row, "<td>"+title+"<") {
			return row
		}
	}
	t.Fatalf("missing data row %q", title)
	return ""
}

// The English page says every category in the operator's own words, the ones
// the API and the CSV carry; the Traditional Chinese page says the same
// categories in the catalog's Chinese.
func TestTheDisclosurePageNamesEveryCategoryAndWhatItHolds(t *testing.T) {
	s, _ := newServer(t)
	rec := getWithLanguage(t, s, "/tenant/data", nil, "en")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := html.UnescapeString(rec.Body.String())
	chineseBody := html.UnescapeString(getWithLanguage(t, s, "/tenant/data", nil, "zh-Hant").Body.String())
	disclosure, err := s.operator.DataDisclosure(store.DefaultRetention(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	for _, category := range disclosure.Categories {
		english := dataRow(t, body, category.Title)
		for _, want := range []string{
			category.Title, category.Holds, category.SourceSentence,
			category.RetentionSentence, category.RetirementSentence, category.FreeTextSentence,
		} {
			if !strings.Contains(english, want) {
				t.Errorf("%s 少了 %q", category.Key, want)
			}
		}
		row := dataCategoryTextOf(category)
		chinese := dataRow(t, chineseBody, mustTextOf(t, row.Title, navigationLocaleTraditionalChinese))
		for _, part := range []displayText{row.Title, row.Holds, row.Source, row.Retention, row.Retirement, row.FreeTextSentence} {
			if want := mustTextOf(t, part, navigationLocaleTraditionalChinese); !strings.Contains(chinese, want) {
				t.Errorf("%s 的中文頁少了 %q", category.Key, want)
			}
		}
	}
	for _, test := range []struct{ body, title, want string }{
		{body, "Observations", "The Hub keeps the text in each observation payload as the device sent it. Open Changes to review differences between observations."},
		{chineseBody, "觀測", "Hub 保留每台機器送來的觀測原文。請到「變更」查看觀測結果的差異。"},
		{body, "Observations", `href="/reports/changes"`},
		{body, "Assignments", "Readiness settings, the fleet readiness profile and the setup profile shared by Linux hosts."},
		{chineseBody, "指派", "就緒設定、機隊就緒設定檔和各台 Linux 主機共用的設定檔。"},
		{body, "Error records", fmt.Sprintf("%d records per device in a rolling hour", errlog.MaxMachineRecordsPerHour)},
		{chineseBody, "錯誤紀錄", "Hub 收到後保留 30 天。"},
		{body, "Disk cleanup", fmt.Sprintf("Growth samples last %d hours", store.DiskGrowthRetentionHours)},
		{chineseBody, "磁碟清理", fmt.Sprintf("成長樣本自收到起保留 %d 小時", store.DiskGrowthRetentionHours)},
		{body, "No-progress loop evidence", fmt.Sprintf("more than %d hours", store.LoopStreamRetentionHours)},
		{chineseBody, "無進展迴圈證據", fmt.Sprintf("閒置超過 %d 小時", store.LoopStreamRetentionHours)},
	} {
		if !strings.Contains(dataRow(t, test.body, test.title), test.want) {
			t.Errorf("%s missing %q", test.title, test.want)
		}
	}
	for _, name := range []string{"host_readiness_config", "fleet_readiness_profile", "fleet_host_profile", "DailyRetentionDays", "WindowRetentionDays", "SessionRetentionDays", "reopen_at"} {
		if strings.Contains(body, name) || strings.Contains(chineseBody, name) {
			t.Errorf("disclosure contains internal name %s", name)
		}
	}
	if !strings.Contains(chineseBody, "保留期依這個 Hub 的現行設定和固定期限而定") {
		t.Error("這一頁沒有講出那些天數是從哪裡來的")
	}
}

// 保留期調短，揭露面必須跟著短。印預設值的揭露面會承諾一段 Hub 已經刪掉的歷史。
func TestTheDisclosurePageFollowsAShortenedRetention(t *testing.T) {
	s, st := newServer(t)
	policy := store.DefaultRetention()
	policy.Checkins = 9 * 24 * time.Hour
	if err := s.SetRetentionPolicy(policy); err != nil {
		t.Fatal(err)
	}
	body := html.UnescapeString(getWithLanguage(t, s, "/tenant/data", nil, "zh-Hant").Body.String())
	body = dataRow(t, body, "報到")
	if !strings.Contains(body, "留 9 天") {
		t.Errorf("揭露面沒有跟著現行保留期走：\n%s", body)
	}
	if strings.Contains(body, "留 14 天") {
		t.Error("揭露面還在印預設保留期")
	}
	// 單機那一頁講的是同一份保留期，而且它還要照著它算出清除界線。
	id := onlineMachine(t, st, "samplehub1")
	machineBody := html.UnescapeString(getWithLanguage(t, s, "/machines/"+id+"/data", nil, "zh-Hant").Body.String())
	machineBody = dataRow(t, machineBody, "報到")
	if !strings.Contains(machineBody, "留 9 天") || strings.Contains(machineBody, "留 14 天") {
		t.Errorf("單機揭露面沒有跟著現行保留期走：\n%s", machineBody)
	}
	cutoff := time.Now().UTC().Add(-9 * 24 * time.Hour).Local().Format("2006-01-02")
	if !strings.Contains(machineBody, "現在會清掉 "+cutoff) {
		t.Errorf("清除界線不是從現行保留期算出來的（找 %q）：\n%s", cutoff, machineBody)
	}
}

func TestDisclosurePagesUsePublishedUsagePeriods(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "inventory")
	p := store.DefaultUsagePolicy()
	p.DailyRetentionDays, p.WindowRetentionDays, p.SessionRetentionDays = 125, 16, 47
	digest, err := store.UsagePolicyPreviewDigest("usage", 0, p)
	if err != nil {
		t.Fatal(err)
	}
	audit := store.AuditEntry{AuthSubject: "human-admin", AuthMethod: "local-account-session", AuthCapability: "admin", AuthDecision: "AUTHORIZED"}
	if _, err := st.PublishUsagePolicy("usage", 0, p, digest, audit); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/tenant/data", "/machines/" + id + "/data"} {
		for lang, periods := range map[string][]string{
			"en":      {"125 days", "16 days", "47 days", "47 days after the scheduled reopening time"},
			"zh-Hant": {"125 天", "16 天", "47 天", "預定重新開啟時間過後 47 天"},
		} {
			body := getInLanguage(t, s, path, lang)
			for _, period := range periods {
				if strings.Count(body, period) < 2 {
					t.Errorf("%s %s missing %q in both usage rows", path, lang, period)
				}
			}
		}
	}
}

func TestTheDisclosurePageRefusesAQuery(t *testing.T) {
	s, _ := newServer(t)
	if rec := webRequest(t, s, "/tenant/data?days=7"); rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestTheMachineDataPageCountsEveryCategory(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	rec := getWithLanguage(t, s, "/machines/"+id+"/data", nil, "zh-Hant")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := html.UnescapeString(rec.Body.String())
	result, err := s.operator.MachineData(id, store.DefaultRetention(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	for _, measured := range result.Categories {
		title := mustTextOf(t, dataCategoryTextOf(measured.Category).Title, navigationLocaleTraditionalChinese)
		if !strings.Contains(body, title) {
			t.Errorf("畫面少了 %s", measured.Category.Key)
		}
	}
	for _, want := range []string{"samplehub1 的資料", "逐類的留存量", "自由文字", "匯出"} {
		if !strings.Contains(body, want) {
			t.Errorf("畫面少了 %q", want)
		}
	}
	if !strings.Contains(body, "還在報到，會繼續增加") {
		t.Error("沒有講出還會不會有新的一列")
	}
}

// 會被保留期清掉的類別要講出現在的界線；不會被清的類別不可以給一條界線，那會讓
// 人以為那些列也會消失。
func TestOnlyTimedCategoriesShowACutoff(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	body := html.UnescapeString(getWithLanguage(t, s, "/machines/"+id+"/data", nil, "zh-Hant").Body.String())
	cutoffs := strings.Count(body, "現在會清掉")
	result, err := s.operator.MachineData(id, store.DefaultRetention(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	timed := 0
	for _, measured := range result.Categories {
		if measured.Category.Retention.Kind == operator.DataRetentionTimed {
			timed++
		}
	}
	if cutoffs != timed {
		t.Fatalf("畫面上有 %d 條清除界線，會被時間清的類別有 %d 類", cutoffs, timed)
	}
	if timed == 0 {
		t.Fatal("沒有任何一類會被時間清，那保留期在管什麼")
	}
}

// 摘要卡上的兩個數字跟下面那兩張表講的是同一件事。數字對不上，操作員會以為畫面
// 上沒有列出來的那幾類不存在。
func TestTheSummaryCountsMatchTheTablesBelowThem(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	body := html.UnescapeString(getWithLanguage(t, s, "/machines/"+id+"/data", nil, "zh-Hant").Body.String())
	result, err := s.operator.MachineData(id, store.DefaultRetention(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	timed, freeText := 0, []operator.DataCategory{}
	for _, measured := range result.Categories {
		if measured.Category.Retention.Kind != operator.DataRetentionKept {
			timed++
		}
		if measured.Category.FreeText != "" {
			freeText = append(freeText, measured.Category)
		}
	}
	tenant := getInLanguage(t, s, "/tenant/data", "zh-Hant")
	if timed != 10 || !strings.Contains(tenant, metricValue(timed)) || !strings.Contains(tenant, metricValue(len(result.Categories))) {
		t.Errorf("tenant summary does not match the %d categories with expiring rows out of %d", timed, len(result.Categories))
	}
	if len(freeText) == 0 {
		t.Fatal("這台機器既沒有會被清的類別也沒有自由文字，那這支測試沒有在測東西")
	}
	for want, label := range map[string]string{
		metricValue(timed):         "有資料按時間清除的類別",
		metricValue(len(freeText)): "含自由文字",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("摘要卡上沒有 %s 的 %s：\n%s", label, want, body)
		}
	}
	// 「其餘」就是其餘：會被清的那幾類不能再被算進留著的那一句裡。
	kept := len(result.Categories) - timed
	if kept <= 0 {
		t.Fatal("每一類都會被清，那「其餘」這句話沒有東西可講")
	}
	if want := "其餘 " + strconv.Itoa(kept) + " 類不按時間清除"; !strings.Contains(body, want) {
		t.Errorf("摘要卡沒有 %q，總共 %d 類、其中 %d 類會被清：\n%s",
			want, len(result.Categories), timed, body)
	}
	if bad := "其餘 " + strconv.Itoa(len(result.Categories)) + " 類不按時間清除"; strings.Contains(body, bad) {
		t.Errorf("摘要卡把總類數當成「其餘」印出來了：%q", bad)
	}
	section := body[strings.Index(body, "id=\"free-text\""):]
	for _, category := range freeText {
		want := mustTextOf(t, dataCategoryTextOf(category).FreeText, navigationLocaleTraditionalChinese)
		if !strings.Contains(section, want) {
			t.Errorf("自由文字那一節少了 %s 的 %q", category.Key, want)
		}
	}
	for _, measured := range result.Categories {
		if measured.Category.FreeText != "" {
			continue
		}
		title := mustTextOf(t, dataCategoryTextOf(measured.Category).Title, navigationLocaleTraditionalChinese)
		if strings.Contains(section, ">"+title+"<") {
			t.Errorf("%s 沒有自由文字，卻被列在自由文字那一節", measured.Category.Key)
		}
	}
}

func metricValue(count int) string {
	return "<div class=\"metric-value\">" + strconv.Itoa(count) + "</div>"
}

func TestTheMachineDataCSVExportsExactlyWhatIsOnThePage(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	var batch []errlog.Record
	now := st.Now()
	for i := range errlog.MaxMachineRecordsPerHour + 3 {
		batch = append(batch, errlog.Record{MachineID: id, TS: now.Add(time.Duration(i)), Component: "agent", Code: "sample.failure", Level: "error", Count: 2, Fingerprint: "example", Msg: "private message"})
	}
	if got, err := st.InsertErrors(t.Context(), batch); err != nil || got.Limited != 3 {
		t.Fatalf("seed errors: %+v %v", got, err)
	}
	wantRows := strconv.Itoa(errlog.MaxMachineRecordsPerHour + 1)
	for lang, title := range map[string]string{"en": "Error records", "zh-Hant": "錯誤紀錄"} {
		body := getInLanguage(t, s, "/machines/"+id+"/data", lang)
		row := dataRow(t, body, title)
		if !strings.Contains(row, "<td>"+wantRows+"</td>") || strings.Contains(body, "private message") {
			t.Errorf("%s holdings: %s", lang, row)
		}
	}
	rec := webRequest(t, s, "/machines/"+id+"/data.csv")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("content-type=%q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, id) {
		t.Errorf("content-disposition=%q", got)
	}
	rows, err := csv.NewReader(strings.NewReader(
		strings.TrimPrefix(rec.Body.String(), "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(operator.DataCategoryKeys())+1 {
		t.Fatalf("CSV 有 %d 列（含表頭），類別有 %d 類", len(rows), len(operator.DataCategoryKeys()))
	}
	if rows[0][0] != "Category" || rows[0][len(rows[0])-1] != "What it holds" {
		t.Fatalf("表頭=%v", rows[0])
	}
	for _, row := range rows[1:] {
		if row[0] == "Error records" {
			if row[2] != "error_ingest_limits error_records" || row[3] != wantRows || row[4] != "0" ||
				row[7] != "Kept 30 days after the Hub receives them." || row[8] == "" || strings.Contains(rec.Body.String(), "private message") {
				t.Fatalf("error records CSV: %v", row)
			}
			return
		}
	}
	t.Fatal("missing error records in CSV")
}

func TestTheMachineDataPageRefusesWhatItCannotAnswer(t *testing.T) {
	s, _ := newServer(t)
	for path, want := range map[string]int{
		"/machines/不在名冊上/data":     http.StatusNotFound,
		"/machines/不在名冊上/data.csv": http.StatusNotFound,
	} {
		if rec := webRequest(t, s, path); rec.Code != want {
			t.Errorf("%s status=%d, want %d", path, rec.Code, want)
		}
	}
	s2, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	if rec := webRequest(t, s2, "/machines/"+id+"/data?days=7"); rec.Code != http.StatusBadRequest {
		t.Errorf("帶查詢參數的單機揭露面 status=%d", rec.Code)
	}
}
