package web

import (
	"net/http"
	"net/url"
	"regexp"
	"sort"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// maxRefusalTrialKeys bounds the trials of refusedQueryKeys. Each page accepts
// fewer distinct keys than this and refuses unknown ones. For a longer query,
// removing a single key cannot make the link valid.
const maxRefusalTrialKeys = 16

// refusedQueryKeys lists the query keys whose removal alone makes valid accept
// the link. A refusal names a filter only when that filter is the cause: a key
// that merely appears in a refused link is not evidence against it.
func refusedQueryKeys(r *http.Request, valid func(*http.Request) bool) []string {
	if r == nil || r.URL == nil {
		return nil
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) > maxRefusalTrialKeys {
		return nil
	}
	var keys []string
	for key := range query {
		rest := url.Values{}
		for name, values := range query {
			if name != key {
				rest[name] = values
			}
		}
		trial := r.Clone(r.Context())
		link := *r.URL
		link.RawQuery, link.ForceQuery = rest.Encode(), false
		trial.URL = &link
		if valid(trial) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// A key reaches the page only as the name of a filter, never as free text.
var printableQueryKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// queryKeyRefusal names the one refused key that has no sentence of its own.
func queryKeyRefusal(keys []string, fallback localizedText) localizedText {
	if len(keys) == 1 && printableQueryKey.MatchString(keys[0]) {
		return localized("link.key_refused", keys[0])
	}
	return fallback
}

// machineIndexRefusal says which device list filter a link was refused for.
func machineIndexRefusal(r *http.Request) localizedText {
	keys := refusedQueryKeys(r, func(trial *http.Request) bool {
		_, err := parseMachineIndexRequest(trial)
		return err == nil
	})
	if len(keys) == 1 {
		switch keys[0] {
		case "state":
			return queryFilterText("link.machine_states")
		case "reporting":
			return queryFilterText("link.machine_reporting")
		case "limit":
			return queryFilterText("link.machine_limit")
		case "lifecycle", "channel":
			return queryFilterText("link.machine_filters")
		case "section":
			return queryFilterText("link.machine_sections")
		case "machines":
			return queryFilterText("link.machine_views")
		}
	}
	return queryKeyRefusal(keys, localized("errors.devices_query"))
}

func auditPageRefusal(r *http.Request) localizedText {
	keys := refusedQueryKeys(r, func(trial *http.Request) bool {
		request, err := parseAuditPageRequest(trial)
		return err == nil && operator.ValidateAuditListRequest(request) == nil
	})
	if len(keys) == 1 {
		switch keys[0] {
		case "limit":
			return localized("history.audit.limit", operator.MaxAuditReadLimit)
		case "outcome", "denials":
			return queryFilterText("history.audit.invalid_query")
		}
	}
	return queryKeyRefusal(keys, localized("history.audit.invalid_filters"))
}

// changePageRefusal says which Changes filter a link was refused for. The
// period is two keys, and either one can put the window out of range.
func changePageRefusal(r *http.Request) localizedText {
	keys := refusedQueryKeys(r, func(trial *http.Request) bool {
		_, err := parseChangePageRequest(trial)
		return err == nil
	})
	period := len(keys) > 0
	for _, key := range keys {
		period = period && (key == "from" || key == "to")
	}
	switch {
	case period:
		return localized("link.changes.period")
	case len(keys) == 1 && keys[0] == "kind":
		return queryFilterText("link.change_kinds")
	}
	return queryKeyRefusal(keys, localized("history.changes.invalid_query"))
}

// Query values must match the URL in both languages. Localize the surrounding
// sentence and list separators, and use the display labels for booleans.
func queryFilterText(id string, args ...any) localizedText {
	switch id {
	case "link.machine_states":
		var choices localizedList
		for _, value := range state.AllStates {
			choices = append(choices, value)
		}
		return localized(id, choices)
	case "link.machine_reporting":
		return localized(id, localizedList{localized("devices.filter.any"), localized("devices.filter.reporting.true"), localized("devices.filter.reporting.false"), localized("devices.filter.reporting.unknown")})
	case "link.machine_limit":
		return localized(id, operator.MaxMachineReadLimit)
	case "link.machine_filters":
		return localized(id, localizedList{"active", "retired", "any"}, localizedList{"canary", "stable", "none", "any"})
	case "link.machine_sections":
		return localized(id, localizedList{"fleet-kpis", "machines", "findings"})
	case "link.machine_views":
		return localized(id, localizedList{"managed", "reporting", "attention"})
	case "history.audit.invalid_query":
		return localized(id, localizedList{"ok", "failed"}, localizedList{"sampled", "all"})
	case "jobs.query.section":
		return localized(id, localizedList{"agent-overview", "job-ledger"})
	case "jobs.query.state":
		var choices localizedList
		for _, value := range deploy.AllJobStates {
			choices = append(choices, value)
		}
		return localized(id, append(args, choices)...)
	case "link.change_kinds":
		return localized(id, localizedList{"state", "registry", "identity", "credential", "cli_tool", "systemd", "openclaw"})
	case "link.categories":
		return localized(id, localizedList{"app-update-backups", "installer-leftovers", "release-build-directories", "unused-docker-images", "caches-models", "orphaned-processes", "agent-session-stores", "duplicate-archives"})
	case "link.operations":
		return localized(id, localizedList{"quarantine", "delete", "restore", "safe-clean", "reject", "usage-recommendation-v1"})
	case "link.views.apps":
		return localized(id, localizedList{"overview", "openclaw", "store", "profiles", "assignments", "artifacts", "fetch", "operations"})
	case "link.views.deployments":
		return localized(id, localizedList{"all", "active", "stuck", "finished", "new"}, localizedList{"deployment-ledger", "deployment-new"})
	case "link.sections.updates":
		return localized(id, localizedList{"artifacts", "channel-canary", "channel-stable"})
	case "link.approvals":
		return localized(id, localizedList{"pending", "approved", "rejected", "expired", "consumed"})
	case "link.confidence":
		return localized(id, localizedList{"high", "medium", "low"})
	default:
		return localized(id, args...)
	}
}
