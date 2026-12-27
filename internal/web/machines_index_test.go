package web

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

var machineIndexRowLinkRE = regexp.MustCompile(`<a href="/machines/([^"]+)">([^<]*)</a>`)
var machineIndexNextLinkRE = regexp.MustCompile(`href="([^"]+)">Next page`)

func machineIndexRowsHTML(t *testing.T, body string) string {
	t.Helper()
	section := strings.Index(body, `<h2 id="machines"`)
	if section < 0 {
		t.Fatal("machine index is missing its #machines heading")
	}
	body = body[section:]
	if end := strings.Index(body, `<div class="pagination"`); end >= 0 {
		body = body[:end]
	}
	// A list that shows more than one lifecycle has one table per lifecycle.
	var rows strings.Builder
	for {
		start := strings.Index(body, "<tbody>")
		if start < 0 {
			break
		}
		end := strings.Index(body[start:], "</tbody>")
		if end < 0 {
			t.Fatal("machine index table body is truncated")
		}
		rows.WriteString(body[start : start+end+len("</tbody>")])
		body = body[start+end+len("</tbody>"):]
	}
	if rows.Len() == 0 {
		t.Fatal("machine index table body is missing")
	}
	return rows.String()
}

func machineIndexRowIDs(t *testing.T, body string) []string {
	t.Helper()
	matches := machineIndexRowLinkRE.FindAllStringSubmatch(machineIndexRowsHTML(t, body), -1)
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		ids = append(ids, html.UnescapeString(match[1]))
	}
	return ids
}

func machineIndexNextHref(body string) string {
	match := machineIndexNextLinkRE.FindStringSubmatch(body)
	if len(match) != 2 {
		return ""
	}
	return html.UnescapeString(match[1])
}

func TestMachineIndexCanonicalFiltersReachTheSharedReadModel(t *testing.T) {
	s, st := newServer(t)
	canaryID := onlineMachine(t, st, "canary-online")
	observerID := onlineMachine(t, st, "observer-online")
	silentID := enroll(t, st, "stable-silent", time.Now().UTC())
	retiredID := onlineMachine(t, st, "stable-retired")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET channel='canary' WHERE machine_id=?`, canaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET expected=0 WHERE machine_id=?`, observerID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET channel='stable' WHERE machine_id IN (?,?)`, silentID, retiredID); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireMachine(retiredID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "exact identity",
			path: "/machines?display_name=canary-online&machine_id=" + url.QueryEscape(canaryID) + "&limit=10",
			want: canaryID,
		},
		{
			name: "active reporting canary",
			path: "/machines?channel=canary&lifecycle=active&reporting=true&limit=10",
			want: canaryID,
		},
		{
			name: "never reported stable",
			path: "/machines?channel=stable&lifecycle=active&reporting=false&state=NeverReported&limit=10",
			want: silentID,
		},
		{
			name: "unassigned reporting",
			path: "/machines?channel=none&lifecycle=active&reporting=true&limit=10",
			want: observerID,
		},
		{
			name: "retired unknown reporting",
			path: "/machines?channel=stable&lifecycle=retired&reporting=unknown&limit=10",
			want: retiredID,
		},
	}
	allIDs := []string{canaryID, observerID, silentID, retiredID}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := get(t, s, test.path)
			ids := machineIndexRowIDs(t, body)
			if len(ids) != 1 || ids[0] != test.want {
				t.Fatalf("GET %s machine rows=%v, want only %s", test.path, ids, test.want)
			}
			rows := machineIndexRowsHTML(t, body)
			for _, id := range allIDs {
				if id != test.want && strings.Contains(rows, id) {
					t.Errorf("GET %s leaked non-matching machine %s into the index", test.path, id)
				}
			}
			if !showsEnglish(t, body, "devices.count", 1, 4) {
				t.Errorf("GET %s did not preserve full-fleet and matched totals", test.path)
			}
		})
	}
}

// A device without a channel reads "Unassigned" alone; a device on a channel
// shows the channel and its revision.
func TestMachineIndexChannelCellShowsARevisionOnlyWithAChannel(t *testing.T) {
	s, st := newServer(t)
	canaryID := onlineMachine(t, st, "canary-online")
	unassignedID := onlineMachine(t, st, "unassigned-online")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET channel='canary' WHERE machine_id=?`, canaryID); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if err := st.DB().QueryRow(`SELECT channel_revision FROM machine_registry WHERE machine_id=?`, canaryID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	row := func(rows, id string) string {
		t.Helper()
		for _, tr := range strings.Split(rows, "<tr>") {
			if strings.Contains(tr, `href="/machines/`+id+`"`) {
				return tr
			}
		}
		t.Fatalf("no row for %s", id)
		return ""
	}
	for _, tc := range []struct{ lang, canary, unassigned, revision string }{
		{"en", "Canary", "Unassigned", "Revision"},
		{"zh-Hant", "金絲雀", "未指派", "版本"},
	} {
		rows := machineIndexRowsHTML(t, getInLanguage(t, s, "/machines?limit=10", tc.lang))
		if want := fmt.Sprintf(`<td>%s <span class="sub">%s %d</span></td>`, tc.canary, tc.revision, revision); !strings.Contains(row(rows, canaryID), want) {
			t.Errorf("%s: canary row lacks %q", tc.lang, want)
		}
		unassigned := row(rows, unassignedID)
		if want := `<td>` + tc.unassigned + `</td>`; !strings.Contains(unassigned, want) {
			t.Errorf("%s: unassigned row lacks %q", tc.lang, want)
		}
		if strings.Contains(unassigned, `<span class="sub">`+tc.revision) {
			t.Errorf("%s: unassigned row shows a channel revision", tc.lang)
		}
	}
}

func TestMachineIndexPagingPreservesFiltersAndCreationCeiling(t *testing.T) {
	s, st := newServer(t)
	original := make(map[string]bool, 3)
	for _, name := range []string{"page-a", "page-b", "page-c"} {
		id, _, err := st.CreateEnrollTokenFor(name, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		original[id] = true
	}

	body := get(t, s, "/machines?lifecycle=active&limit=1")
	firstIDs := machineIndexRowIDs(t, body)
	if len(firstIDs) != 1 {
		t.Fatalf("first page rows=%v, want one", firstIDs)
	}
	newID, _, err := st.CreateEnrollTokenFor("inserted-after-first-page", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	seen := map[string]bool{firstIDs[0]: true}
	for page := 1; ; page++ {
		if !showsEnglish(t, body, "devices.count", 3, 3) {
			t.Fatalf("page %d changed the ceiling traversal totals", page)
		}
		next := machineIndexNextHref(body)
		if next == "" {
			break
		}
		u, err := url.Parse(next)
		if err != nil || u.Path != "/machines" || u.Fragment != "machines" ||
			// Active is the default lifecycle, so the canonical link leaves it out.
			u.Query().Has("expected") || u.Query().Has("lifecycle") ||
			u.Query().Get("limit") != "1" || u.Query().Get("cursor") == "" {
			t.Fatalf("page %d next href did not preserve canonical filters: href=%q err=%v", page, next, err)
		}
		body = get(t, s, u.RequestURI())
		ids := machineIndexRowIDs(t, body)
		if len(ids) != 1 || seen[ids[0]] {
			t.Fatalf("page %d rows=%v already-seen=%v", page+1, ids, seen)
		}
		seen[ids[0]] = true
		if !strings.Contains(body, ">"+mustText(t, navigationLocaleEnglish, "devices.first_page")+"</a>") {
			t.Fatalf("continuation page %d does not expose a first-page recovery link", page+1)
		}
		if page > len(original) {
			t.Fatal("machine pagination did not terminate")
		}
	}
	if len(seen) != len(original) {
		t.Fatalf("paged traversal saw %d machines, want %d: %v", len(seen), len(original), seen)
	}
	for id := range original {
		if !seen[id] {
			t.Errorf("paged traversal omitted original machine %s", id)
		}
	}
	if seen[newID] {
		t.Fatalf("machine inserted above the first-page creation ceiling entered traversal: %s", newID)
	}
}

func TestMachineIndexRejectsUnknownAmbiguousAndNonCanonicalQuery(t *testing.T) {
	s, _ := newServer(t)
	general := localized("errors.devices_query")
	key := func(name string) localizedText { return localized("link.key_refused", name) }
	states, limit, filters := queryFilterText("link.machine_states"), queryFilterText("link.machine_limit"), queryFilterText("link.machine_filters")
	// Each refusal names the filter that caused it, and only that one.
	for _, c := range []struct {
		path string
		want localizedText
	}{
		{"/machines?", general},
		{"/machines?unknown=value", key("unknown")},
		{"/machines?machine_id=one&machine_id=two", key("machine_id")},
		{"/machines?machine_id=&machine_id=", key("machine_id")},
		{"/machines?display_name=&display_name=", key("display_name")},
		{"/machines?machine_id=%20", key("machine_id")},
		{"/machines?display_name=%E2%80%AE", key("display_name")},
		{"/machines?cursor=", key("cursor")},
		{"/machines?state=Online&state=Online", states},
		{"/machines?state=not-a-state", states},
		{"/machines?lifecycle=deleted", filters},
		{"/machines?expected=true", key("expected")},
		{"/machines?reporting=yes", queryFilterText("link.machine_reporting")},
		{"/machines?channel=beta", filters},
		{"/machines?limit=0", limit},
		{"/machines?limit=101", limit},
		{"/machines?limit=01", limit},
		{"/machines?limit=%2B1", limit},
		{"/machines?limit=1.0", limit},
		{"/machines?cursor=not-a-cursor", key("cursor")},
		{"/machines?section=retired", queryFilterText("link.machine_sections")},
		{"/machines?machines=unknown", queryFilterText("link.machine_views")},
		// Two filters that cannot be combined: neither one alone is at fault.
		{"/machines?machines=attention&state=Degraded", general},
		// A valid filter next to the refused one is not blamed.
		{"/machines?state=Degraded&limit=0", limit},
		{"/machines?limit=10&state=not-a-state", states},
		{"/machines?state=not-a-state&limit=0", general},
		// A key that is not a plain filter name is never printed.
		{"/machines?%3Cscript%3E=1", general},
		{"/machines?UPPER=1", general},
	} {
		t.Run(c.path, func(t *testing.T) {
			response := getWithLanguage(t, s, c.path, nil, "zh-Hant")
			want := mustTextOf(t, c.want, navigationLocaleTraditionalChinese)
			if response.Code != http.StatusBadRequest || !queryPageMatches(response, "/machines", want) {
				t.Fatalf("GET %s = %d, want the console refusal %q", c.path, response.Code, want)
			}
		})
	}
}

func TestMachineIndexAcceptsTheNativeFormEmptyOptionalTextFields(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "native-form")
	query := url.Values{
		"machine_id": {""}, "display_name": {""}, "lifecycle": {"any"},
		"reporting": {"any"}, "channel": {"any"},
		"limit": {"50"},
	}.Encode()
	response := doGet(t, s, "/machines?"+query)
	if response.Code != http.StatusOK {
		t.Fatalf("native GET form submission = %d: %s", response.Code, response.Body.String())
	}
	if ids := machineIndexRowIDs(t, response.Body.String()); len(ids) != 1 || ids[0] != id {
		t.Fatalf("native GET form submission rows=%v, want %s", ids, id)
	}
	if strings.Contains(response.Body.String(), `name="expected"`) {
		t.Fatal("machine index still renders the removed expected filter")
	}
}

func TestMachineIndexRendersSafeProjectionAndNoPrivateRegistryFields(t *testing.T) {
	s, st := newServer(t)
	id, _, err := st.CreateEnrollTokenFor("safe-before-corruption", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	unsafeName := "unsafe<script>\u202ename"
	if _, err := st.DB().Exec(`UPDATE machine_registry
 SET display_name=?, hostname='PRIVATE-HOST', unix_user='PRIVATE-USER', tailscale_ip='100.64.200.10', notes='PRIVATE-NOTE'
 WHERE machine_id=?`, unsafeName, id); err != nil {
		t.Fatal(err)
	}

	body := get(t, s, "/machines?machine_id="+url.QueryEscape(id))
	rows := machineIndexRowsHTML(t, body)
	for _, want := range []string{id, `unsafe&lt;script&gt;�name`, mustText(t, navigationLocaleEnglish, "devices.issue.control_replaced")} {
		if !strings.Contains(rows, want) {
			t.Errorf("safe machine row is missing %q: %s", want, rows)
		}
	}
	for _, forbidden := range []string{unsafeName, "\u202e", "<script>", "PRIVATE-HOST", "PRIVATE-USER", "100.64.200.10", "PRIVATE-NOTE"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("machine index page disclosed %q", forbidden)
		}
	}
}

func TestMachineIndexAncillarySectionsUseTheSafeDisplayNameProjection(t *testing.T) {
	s, st := newServer(t)
	activeID := onlineMachine(t, st, "unsafe-active-before-corruption")
	credentialTargetID := onlineMachine(t, st, "unsafe-credential-target-before-corruption")
	neverID, _, err := st.CreateEnrollTokenFor("unsafe-never-before-corruption", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Make both agent runs long enough to overlap by more than five minutes.
	// Their default observation-age and clock-skew fields also provide enough
	// rows for the dead-signal section, while onlineMachine supplied tool data.
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 12; i++ {
		firstReceived := now.Add(-34*time.Minute + time.Duration(i)*3*time.Minute)
		secondReceived := firstReceived.Add(30 * time.Second)
		first := checkin(firstReceived)
		first.AgentStartedAt = now.Add(-2 * time.Hour)
		if err := st.RecordCheckin(activeID, first, firstReceived); err != nil {
			t.Fatalf("record first agent run check-in %d: %v", i, err)
		}
		second := checkin(secondReceived)
		second.AgentStartedAt = now.Add(-90 * time.Minute)
		if err := st.RecordCheckin(activeID, second, secondReceived); err != nil {
			t.Fatalf("record second agent run check-in %d: %v", i, err)
		}
	}
	jobID, token, jobNow := createWebJob(t, st, activeID, false)
	failWebJob(t, st, activeID, jobID, token, jobNow)
	recordCredential := func(machineID string, receivedAt, fileMTime, expiresAt time.Time, status model.CredStatus) {
		t.Helper()
		observation := batch(receivedAt)
		observation.Credentials = []model.Credential{{
			Provider: "claude", Status: status, FileMTime: &fileMTime, ExpiresAt: &expiresAt,
		}}
		if err := st.RecordObservation(machineID, observation, receivedAt); err != nil {
			t.Fatalf("record credential observation for %s: %v", machineID, err)
		}
	}
	peerOldMTime := now.Add(-10 * time.Hour)
	peerNewMTime := now.Add(-time.Hour)
	recordCredential(activeID, now.Add(-2*time.Hour), peerOldMTime, peerOldMTime.Add(8*time.Hour), model.CredConfigured)
	recordCredential(activeID, now.Add(-30*time.Minute), peerNewMTime, peerNewMTime.Add(8*time.Hour), model.CredConfigured)
	targetMTime := now.Add(-20 * time.Hour)
	recordCredential(credentialTargetID, time.Now().UTC(), targetMTime, targetMTime.Add(8*time.Hour), model.CredExpired)

	unsafeName := "unsafe<script>\u202e\aancillary"
	if _, err := st.DB().Exec(`UPDATE machine_registry
 SET display_name=?, hostname='PRIVATE-HOST', unix_user='PRIVATE-USER', tailscale_ip='100.64.200.10', notes='PRIVATE-NOTE'
	 WHERE machine_id IN (?,?,?)`, unsafeName, activeID, credentialTargetID, neverID); err != nil {
		t.Fatal(err)
	}
	s.hubHost = "PRIVATE-HOST"

	// Filter the table to the never-reported machine. The active machine is now
	// off-page, so its dead/double/deployment names can only be sanitized from
	// the complete StoreOverview bridge rather than Result.Items.
	body := getInLanguage(t, s, "/machines?machine_id="+url.QueryEscape(neverID)+"&limit=1", "zh-Hant")
	rows := machineIndexRowsHTML(t, body)
	if !strings.Contains(rows, neverID) || strings.Contains(rows, activeID) || strings.Contains(rows, credentialTargetID) {
		t.Fatalf("fixture did not keep the ancillary machine off-page: %s", rows)
	}
	for _, want := range []string{
		`unsafe&lt;script&gt;��ancillary`,
		mustText(t, navigationLocaleTraditionalChinese, "devices.issue.control_replaced"),
		`id="double-agents"`,
		`machine_checkins.observation_age_seconds`,
		`>工具版本</h2>`,
		`部署卡住`,
		`在名冊上但從來沒有成功報到過`,
		`同一家的登入這段時間在 unsafe&lt;script&gt;��ancillary 上自己續了 1 次`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("safe whole-page fixture did not exercise/render %q", want)
		}
	}
	for _, forbidden := range []string{
		unsafeName, "\u202e", "\a", "PRIVATE-HOST", "PRIVATE-USER", "100.64.200.10", "PRIVATE-NOTE",
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("machine index ancillary section disclosed %q", forbidden)
		}
	}
}

func TestEnrollmentRetiredTailnetRowsUseTheSafeDisplayNameProjection(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "retired-before-corruption")
	now := time.Now().UTC()
	if err := st.RetireMachine(id, now); err != nil {
		t.Fatal(err)
	}
	unsafeName := "retired<script>\u202e\aretired"
	if _, err := st.DB().Exec(`UPDATE machine_registry
 SET display_name=?, tailscale_ip='100.64.200.9'
 WHERE machine_id=?`, unsafeName, id); err != nil {
		t.Fatal(err)
	}
	s.SetTailnetStatus(tailnet.Status{
		Available: true,
		Self: tailnet.Peer{
			Hostname: "retired-peer", IP: "100.64.200.9", Online: true,
		},
	})

	body := get(t, s, "/machines/enrollment")
	for _, want := range []string{id, `retired&lt;script&gt;��retired`, "Retired but still online on the tailnet"} {
		if !strings.Contains(body, want) {
			t.Errorf("enrollment page is missing safe retired Tailnet evidence %q", want)
		}
	}
	for _, forbidden := range []string{unsafeName, "\u202e", "\a"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("enrollment page disclosed retired Tailnet display name %q", forbidden)
		}
	}
}

func TestMachineIndexGETIsReadOnly(t *testing.T) {
	s, st := newServer(t)
	onlineMachine(t, st, "read-only-a")
	onlineMachine(t, st, "read-only-b")
	tables := []string{
		"machine_registry", "enrollment_tokens", "machine_checkins", "observed_state",
		"machine_identity_hints", "machine_state_history", "operator_idempotency", "audit_log",
		"desired_state", "jobs", "hub_events",
	}
	before := tableCounts(t, st, tables...)

	body := get(t, s, "/machines?lifecycle=active&limit=1")
	index := body[strings.Index(body, `<h2 id="machines"`):]
	if !strings.Contains(index, `<form method="get" action="/machines"`) || strings.Contains(index, `method="post"`) {
		t.Fatalf("machine index did not remain a GET-only read surface: %s", index)
	}
	if next := machineIndexNextHref(body); next != "" {
		u, err := url.Parse(next)
		if err != nil {
			t.Fatal(err)
		}
		get(t, s, u.RequestURI())
	}

	after := tableCounts(t, st, tables...)
	for _, table := range tables {
		if after[table] != before[table] {
			t.Errorf("GET /machines mutated %s: before=%d after=%d", table, before[table], after[table])
		}
	}
}

// TestMachineIndexDefaultsToActiveDevices: the device list opens on the
// devices that are still managed. Retired devices stay one choice away, and a
// list that shows both lifecycles says which rows are which.
func TestMachineIndexDefaultsToActiveDevices(t *testing.T) {
	s, st := newServer(t)
	activeID := onlineMachine(t, st, "lifecycle-active")
	pendingID, _, err := st.CreateEnrollTokenFor("lifecycle-pending", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	retiredID := onlineMachine(t, st, "lifecycle-retired")
	if err := st.RetireMachine(retiredID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	groupHeading := func(id string) string {
		return `<h3 class="table-group-heading">` + mustText(t, navigationLocaleEnglish, id) + `</h3>`
	}
	for _, test := range []struct {
		path     string
		heading  string
		selected string
		want     []string
		groups   []string
	}{
		{"/machines", "devices.heading.active", "active", []string{activeID, pendingID}, nil},
		{"/machines?lifecycle=active", "devices.heading.active", "active", []string{activeID, pendingID}, nil},
		{"/machines?lifecycle=retired", "devices.heading.retired", "retired", []string{retiredID}, nil},
		{"/machines?lifecycle=any", "devices.heading", "any", []string{activeID, pendingID, retiredID},
			[]string{"devices.filter.lifecycle.active", "devices.filter.lifecycle.retired"}},
	} {
		t.Run(test.path, func(t *testing.T) {
			body := getInLanguage(t, s, test.path, "en")
			ids := machineIndexRowIDs(t, body)
			sort.Strings(ids)
			want := append([]string(nil), test.want...)
			sort.Strings(want)
			if strings.Join(ids, ",") != strings.Join(want, ",") {
				t.Fatalf("rows=%v, want %v", ids, want)
			}
			heading := `<h2 id="machines" class="section-anchor" tabindex="-1">` + mustText(t, navigationLocaleEnglish, test.heading) + `</h2>`
			if !strings.Contains(body, heading) {
				t.Errorf("list is not headed %q", mustText(t, navigationLocaleEnglish, test.heading))
			}
			if !strings.Contains(body, `<option value="`+test.selected+`" selected>`) {
				t.Errorf("lifecycle filter does not show %q as chosen", test.selected)
			}
			if !showsEnglish(t, body, "devices.count", len(test.want), 3) {
				t.Errorf("count does not say %d of 3 devices", len(test.want))
			}
			if test.groups == nil {
				if strings.Contains(body, `class="table-group-heading"`) {
					t.Error("a list of one lifecycle repeats the heading per group")
				}
				return
			}
			active := strings.Index(body, groupHeading(test.groups[0]))
			retired := strings.Index(body, groupHeading(test.groups[1]))
			if active < 0 || retired < active ||
				strings.Index(body, `/machines/`+activeID+`"`) > retired ||
				strings.Index(body, `/machines/`+retiredID+`"`) < retired {
				t.Errorf("a list of both lifecycles does not head active rows before retired rows (active=%d retired=%d)", active, retired)
			}
		})
	}
}

// TestNeverReportedDeviceSaysWhetherItEnrolled: a registry entry that has not
// enrolled waits for its agent, while an enrolled agent that has gone quiet
// has not reported yet. The list, the dashboard and the device page all say
// which one it is, and never show the raw state.
func TestNeverReportedDeviceSaysWhetherItEnrolled(t *testing.T) {
	s, st := newServer(t)
	pendingID, _, err := st.CreateEnrollTokenFor("ticket-only", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	enrolledID := enroll(t, st, "enrolled-silent", time.Now().UTC())
	conflictID := onlineMachine(t, st, "conflicted")
	conflictObservation(t, st, conflictID)
	for _, tag := range []string{"en", "zh-Hant"} {
		locale := navigationLocale(tag)
		waiting := mustText(t, locale, "devices.state.waiting_to_enroll")
		silent := mustText(t, locale, "devices.state.not_reported_yet")
		conflict := mustText(t, locale, "devices.state.identity_conflict")
		rows := machineIndexRowsHTML(t, getInLanguage(t, s, "/machines", tag))
		for id, want := range map[string]string{pendingID: waiting, enrolledID: silent, conflictID: conflict} {
			start := strings.Index(rows, `/machines/`+id+`"`)
			if start < 0 {
				t.Fatalf("%s list has no row for %s", tag, id)
			}
			row := rows[start:]
			row = row[:strings.Index(row, "</tr>")]
			if !strings.Contains(row, `<span class="st">`+want+`</span>`) {
				t.Errorf("%s list row for %s does not say %q:\n%s", tag, id, want, row)
			}
		}
		dashboard := getInLanguage(t, s, "/", tag)
		for id, want := range map[string]string{pendingID: waiting, enrolledID: silent} {
			start := strings.Index(dashboard, `<a href="/machines/`+id+`">`)
			if start < 0 {
				t.Fatalf("%s dashboard has no registry row for %s", tag, id)
			}
			row := dashboard[start:]
			row = row[:strings.Index(row, "</tr>")]
			if !regexp.MustCompile(`<td class="st [a-z]+">` + regexp.QuoteMeta(want) + `</td>`).MatchString(row) {
				t.Errorf("%s dashboard row for %s does not say %q:\n%s", tag, id, want, row)
			}
		}
		for id, want := range map[string]string{pendingID: waiting, enrolledID: silent} {
			page := getInLanguage(t, s, "/machines/"+id, tag)
			h1 := page[strings.Index(page, "<h1>"):]
			h1 = h1[:strings.Index(h1, "</h1>")]
			if !strings.Contains(h1, want) {
				t.Errorf("%s device page heading for %s does not say %q: %s", tag, id, want, h1)
			}
		}
		for _, raw := range []string{"NeverReported", mustText(t, locale, "devices.state.never_reported")} {
			if at := strings.Index(rows, raw); at >= 0 {
				t.Errorf("%s list still names a device %q: %s", tag, raw, rows[max(0, at-200):at+len(raw)])
			}
		}
	}
}

func TestMachineIndexEmptyStates(t *testing.T) {
	for _, tc := range []struct {
		name, query         string
		retired, emptyFleet bool
	}{
		{"empty", "", false, true},
		{"filtered", "?state=Online", false, false},
		{"retired view", "?lifecycle=retired", false, false},
		{"only retired", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, st := newServer(t)
			if tc.retired {
				id := onlineMachine(t, st, "sample-host-1")
				if err := st.RetireMachine(id, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			for _, lang := range []string{"en", "zh-Hant"} {
				body := getInLanguage(t, s, "/machines"+tc.query, lang)
				rows := machineIndexRowsHTML(t, body)
				want, other := "devices.empty", "dashboard.headline.empty"
				if tc.emptyFleet {
					want, other = other, want
				}
				text := catalogText(t, lang, want)
				if strings.Count(body, text) != 1 || !strings.Contains(rows, text) || strings.Contains(body, catalogText(t, lang, other)) {
					t.Errorf("%s expected only %q in the device list", lang, text)
				}
				if strings.Contains(rows, `href="/machines/join">`+catalogText(t, lang, "dashboard.join_device")+`</a>`) != tc.emptyFleet {
					t.Errorf("%s join link does not match the empty fleet state", lang)
				}
			}
		})
	}
}
