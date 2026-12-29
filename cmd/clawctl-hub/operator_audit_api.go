package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) handleListOperatorAuditEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseOperatorAuditListRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	result, err := operator.New(h.store).ListAuditContext(r.Context(), request, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidAuditRead) {
			writeInvalidListQuery(w, operatorListAudit)
			return
		}
		log.Printf("failed to read operator audit events: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read audit events")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseOperatorAuditListRequest(r *http.Request) (operator.AuditListRequest, error) {
	if r == nil || r.URL == nil {
		return operator.AuditListRequest{}, errors.New("audit request is incomplete")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return operator.AuditListRequest{}, errors.New("audit list does not accept an empty query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.AuditListRequest{}, errors.New("audit query encoding is invalid")
	}
	allowed := map[string]bool{
		"audit_id": true, "machine_id": true, "action": true, "outcome": true, "principal": true,
		"capability": true, "source_kind": true, "correlation": true,
		"from": true, "to": true, "denials": true, "limit": true, "cursor": true,
	}
	for key := range values {
		if !allowed[key] {
			return operator.AuditListRequest{}, fmt.Errorf("audit list does not accept query parameter %q", key)
		}
	}
	request := operator.AuditListRequest{}
	if value, err := oneOperatorAuditQueryValue(values, "audit_id", 19); err != nil {
		return request, err
	} else if value != "" {
		request.AuditID, err = operator.ParseAuditID(value)
		if err != nil {
			return request, err
		}
	}
	for _, field := range []struct {
		name   string
		max    int
		target *string
	}{
		{"machine_id", 256, &request.MachineID},
		{"principal", 512, &request.Principal},
		{"capability", 512, &request.Capability},
		{"source_kind", 128, &request.SourceKind},
		{"correlation", 256, &request.Correlation},
		{"cursor", 2048, &request.Cursor},
	} {
		value, err := oneOperatorAuditQueryValue(values, field.name, field.max)
		if err != nil {
			return operator.AuditListRequest{}, err
		}
		*field.target = value
	}
	if raw, present := values["action"]; present {
		if len(raw) == 0 || len(raw) > store.AuditActionCount() {
			return operator.AuditListRequest{}, errors.New("audit action count is invalid")
		}
		seen := make(map[store.AuditAction]bool, len(raw))
		for _, value := range raw {
			action := store.AuditAction(value)
			if !store.IsKnownAuditAction(action) || seen[action] {
				return operator.AuditListRequest{}, errors.New("audit action must be a canonical action and must not repeat")
			}
			seen[action] = true
			request.Actions = append(request.Actions, action)
		}
	}
	outcome, err := oneOperatorAuditQueryValue(values, "outcome", 16)
	if err != nil {
		return operator.AuditListRequest{}, err
	}
	request.Outcome = store.AuditOutcome(outcome)
	if request.Outcome != "" && request.Outcome != store.AuditOutcomeOK && request.Outcome != store.AuditOutcomeFailed {
		return operator.AuditListRequest{}, errors.New("audit outcome must be ok or failed")
	}
	denials, err := oneOperatorAuditQueryValue(values, "denials", 16)
	if err != nil {
		return operator.AuditListRequest{}, err
	}
	request.Denials = operator.AuditDenialMode(denials)
	if request.Denials != "" && request.Denials != operator.AuditDenialsSampled && request.Denials != operator.AuditDenialsAll {
		return operator.AuditListRequest{}, errors.New("audit denials must be sampled or all")
	}
	for _, field := range []struct {
		name   string
		target **time.Time
	}{
		{"from", &request.From},
		{"to", &request.To},
	} {
		raw, err := oneOperatorAuditQueryValue(values, field.name, 64)
		if err != nil {
			return operator.AuditListRequest{}, err
		}
		if raw == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil || parsed.Nanosecond() != 0 {
			return operator.AuditListRequest{}, fmt.Errorf("audit %s must be second-precision RFC3339", field.name)
		}
		parsed = parsed.UTC()
		*field.target = &parsed
	}
	if request.From != nil && request.To != nil && request.From.After(*request.To) {
		return operator.AuditListRequest{}, errors.New("audit from must not be later than to")
	}
	if raw, present := values["limit"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return operator.AuditListRequest{}, errors.New("audit limit must appear once and not be empty")
		}
		request.Limit, err = strconv.Atoi(raw[0])
		if err != nil || request.Limit < 1 || request.Limit > operator.MaxAuditReadLimit {
			return operator.AuditListRequest{}, fmt.Errorf("audit limit must be between 1 and %d", operator.MaxAuditReadLimit)
		}
	}
	return request, nil
}

func oneOperatorAuditQueryValue(values url.Values, key string, maxBytes int) (string, error) {
	raw, present := values[key]
	if !present {
		return "", nil
	}
	if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) || len(raw[0]) > maxBytes {
		return "", fmt.Errorf("audit %s must appear once, not be empty and have no leading or trailing spaces", key)
	}
	return raw[0], nil
}
