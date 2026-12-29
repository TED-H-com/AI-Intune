package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/docs/runbooks"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var forbiddenInterfaceCopy = []string{
	"restore is not available yet",
	"takeover is not available",
	"cost is not",
	"not computed",
	"usage alerts are not",
	"usage lights are not",
	"budget alerts are not",
	"no lights yet",
	"\u5373\u5c07\u63a8\u51fa",
	"helper not yet",
	"helper is not installed yet",
	"download the helper manually",
	"helper \u5c1a\u672a\u63d0\u4f9b",
	"receipt 3",
	"Applied and Checked",
	"\u5957\u7528\u8207\u6aa2\u67e5\u5373\u5c07",
	"U-01",
	"Suggested names capitalize",
	"以連字號分隔的單字首字母大寫",
	"preview kind=device-sync machine=",
	"preview kind=collect-diagnostics machine=",
	"job create blocked: %v",
	"job create --kind noop|device-sync|collect-diagnostics --machine <name|id>",
	"machines show: must provide a machine-id",
	"Set --machine to one of these IDs",
	"failed to read machine detail (HTTP operator API)",
	"joins Needs action at ",
	"將於 %s 列入「需要處理」",
	"went quiet together",
	"The installer is waiting.",
	"The installer is collecting the approval.",
	"安裝程式正在等待。",
	"安裝程式正在領取核准。",
	"Waiting for approval. Last request from the installer: %s. Run",
	"等待核准。上次收到安裝程式的請求：%s。請在那台機器上重新執行",
	"Approved. The installer has not collected the approval. Last request",
	"已核准。安裝程式尚未領取核准",
	"so the device registry is the only device list",
	"所以名冊是唯一的機器清單",
	"to keep enrolling it",
	"revoke the old ticket, retire this registry entry",
	"撤銷舊票、退役此名冊列",
	"enter denominator",
	"roster row",
	"算進分母",
	"移出分母",
	"離開分母只有一條路",
	"preview the device total and the one-time secret",
	"Choose a shorter period to read every operator action",
	"操作員動作才讀得完這段期間",
	"retention has removed older rows",
	"DailyRetentionDays",
	"WindowRetentionDays",
	"SessionRetentionDays",
	"Readiness: host_readiness_config",
	"整備檢查：host_readiness_config",
	"older versions have been removed",
	"再往前的已經被保留期清掉了",
	"再往前的版號已經被清掉了",
	"max 500 characters",
	"Record requires timestamp, component, code, fingerprint",
	"There is no automatic fleet rollback",
	"They do not prove that a provider will accept the next request",
	"Check the Hub log or the code set at startup.",
	"Sign-in file could not be safely read",
	"An administrator can start a sign-in",
	"Human admin required",
	"A human admin must approve or reject items",
	"filter 或 cursor",
	"、window 或 cursor",
	"篩選或續頁游標",
	"filter or cursor",
	"filters or page cursor",
	"findings filter and a cursor",
	"supply --item, --reason and either --preview or --confirm",
	"invalid JSON: ",
	"could not read JSON: ",
	"invalid JSON field: ",
	"registry ceiling 內",
	"fixed creation ceiling",
	"registry creation ceiling",
	"creation ceiling %d",
	"schema v%d",
	"by write order",
	"依寫入者序號",
	"較舊的寫入者序號",
	"建立上限 %d",
	"結構描述 v",
	"; consistency %s",
	"Query window and consistency",
	"時間範圍與一致性",
	"observations=%d · state=%d",
	"觀測=%d · 狀態=%d",
	"the Hub controls neither content nor length",
	"內容與長度都不受 Hub 控制",
	"kind_counts apply the same filter",
	"Control plane write attempts",
	"控制面寫入嘗試",
	"invalid ledger time",
	"undecodable subject",
	"Changes reader is busy",
	"變更讀取正忙",
	"符合 filter",
	"Phase 0",
	"temporary guard",
	"temporary explanation",
	"暫時設定",
	"臨時入口",
	"尚未實作",
	"成果判定未接通",
	"答不出來",
	"請自己",
	"要人上去",
	"不提供假的控制項",
	"不顯示表單",
	"沒有此動作所需 capability",
	"目前 Tailscale 身分沒有",
	"不是免責",
	"暫時",
	"不代表",
	"不能證明",
	"無法證明",
	"沒有獨立驗證",
	"independent verifier",
	"不掃關鍵字",
	"請親自",
	"請聯絡管理者",
	"沒有退回 direct DB",
	"不宣稱",
	"這不等於",
	"不要把它當",
	"fail closed",
	"fallback audit",
	"仍會繼續",
	"注意：",
	"尚未初始化",
	"尚未設定",
	"免責聲明",
	"請自行判斷",
	"不保證",
	"可能缺少",
	"仍在更新",
	"幾點會判失聯",
	"這一頁存在的理由",
	"request guard",
	"legacy ledger",
	"再升級",
	"not guaranteed",
	"no guarantee",
	"fail-closed",
	"cannot prove",
	"does not prove",
	"not yet implemented",
	"coming soon",
	"disclaimer",
	"contact your administrator",
	"use your own judgment",
	"legacy command",
	"legacy machine filter",
	"canonical filters",
	"installer placeholder",
	"works without",
	"experimental",
	"backend status",
	"error class",
	"writes flag",
	"_v2 capability",
	"不在這一頁",
	"只是提示",
	"講不清楚",
	"講出不對勁",
	"start the Hub with",
	"count capped",
	"reviewed helper is installed",
	"explicit override with reason",
	"%s login expired",
	"Provider login expired",
	"%s 登入已過期",
	"提供者登入已過期",
	"確認或暫緩",
	"已於 %s 暫緩",
	"does not mean the evidence is healthy",
	"does not mean each machine runs one Agent",
	"has no database section",
	"資料庫區段",
	"Missing attribution is unavailable",
	"缺少的歸屬資訊",
	"check access to the system journal",
	"確認能讀取系統日誌",
	"Partial evidence never means clean",
	"證據不完整時",
	"Estimates assume the measured rate",
	"估計假設",
	"coalesce within six hours",
	"深度掃描會合併",
	"台降級，先看",
	"machine lifecycle private retry coordinates",
	"historical replay receipt",
	"denominator-delta=",
	"no-op=%t",
	"terminal sessions currently open",
	"retiring ends any still open",
	"morning report",
	"每日早報",
	"不進早報",
	"each morning",
	"每天早上",
	"does not know upstream",
	"不知道上游",
	"cannot declare itself",
	"不能自己宣告",
}

// interfaceEvidenceMarkup matches markup whose text is code or a protocol
// value rather than interface copy: scripts, styles, preformatted blocks and
// the leading text of monospace elements.
var interfaceEvidenceMarkup = regexp.MustCompile(`(?is)<script\b.*?</script>|<style\b.*?</style>|<pre\b.*?</pre>|<code\b.*?</code>|<[a-z]+\b[^>]*\bclass="[^"]*\bmono\b[^"]*"[^>]*>[^<]*`)

// rawInterfaceBoolean matches a Go boolean printed into interface copy.
var rawInterfaceBoolean = regexp.MustCompile(`\b(true|false)\b`)

func TestTemplatesExcludeDefensiveInterfaceCopy(t *testing.T) {
	paths, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertInterfaceCopy(t, path, string(raw))
	}
}

func TestScheduleExamplesExcludeDefensiveInterfaceCopy(t *testing.T) {
	assertInterfaceCopy(t, "embedded schedule examples", string(runbooks.Phase0Schedules))
}

func TestProductionGoStringsExcludeDefensiveInterfaceCopy(t *testing.T) {
	roots := []string{"../../cmd", ".."}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				value, err := strconv.Unquote(literal.Value)
				if err == nil {
					assertInterfaceCopy(t, path, value)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestProductionShellExcludesDefensiveInterfaceCopy(t *testing.T) {
	err := filepath.WalkDir("../../ops", func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".sh") || strings.HasPrefix(entry.Name(), "test-") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		assertInterfaceCopy(t, path, string(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentInterfacesExcludeResponsibilityCopy(t *testing.T) {
	err := filepath.WalkDir("../../ops", func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		extension := strings.ToLower(filepath.Ext(path))
		if entry.IsDir() || strings.HasPrefix(entry.Name(), "test-") ||
			(extension != ".sh" && extension != ".yml" && extension != ".yaml" && extension != ".json") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		visible := make([]string, 0)
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "#") {
				visible = append(visible, line)
			}
		}
		lower := strings.ToLower(strings.Join(visible, "\n"))
		for _, phrase := range []string{
			"這不是驗收", "真正的驗收", "推的人自己說", "這句話是 prometheus 說的",
			"不是 ansible", "你自己", "你不會", "不會有人", "上去看", "請人工", "先人工", "需人工",
			"可能不存在", "請先比較",
		} {
			if strings.Contains(lower, phrase) {
				t.Errorf("%s contains responsibility copy %q", path, phrase)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestRenderedInterfaceCopy reads the pages operators see. Templates and Go
// literals are checked above; this also catches copy assembled at runtime and
// booleans printed where a typed state belongs.
func TestRenderedInterfaceCopy(t *testing.T) {
	s, pages := interfacePreviewServer(t)
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		for name, path := range pages {
			assertRenderedInterfaceCopy(t, string(locale)+" "+name, getInLanguage(t, s, path, string(locale)))
		}
		for name, page := range aiPolicyPreviewPages(t, string(locale)) {
			assertRenderedInterfaceCopy(t, string(locale)+" "+name, page.Body.String())
		}
		path, filters, devices := enrollmentPathPages(t, string(locale), locale, "copy-review-node")
		for _, page := range path {
			assertRenderedInterfaceCopy(t, string(locale)+" "+page.name, page.response.Body.String())
		}
		assertRenderedInterfaceCopy(t, string(locale)+" device filter", filters)
		assertRenderedInterfaceCopy(t, string(locale)+" device list", devices)
	}
}

func assertRenderedInterfaceCopy(t *testing.T, name, body string) {
	t.Helper()
	text := html.UnescapeString(stripTags(interfaceEvidenceMarkup.ReplaceAllString(body, "")))
	assertInterfaceCopy(t, name, text)
	for _, line := range strings.Split(text, "\n") {
		if rawInterfaceBoolean.MatchString(line) {
			t.Errorf("%s shows a raw boolean instead of a typed state: %q", name, strings.TrimSpace(line))
		}
	}
}

func assertInterfaceCopy(t *testing.T, path, value string) {
	t.Helper()
	lower := strings.ToLower(value)
	for _, phrase := range forbiddenInterfaceCopy {
		if strings.Contains(lower, strings.ToLower(phrase)) {
			t.Errorf("%s contains forbidden interface copy %q", path, phrase)
		}
	}
}

// jobIndependentConclusionCopy are the words that would turn a second
// producer's report into the Hub's own verdict about a job. The independent
// section says who wrote what and when the Hub received it; it never promotes
// that into "this job is verified" or "this machine is healthy".
var jobIndependentConclusionCopy = []string{
	"已驗證", "驗證通過", "驗證成功", "已確認", "確認無誤",
	"healthy", "健康", "正常運作", "is current", "up to date",
}

// TestIndependentEvidenceCopyReportsEvidenceNotAConclusion guards the one copy
// mistake this slice makes easy: a second producer saying "passed" is a report
// from that producer, not the Hub concluding the job is verified. The word
// "verified" is allowed only as the name of the timestamp the verifier itself
// reported.
func TestIndependentEvidenceCopyReportsEvidenceNotAConclusion(t *testing.T) {
	surfaces := map[string]string{}
	// Every surface that renders independent evidence is held to the same rule.
	// The job page reports one job's rows; the deployment page reports the same
	// verdicts one per target. Neither may turn them into the Hub's own answer.
	for _, block := range []struct{ name, file, open, close string }{
		{"templates/job.html independent section", "templates/job.html", "{{with $v.Evidence.Independent}}", ""},
		{"templates/deployment.html independent section", "templates/deployment.html",
			`<h2 id="deployment-targets"`, `<h3 id="deployment-excluded">`},
	} {
		raw, err := templateFS.ReadFile(block.file)
		if err != nil {
			t.Fatal(err)
		}
		surfaces[block.name] = independentTemplateSection(t, string(raw), block.open, block.close)
	}
	for _, verdict := range []string{
		string(store.IndependentAbsent), string(store.IndependentProducerRevoked),
		string(store.IndependentDigestMismatch), string(store.IndependentReleaseMismatch),
		string(store.IndependentStale), string(store.IndependentFailed),
		string(store.IndependentReleaseUnreported), string(store.IndependentPassed),
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			label := mustTextOf(t, independentVerdictText(verdict), locale)
			if label == verdict {
				t.Errorf("verdict %q has no sentence of its own", verdict)
			}
			surfaces["independentVerdictText("+verdict+") ("+string(locale)+")"] = label
		}
	}
	if mustTextOf(t, independentVerdictText("not-a-verdict"), navigationLocaleTraditionalChinese) != "not-a-verdict" {
		t.Error("an unknown verdict must not be given one of the six sentences")
	}
	// The deployment page's independent section reads its words from the
	// catalog, so those words are held to the same rule in both languages.
	for _, id := range []string{
		"deployment.targets.heading", "deployment.independent.summary", "deployment.independent.verdict_targets",
		"deployment.targets.caption", "deployment.device", "deployment.batch", "deployment.job",
		"deployment.state", "deployment.targets.ended_at", "deployment.cross_domain",
		"deployment.independent.rows", "deployment.not_opened", "deployment.job_label",
		"deployment.verdict.absent", "deployment.verdict.producer_revoked",
		"deployment.verdict.digest_mismatch", "deployment.verdict.release_mismatch",
		"deployment.verdict.release_unreported", "deployment.verdict.stale",
		"deployment.verdict.failed", "deployment.verdict.passed",
		// The job page's independent section.
		"jobs.independent.heading", "jobs.independent.counts", "jobs.independent.expected_version",
		"jobs.independent.times", "jobs.independent.producer", "jobs.independent.observed_digest",
		"jobs.independent.observed_version", "jobs.independent.same", "jobs.independent.different",
		"jobs.independent.different_expected", "jobs.independent.expected", "jobs.independent.not_reported",
		"jobs.independent.truncated", "jobs.assignments.heading", "jobs.assignments.verifier",
		"jobs.assignments.domain", "jobs.assignments.time", "jobs.assignments.assigned",
		"jobs.assignments.reported", "jobs.assignments.empty", "jobs.assignments.assign",
		"jobs.assignments.option", "jobs.assignments.preview", "jobs.verification.command",
		"jobs.verification.exit_code", "jobs.verification.stdout", "jobs.verification.stderr",
		"jobs.not_recorded_inline", "jobs.not_applicable", "jobs.filter.state", "jobs.reason",
	} {
		m, ok := messages[id]
		if !ok {
			t.Errorf("catalog has no %q", id)
			continue
		}
		surfaces["catalog "+id+" (en)"] = m.en
		surfaces["catalog "+id+" (zh-Hant)"] = m.zhHant
	}
	for _, state := range []string{
		operator.JobAssignmentReported, operator.JobAssignmentProducerRevoked,
		operator.JobAssignmentWaitingForJob, operator.JobAssignmentAwaitingReport,
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			label := mustTextOf(t, assignmentStateText(state), locale)
			if label == state {
				t.Errorf("assignment state %q has no sentence of its own", state)
			}
			surfaces["assignmentStateText("+state+") ("+string(locale)+")"] = label
		}
	}
	if mustTextOf(t, assignmentStateText("not-a-state"), navigationLocaleTraditionalChinese) != "not-a-state" {
		t.Error("an unknown assignment state must not be given one of the four sentences")
	}

	for name, text := range surfaces {
		lowered := strings.ToLower(text)
		for _, banned := range jobIndependentConclusionCopy {
			if strings.Contains(lowered, strings.ToLower(banned)) {
				t.Errorf("%s states a conclusion with %q", name, banned)
			}
		}
		for _, word := range verifiedWordOccurrences(lowered) {
			if word != "verified_at" {
				t.Errorf("%s uses %q outside the verifier's own timestamp field", name, word)
			}
		}
	}
}

// independentTemplateSection returns the copy of one independent block: the
// template text between open and close (close "" means to the end of the page),
// with every {{action}} removed. Actions are Go expressions, not words an
// operator reads, and a field named ReportedVerifiedAt is not the page calling
// a job verified.
func independentTemplateSection(t *testing.T, page, open, close string) string {
	t.Helper()
	start := strings.Index(page, open)
	if start < 0 {
		t.Fatalf("template has no independent evidence section starting at %q", open)
	}
	section := page[start:]
	if close != "" {
		end := strings.Index(section, close)
		if end < 0 {
			t.Fatalf("independent evidence section has no end marker %q", close)
		}
		section = section[:end]
	}
	var copyOnly strings.Builder
	for rest := section; rest != ""; {
		at := strings.Index(rest, "{{")
		if at < 0 {
			copyOnly.WriteString(rest)
			break
		}
		copyOnly.WriteString(rest[:at])
		end := strings.Index(rest[at:], "}}")
		if end < 0 {
			t.Fatalf("independent evidence section has an unterminated action")
		}
		rest = rest[at+end+len("}}"):]
	}
	return copyOnly.String()
}

// verifiedWordOccurrences returns each occurrence of "verified" together with
// the identifier characters that follow it, so a bare "verified" can be told
// apart from the field name "verified_at".
func verifiedWordOccurrences(lowered string) []string {
	var found []string
	for i := 0; ; {
		at := strings.Index(lowered[i:], "verified")
		if at < 0 {
			return found
		}
		at += i
		end := at + len("verified")
		for end < len(lowered) && (lowered[end] == '_' ||
			(lowered[end] >= 'a' && lowered[end] <= 'z')) {
			end++
		}
		found = append(found, lowered[at:end])
		i = end
	}
}

// passed 這個 verdict 也涵蓋「所有列都沒回報 digest」的情況——那是沒有比過，
// 不是比過而且一樣。2026-09-12 第一次真機獨立驗證就是這個形狀：三條規則全通過、
// observed_digest 全空，而畫面上那一句當時宣稱 digest 相同。
// ⚠ 上面那張黑名單擋的是字面寫法，擋不住整類。實測把那一句改成
// 「每一列的 digest 都與這張工作單相同」——只在 digest 和「與」中間插一個
// 「都」字——四個樣式全部躲過去，全樹全綠。所以迴圈後面還要一段結構性斷言：
// 那一句必須講「沒有一列相衝突」這個**否定**主張。一個沒有回報 digest 的列，
// 既不衝突也不相同；只有否定的那個講得出口。
//
// 黑名單量的是「有沒有人寫出我想過的那句錯話」，
// 結構性斷言量的是「這句話還是不是原本那一類主張」。兩個都要。
//
// 下刀後四臂重量：
//   - 插「都」字那一發（原本全綠）→ 只有這一支紅。
//   - 換一種說法「digest 完全吻合」→ 也只有這一支紅。結構性斷言擋得住
//     我沒想過的寫法，這正是它存在的理由。
//   - 黑名單原本就擋得住的字面寫法 → 一樣只有這一支紅。
//   - ⚠「全部通過」那一句是**順帶覆蓋**：把它拿掉、衝突那半留著的時候，
//     除了這一支還有 TestDeploymentPageStatesCrossDomainEvidencePerTarget
//     與 TestJobPageStatesTheCrossDomainVerdictAsATypedState 會紅。
//     留著它是讓這一支自己說得完整，不是因為那個方向有缺口。
func TestThePassedSentenceNeverClaimsADigestComparisonThatDidNotHappen(t *testing.T) {
	terminalAt := time.Date(2026, 9, 12, 7, 25, 0, 0, time.UTC)
	verdict := store.EvaluateIndependentVerdict(
		"sha256:"+strings.Repeat("a", 64), "", &terminalAt,
		[]store.IndependentVerdictInput{{Passed: true, ReceivedAt: terminalAt.Add(time.Minute)}})
	if verdict != store.IndependentPassed {
		t.Fatalf("沒回報摘要的通過列算出 %q，這支測試盯的是 passed 那一句", verdict)
	}
	label := mustTextOf(t, independentVerdictText(string(verdict)), navigationLocaleTraditionalChinese)
	for _, claim := range []string{"摘要與這張工作單相同", "摘要相同", "摘要一致", "摘要相符"} {
		if strings.Contains(label, claim) {
			t.Fatalf("passed 的句子說「%s」，但落到 passed 的列可以一個摘要都沒回報。\n實際句子：%s",
				claim, label)
		}
	}
	if !strings.Contains(label, "相衝突") {
		t.Fatalf("passed 的句子能講的只有「沒有一列衝突」這個否定主張；一個沒有回報摘要的列，既不衝突也不相同。句子裡沒有「相衝突」，就代表它已經改成在主張某種一致性。\n實際句子：%s", label)
	}
	if !strings.Contains(label, "全部通過") {
		t.Fatalf("passed 的句子要說清楚它在講的是規則通過，不是摘要比對的結果。\n實際句子：%s", label)
	}
}
