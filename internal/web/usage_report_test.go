package web

import (
	"encoding/csv"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func usageWebServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetArtifactsDir(t.TempDir())
	return s, st
}

func usageExec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB().Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func usageWindow(t *testing.T, st *store.Store, id string) {
	t.Helper()
	at := st.Now().Format(time.RFC3339)
	usageExec(t, st, `INSERT INTO ai_usage_windows VALUES (?,'claude-code-otel',1,?,?,'other','a',100,40,10,25)`, id, at, at)
}

func usageTool(t *testing.T, st *store.Store, id string, present bool) {
	t.Helper()
	at := st.Now().Format(time.RFC3339)
	usageExec(t, st, `INSERT INTO observed_latest VALUES (?,'cli_tool','openclaw','obs',?,?,?,'agent',1)`, id, at, at,
		map[bool]string{true: `{"name":"openclaw","present":true}`, false: `{"name":"openclaw","present":false}`}[present])
}

func usageContains(t *testing.T, body string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(body, value) {
			t.Errorf("missing %q", value)
		}
	}
}

func TestUsageReportPage(t *testing.T) {
	s, st := usageWebServer(t)
	const path = "/reports/usage"
	empty := getInLanguage(t, s, path, "en")
	usageContains(t, empty, "No machines are in the roster.")
	if strings.Contains(empty, `action="/reports/usage"`) || strings.Contains(empty, "/reports/usage.csv") || strings.Contains(empty, "All machines") {
		t.Fatal("empty roster offers a report")
	}
	id := enroll(t, st, "Build box", st.Now())
	usageTool(t, st, id, true)
	usageWindow(t, st, id)
	absent := enroll(t, st, "Other", st.Now())
	usageTool(t, st, absent, false)
	enroll(t, st, "Unreported", st.Now())
	usageTool(t, st, enroll(t, st, "Waiting", st.Now()), true)
	rec := getWithLanguage(t, s, path+"?days=1", nil, "en")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(rec.Code)
	}
	body := rec.Body.String()
	usageContains(t, body, `<option value="1" selected>Today</option>`, ">7 days</option>", ">14 days</option>", ">30 days</option>",
		"Days 2026-12-29 to 2026-12-29, UTC", `href="/reports/usage.csv?days=1"`, `href="/machines/`+id+`#ai-usage"`,
		`<td colspan="2">Off</td>`, `<td colspan="3">Not installed</td>`, `<td colspan="3">Not reported</td>`, `<td colspan="3">No data</td>`,
		`<td>175 <span>Partial</span></td>`, `<td>Not collected</td>`, `<td>No data</td>`, `<th scope="row">All machines</th>`,
		`role="region" aria-label="AI usage by machine" tabindex="0"`)
	if strings.Contains(body, "<td>0</td>") || strings.Count(body, "<td>175 <span>Partial</span></td>") != 2 {
		t.Fatal("incorrect null or partial total")
	}
	usageContains(t, getInLanguage(t, s, path+"?days=3", "en"), `<option value="3" selected>3 days</option>`)
	zh := getInLanguage(t, s, path, "zh-Hant")
	usageContains(t, zh, messages["usage.col.claude_tokens"].zhHant, messages["usage.state.partial"].zhHant, messages["usage.totals"].zhHant)
	for _, q := range []string{"?machine=" + id, "?days=1&days=1", "?days=07", "?days=0", "?days=31", "?other=1", ".csv?days=07", ".csv?machine=", ".csv?machine=a&machine=b", ".csv?other=1"} {
		rec := webRequest(t, s, path+q)
		if rec.Code != 400 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
	for _, daily := range []bool{false, true} {
		q := ".csv?days=2"
		filename := "ai-usage-"
		if daily {
			q += "&machine=" + id
			filename += id + "-"
		}
		rec := webRequest(t, s, path+q)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Header().Get("Content-Disposition"), filename+"2026-12-28-to-2026-12-29.csv") {
			t.Fatalf("%s: %d", q, rec.Code)
		}
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(rec.Body.String(), "\ufeff"))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if daily {
			if len(rows) != 3 || rows[0][0] != "day" || rows[1][0] != "2026-12-29" || rows[1][12] != "175" || rows[2][12] != "" {
				t.Fatal(rows)
			}
		} else if len(rows) != 5 || rows[0][16] != "partial" || !strings.Contains(rec.Body.String(), ",175,true") {
			t.Fatal(rows)
		}
	}
}

func TestUsageMachinePage(t *testing.T) {
	s, st := usageWebServer(t)
	id := enroll(t, st, "Lab", st.Now())
	path := "/machines/" + id
	section := func() string {
		t.Helper()
		body := getInLanguage(t, s, path, "en")
		before, after, ok := strings.Cut(body, `<h2 id="ai-usage" class="section-anchor"`)
		if !ok || !strings.Contains(before, `id="ai-policy"`) {
			t.Fatal("usage section missing after AI policy")
		}
		block, _, _ := strings.Cut(after, "<h2")
		return block
	}
	at := st.Now().Format(time.RFC3339)
	for state, label := range map[string]string{"": "Not reported", "off": "Off", "listening": "Collecting", "unavailable": "Unavailable. Local port 19877 could not be opened. The agent retries every 5 minutes."} {
		usageExec(t, st, `INSERT INTO ai_policy_machine_state(machine_id,usage_receiver,usage_receiver_at) VALUES (?,?,?)
 ON CONFLICT(machine_id) DO UPDATE SET usage_receiver=excluded.usage_receiver,usage_receiver_at=excluded.usage_receiver_at`, id, state, at)
		block := section()
		usageContains(t, block, "Usage collection</dt><dd>"+label+"</dd>", "Claude Code</dt><dd>Off", "OpenClaw</dt><dd>Not reported",
			`href="/reports/usage"`, `href="/reports/usage.csv?days=7&amp;machine=`+id+`"`)
		if strings.Contains(block, "<table>") {
			t.Fatal("unexpected day table")
		}
	}
	usageTool(t, st, id, true)
	block := section()
	usageContains(t, block, "<th>Runs</th>", `<td colspan="3">No data</td>`)
	if strings.Contains(block, "<th>Input</th>") || strings.Contains(block, "Cache read") || strings.Contains(block, "Sessions") {
		t.Fatal("Claude columns while off")
	}
	usageWindow(t, st, id)
	block = section()
	usageContains(t, block, "<th>Day</th>", "Input", "Cache read", "Cache write", "Output", "Sessions", "Runs", "Failed", "Tokens", "Total tokens",
		`<td colspan="5">No data</td>`, `<td colspan="3">No data</td>`, `<th scope="row">7 days</th>`, `<td>175 <span>Partial</span></td>`,
		`role="region" aria-label="AI usage by day" tabindex="0"`)
	if strings.Count(block, `<th scope="row">2026-12-`) != 7 || strings.Index(block, "2026-12-29") > strings.Index(block, "2026-12-23") {
		t.Fatal("daily order")
	}
	if strings.Count(block, "<span>Partial</span>") != 1 {
		t.Fatal("Partial outside the period row")
	}
	usageExec(t, st, `UPDATE observed_latest SET payload='{"name":"openclaw","present":false}' WHERE machine_id=? AND subject='openclaw'`, id)
	if block = section(); strings.Contains(block, "<th>Runs</th>") || !strings.Contains(block, "<th>Input</th>") {
		t.Fatal("Claude-only columns")
	}
	if err := st.RetireMachine(id, st.Now()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(getInLanguage(t, s, path, "en"), `id="ai-usage"`) {
		t.Fatal("retired machine usage")
	}
}
