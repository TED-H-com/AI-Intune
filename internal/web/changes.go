package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

const changeWebPageLimit = operator.DefaultChangeReadLimit

type changePageView struct {
	Result       operator.ChangeListResult
	RetryMessage localizedText
	RetryHref    string

	MachineID string
	Kinds     []changeKindFilter
	Subject   string
	From      string
	To        string
	Limit     int

	HasFilters       bool
	CoveragePartial  bool
	CoverageMessages []localizedText
	Rows             []changeRowView
	NextHref         string
	FirstPageHref    string
}

type changeKindFilter struct {
	Value    string
	Label    displayText
	Selected bool
}

type changeRowView struct {
	Item        operator.ChangeItem
	MachineID   string
	MachineHref string
	KindLabel   displayText
	Semantics   displayText
	Baseline    displayText
	Severity    string
	Before      changeEvidenceView
	After       changeEvidenceView
}

type changeEvidenceView struct {
	Unavailable localizedText
	Fields      []changeEvidenceField
}

type changeEvidenceField struct {
	Label localizedText
	Value displayText
}

// changesPage is only an SSR adapter over operator.Service. Raw Store
// observation payloads never cross this boundary: the page consumes the same
// typed allowlist used by the operator API and CLI.
func (s *Server) changesPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseChangePageRequest(r)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, changePageRefusal(r))
		return
	}

	now := time.Now().UTC()
	result, err := s.operator.ListChangesContext(r.Context(), request, now)
	if err != nil {
		if !s.writeChangePageReadError(w, r, err) {
			log.Printf("failed to read Changes page: %v", err)
			localizedHTTPError(w, r, http.StatusInternalServerError, localized("history.changes.read_failed"))
		}
		return
	}

	view := buildChangePage(request, result)
	s.render(w, r, "changes.html", page{
		Title: "變更", TitleText: localized("history.changes.heading"), Nav: "changes",
		Now: now.Local().Format("2006-01-02 15:04"), Changes: view,
	})
}

func (s *Server) writeChangePageReadError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, operator.ErrInvalidChangeRead):
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("history.changes.invalid_query"))
	case errors.Is(err, operator.ErrChangeReadTraversalGone):
		s.renderQueryRefusal(w, r, http.StatusGone, localized("history.changes.gone"))
	case errors.Is(err, operator.ErrChangeReadTooBroad):
		s.renderQueryRefusal(w, r, http.StatusUnprocessableEntity, localized("history.changes.too_broad"))
	case errors.Is(err, operator.ErrChangeReadBusy):
		s.renderChangeRetry(w, r, http.StatusTooManyRequests, localized("history.changes.busy"))
	case errors.Is(err, operator.ErrChangeReadTimedOut):
		s.renderChangeRetry(w, r, http.StatusServiceUnavailable, localized("history.changes.timed_out"))
	default:
		return false
	}
	return true
}

func (s *Server) renderChangeRetry(w http.ResponseWriter, r *http.Request, status int, message localizedText) {
	w.Header().Set("Retry-After", "1")
	s.renderStatus(w, r, status, "changes.html", page{
		TitleText: localized("history.changes.heading"), Nav: "changes",
		Now:     time.Now().Format("2006-01-02 15:04"),
		Changes: &changePageView{RetryMessage: message, RetryHref: r.URL.RequestURI()},
	})
}

func parseChangePageRequest(r *http.Request) (operator.ChangeListRequest, error) {
	if r == nil || r.URL == nil {
		return operator.ChangeListRequest{}, errors.New("missing Changes URL")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return operator.ChangeListRequest{}, errors.New("empty Changes query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.ChangeListRequest{}, errors.New("invalid Changes query encoding")
	}
	allowed := map[string]bool{
		"machine_id": true, "kind": true, "subject": true, "from": true,
		"to": true, "limit": true, "cursor": true,
	}
	for key := range values {
		if !allowed[key] {
			return operator.ChangeListRequest{}, fmt.Errorf("unknown Changes query %q", key)
		}
	}

	request := operator.ChangeListRequest{Limit: changeWebPageLimit}
	request.MachineID, err = changeWebValue(values, "machine_id", 256, true)
	if err != nil {
		return operator.ChangeListRequest{}, err
	}
	request.Subject, err = changeWebValue(values, "subject", 256, true)
	if err != nil {
		return operator.ChangeListRequest{}, err
	}
	request.Cursor, err = changeWebValue(values, "cursor", 4096, false)
	if err != nil {
		return operator.ChangeListRequest{}, err
	}

	if rawKinds, present := values["kind"]; present {
		known := operator.ChangeKinds()
		if len(rawKinds) == 0 || len(rawKinds) > len(known) {
			return operator.ChangeListRequest{}, errors.New("invalid Changes kind filters")
		}
		allowedKinds := make(map[string]bool, len(known))
		for _, kind := range known {
			allowedKinds[kind] = true
		}
		seen := make(map[string]bool, len(rawKinds))
		for _, kind := range rawKinds {
			if kind == "" || kind != strings.TrimSpace(kind) || !utf8.ValidString(kind) ||
				!allowedKinds[kind] || seen[kind] {
				return operator.ChangeListRequest{}, errors.New("Changes kind filters must be canonical and unique")
			}
			seen[kind] = true
		}
		// Canonical order makes every continuation URL and filter digest stable,
		// independent of the checkbox order sent by a client.
		for _, kind := range known {
			if seen[kind] {
				request.Kinds = append(request.Kinds, kind)
			}
		}
	}

	for _, field := range []struct {
		name   string
		target **time.Time
	}{
		{"from", &request.From}, {"to", &request.To},
	} {
		raw, err := changeWebValue(values, field.name, 64, true)
		if err != nil {
			return operator.ChangeListRequest{}, err
		}
		if raw == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil || parsed.Nanosecond() != 0 || parsed.Format(time.RFC3339) != raw {
			return operator.ChangeListRequest{}, fmt.Errorf("invalid Changes %s time", field.name)
		}
		parsed = parsed.UTC()
		*field.target = &parsed
	}

	if _, present := values["limit"]; present {
		value, err := changeWebValue(values, "limit", 3, false)
		if err != nil {
			return operator.ChangeListRequest{}, err
		}
		request.Limit, err = strconv.Atoi(value)
		if err != nil || request.Limit < 1 || request.Limit > operator.MaxChangeReadLimit ||
			strconv.Itoa(request.Limit) != value {
			return operator.ChangeListRequest{}, errors.New("invalid Changes page limit")
		}
	}
	if err := operator.ValidateChangeListRequest(request); err != nil {
		return operator.ChangeListRequest{}, err
	}
	return request, nil
}

// changeWebValue accepts empty values only for optional native GET form
// inputs. Cursor, enums, and limit remain strict, and every scalar remains
// singular, bounded, canonical UTF-8 without control/format characters.
func changeWebValue(values url.Values, name string, maxBytes int, allowEmpty bool) (string, error) {
	raw, present := values[name]
	if !present {
		return "", nil
	}
	if len(raw) != 1 || (!allowEmpty && raw[0] == "") || raw[0] != strings.TrimSpace(raw[0]) ||
		len(raw[0]) > maxBytes || !utf8.ValidString(raw[0]) {
		return "", fmt.Errorf("invalid Changes query %q", name)
	}
	for _, char := range raw[0] {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			return "", fmt.Errorf("invalid Changes query %q", name)
		}
	}
	return raw[0], nil
}

func buildChangePage(request operator.ChangeListRequest, result operator.ChangeListResult) *changePageView {
	selected := make(map[string]bool, len(request.Kinds))
	for _, kind := range request.Kinds {
		selected[kind] = true
	}
	view := &changePageView{
		Result: result, MachineID: request.MachineID, Subject: request.Subject,
		From: changeWebTime(&result.Window.From), To: changeWebTime(&result.Window.To), Limit: request.Limit,
		HasFilters: request.MachineID != "" || len(request.Kinds) > 0 || request.Subject != "" ||
			request.From != nil || request.To != nil || request.Limit != changeWebPageLimit || request.Cursor != "",
	}
	for _, kind := range operator.ChangeKinds() {
		view.Kinds = append(view.Kinds, changeKindFilter{
			Value: kind, Label: codeText(changeKindIDs, kind), Selected: selected[kind],
		})
	}
	view.CoveragePartial, view.CoverageMessages = changeCoverageMessages(result.Coverage)
	for _, item := range result.Items {
		view.Rows = append(view.Rows, buildChangeRow(item))
	}

	// A continuation URL names the effective window explicitly. This keeps the
	// visible query and the cursor's frozen window aligned, and gives the first-
	// page recovery link the exact same comparison boundary.
	linkRequest := request
	from, to := result.Window.From.UTC(), result.Window.To.UTC()
	linkRequest.From, linkRequest.To = &from, &to
	if result.NextCursor != nil {
		view.NextHref = changeWebURL(linkRequest, *result.NextCursor)
	}
	if request.Cursor != "" {
		view.FirstPageHref = changeWebURL(linkRequest, "")
	}
	return view
}

func changeWebURL(request operator.ChangeListRequest, cursor string) string {
	values := make(url.Values)
	if request.MachineID != "" {
		values.Set("machine_id", request.MachineID)
	}
	for _, kind := range request.Kinds {
		values.Add("kind", kind)
	}
	if request.Subject != "" {
		values.Set("subject", request.Subject)
	}
	if request.From != nil {
		values.Set("from", changeWebTime(request.From))
	}
	if request.To != nil {
		values.Set("to", changeWebTime(request.To))
	}
	values.Set("limit", strconv.Itoa(request.Limit))
	if cursor != "" {
		values.Set("cursor", cursor)
	}
	return "/reports/changes?" + values.Encode()
}

func changeWebTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func buildChangeRow(item operator.ChangeItem) changeRowView {
	row := changeRowView{
		Item: item, KindLabel: codeText(changeKindIDs, item.Kind),
		Semantics: codeText(changeSemanticsIDs, item.Semantics),
		Baseline:  codeText(changeBaselineIDs, item.BaselineStatus),
		Before:    changeEvidence(item.Kind, item.Before, localized("history.changes.evidence.no_baseline")),
		After:     changeEvidence(item.Kind, item.After, localized("history.changes.evidence.no_after")),
	}
	if item.MachineID != nil {
		row.MachineID = *item.MachineID
		row.MachineHref = "/machines/" + url.PathEscape(*item.MachineID)
	}
	if item.Severity != nil {
		row.Severity = strconv.Itoa(*item.Severity)
	}
	return row
}

func changeEvidence(kind string, value *operator.ChangeValue, absent localizedText) changeEvidenceView {
	view := changeEvidenceView{Unavailable: absent}
	if value == nil {
		return view
	}
	add := func(label string, shown displayText) {
		view.Fields = append(view.Fields, changeEvidenceField{Label: localized(label), Value: shown})
	}
	addString := func(label string, candidate *string) {
		if candidate == nil {
			return
		}
		if *candidate == "" {
			add(label, localized("history.changes.evidence.empty_string"))
			return
		}
		add(label, verbatimText(*candidate))
	}
	addBool := func(label string, candidate *bool) {
		if candidate != nil {
			add(label, verbatimText(strconv.FormatBool(*candidate)))
		}
	}
	addInt := func(label string, candidate *int) {
		if candidate != nil {
			add(label, verbatimText(strconv.Itoa(*candidate)))
		}
	}

	switch kind {
	case operator.ChangeKindState:
		if value.State != nil {
			stateValue := string(*value.State)
			addString("history.changes.field.state", &stateValue)
		}
	case operator.ChangeKindRegistry:
		addString("history.changes.field.lifecycle", value.Lifecycle)
	case operator.ChangeKindIdentity:
		addString("history.changes.field.os", value.OS)
		addString("history.changes.field.kernel", value.Kernel)
		addString("history.changes.field.arch", value.Arch)
		addBool("history.changes.field.linger", value.LingerEnabled)
	case operator.ChangeKindCredential:
		if value.Status != nil {
			if *value.Status == model.CredFailed {
				add("history.changes.field.credential_status", localized(credentialStatusLabelID(*value.Status, value.FailureSource)))
			} else {
				status := string(*value.Status)
				addString("history.changes.field.credential_status", &status)
			}
		}
		if value.ExpiresAt != nil {
			expires := value.ExpiresAt.UTC().Format(time.RFC3339)
			addString("history.changes.field.expires_at", &expires)
		}
	case operator.ChangeKindCLITool:
		addBool("history.changes.field.present", value.Present)
		addBool("history.changes.field.on_path", value.OnPath)
		addString("history.changes.field.version_reported", value.VersionReported)
		addString("history.changes.field.version_package", value.VersionPackageJSON)
		addBool("history.changes.field.version_disagree", value.VersionSourcesDisagree)
		addString("history.changes.field.daemon_reach", value.DaemonReach)
		addBool("history.changes.field.install_mismatch", value.RunningInstallMismatch)
	case operator.ChangeKindSystemd:
		if value.Measured != nil && !*value.Measured {
			// ⚠ 這是「沒有量到」的安全型別值，不可落成代表資料不安全的 Unavailable 文案。
			add("history.changes.field.present", localized("history.changes.evidence.not_measured"))
		} else {
			addBool("history.changes.field.present", value.Present)
		}
		addString("history.changes.field.active_state", value.ActiveState)
		addString("history.changes.field.sub_state", value.SubState)
		addInt("history.changes.field.restarts", value.Restarts)
	case operator.ChangeKindOpenClaw:
		addBool("history.changes.field.present", value.Present)
		addString("history.changes.field.cli_version", value.CLIVersion)
		addString("history.changes.field.gateway_version", value.GatewayVersion)
		addString("history.changes.field.upstream_version", value.UpstreamVersion)
	}
	if len(view.Fields) == 0 {
		view.Unavailable = localized("history.changes.evidence.no_typed")
	}
	return view
}

func changeCoverageMessages(coverage operator.ChangeCoverage) (bool, []localizedText) {
	incomplete := func(status string) bool {
		return status != "complete" && status != operator.ChangeCoverageNotApplicable
	}
	observationPartial := incomplete(coverage.ObservationHistory) || coverage.ObservationRowsPruned > 0 ||
		coverage.ObservationPrunedBefore != nil || coverage.LastObservationPrunedAt != nil
	partial := observationPartial || incomplete(coverage.RegistryHistory) ||
		incomplete(coverage.StateHistory) ||
		coverage.MalformedTimestampRows > 0 || coverage.UnplaceableTimestampRows > 0 || len(coverage.Issues) > 0
	messages := make([]localizedText, 0, 8+len(coverage.Issues))
	if observationPartial {
		messages = append(messages, localized("history.changes.coverage.observation_partial"))
	}
	if coverage.ObservationRowsPruned > 0 {
		messages = append(messages, localized("history.changes.coverage.rows_pruned", coverage.ObservationRowsPruned))
	}
	if coverage.ObservationPrunedBefore != nil {
		messages = append(messages, localized("history.changes.coverage.pruned_before", changeWebTime(coverage.ObservationPrunedBefore)))
	}
	if coverage.LastObservationPrunedAt != nil {
		messages = append(messages, localized("history.changes.coverage.last_prune", changeWebTime(coverage.LastObservationPrunedAt)))
	}
	if incomplete(coverage.RegistryHistory) {
		message := localized("history.changes.coverage.registry_untracked")
		if coverage.RegistryHistoryStartedAt != nil {
			message = localized("history.changes.coverage.registry_since", changeWebTime(coverage.RegistryHistoryStartedAt))
		}
		messages = append(messages, message)
	}
	if incomplete(coverage.StateHistory) {
		message := localized("history.changes.coverage.state_untracked")
		if coverage.StateHistoryStartedAt != nil {
			message = localized("history.changes.coverage.state_since", changeWebTime(coverage.StateHistoryStartedAt))
		}
		messages = append(messages, message)
	}
	if coverage.MalformedTimestampRows > 0 {
		messages = append(messages, localized("history.changes.coverage.malformed", coverage.MalformedTimestampRows))
	}
	if coverage.UnplaceableTimestampRows > 0 {
		messages = append(messages, localized("history.changes.coverage.unplaceable", coverage.UnplaceableTimestampRows))
	}
	for _, issue := range coverage.Issues {
		messages = append(messages, localized("history.changes.coverage.issue", issue))
	}
	if partial && len(messages) == 0 {
		messages = append(messages, localized("history.changes.coverage.incomplete"))
	}
	return partial, messages
}
