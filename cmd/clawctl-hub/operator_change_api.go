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
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func (h *hub) handleListOperatorChanges(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseOperatorChangeListRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid changes query")
		return
	}
	result, err := operator.New(h.store).ListChangesContext(r.Context(), request, time.Now().UTC())
	if err != nil {
		if !writeOperatorChangeReadError(w, err) {
			log.Printf("failed to read operator changes: %v", err)
			writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read changes")
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeOperatorChangeReadError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, operator.ErrInvalidChangeRead):
		writeInvalidListQuery(w, operatorListChanges)
	case errors.Is(err, operator.ErrChangeReadTraversalGone):
		writeErr(w, http.StatusGone, "CHANGE_TRAVERSAL_GONE", "retention invalidated this changes traversal; read again from the first page")
	case errors.Is(err, operator.ErrChangeReadTooBroad):
		writeErr(w, http.StatusUnprocessableEntity, "CHANGE_READ_TOO_BROAD", "changes query exceeds the safe cost limit; shorten the window or add a machine, kind or subject filter")
	case errors.Is(err, operator.ErrChangeReadBusy):
		w.Header().Set("Retry-After", "1")
		writeErr(w, http.StatusTooManyRequests, "CHANGE_READ_BUSY", "Change history is busy. Try again in a few seconds.")
	case errors.Is(err, operator.ErrChangeReadTimedOut):
		w.Header().Set("Retry-After", "1")
		writeErr(w, http.StatusServiceUnavailable, "CHANGE_READ_TIMEOUT", "The query timed out. Shorten the window or add filters, then try again.")
	default:
		return false
	}
	return true
}

func parseOperatorChangeListRequest(r *http.Request) (operator.ChangeListRequest, error) {
	if r == nil || r.URL == nil {
		return operator.ChangeListRequest{}, errors.New("changes request is incomplete")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return operator.ChangeListRequest{}, errors.New("changes does not accept an empty query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.ChangeListRequest{}, errors.New("changes query encoding is invalid")
	}
	allowed := map[string]bool{
		"machine_id": true, "kind": true, "subject": true, "from": true,
		"to": true, "limit": true, "cursor": true,
	}
	for key := range values {
		if !allowed[key] {
			return operator.ChangeListRequest{}, fmt.Errorf("changes does not accept query parameter %q", key)
		}
	}
	request := operator.ChangeListRequest{}
	if request.MachineID, err = oneOperatorChangeQueryValue(values, "machine_id", 256); err != nil {
		return operator.ChangeListRequest{}, err
	}
	if request.Subject, err = oneOperatorChangeQueryValue(values, "subject", 256); err != nil {
		return operator.ChangeListRequest{}, err
	}
	if request.Cursor, err = oneOperatorChangeQueryValue(values, "cursor", 4096); err != nil {
		return operator.ChangeListRequest{}, err
	}
	if raw, present := values["kind"]; present {
		if len(raw) == 0 || len(raw) > len(operator.ChangeKinds()) {
			return operator.ChangeListRequest{}, errors.New("changes kind count is invalid")
		}
		known := make(map[string]bool, len(operator.ChangeKinds()))
		for _, kind := range operator.ChangeKinds() {
			known[kind] = true
		}
		seen := make(map[string]bool, len(raw))
		for _, kind := range raw {
			if !known[kind] || seen[kind] {
				return operator.ChangeListRequest{}, errors.New("changes kind must be canonical and must not repeat")
			}
			seen[kind] = true
			request.Kinds = append(request.Kinds, kind)
		}
	}
	if raw, present := values["limit"]; present {
		if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], 3) {
			return operator.ChangeListRequest{}, errors.New("changes limit must appear once as a canonical integer")
		}
		request.Limit, err = strconv.Atoi(raw[0])
		if err != nil || strconv.Itoa(request.Limit) != raw[0] ||
			request.Limit < 1 || request.Limit > operator.MaxChangeReadLimit {
			return operator.ChangeListRequest{}, fmt.Errorf("changes limit must be between 1 and %d", operator.MaxChangeReadLimit)
		}
	}
	for _, field := range []struct {
		name   string
		target **time.Time
	}{
		{"from", &request.From}, {"to", &request.To},
	} {
		raw, present := values[field.name]
		if !present {
			continue
		}
		if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], 64) {
			return operator.ChangeListRequest{}, fmt.Errorf("changes %s must appear once and not be empty", field.name)
		}
		parsed, parseErr := time.Parse(time.RFC3339, raw[0])
		if parseErr != nil || parsed.Nanosecond() != 0 || parsed.Format(time.RFC3339) != raw[0] {
			return operator.ChangeListRequest{}, fmt.Errorf("changes %s must be second-precision RFC3339", field.name)
		}
		parsed = parsed.UTC()
		*field.target = &parsed
	}
	if err := operator.ValidateChangeListRequest(request); err != nil {
		return operator.ChangeListRequest{}, err
	}
	return request, nil
}

func oneOperatorChangeQueryValue(values url.Values, name string, maxBytes int) (string, error) {
	raw, present := values[name]
	if !present {
		return "", nil
	}
	if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], maxBytes) {
		return "", fmt.Errorf("changes %s must appear once, not be empty and have no leading or trailing spaces", name)
	}
	return raw[0], nil
}

func validOperatorChangeQueryText(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return false
	}
	for _, char := range value {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			return false
		}
	}
	return true
}
