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
)

func (h *hub) handleGetOperatorUpdates(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseOperatorUpdateReadRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	result, err := operator.NewWithArtifacts(h.store, h.artifactsDir).Updates(request, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidUpdateRead) {
			writeInvalidListQuery(w, operatorListUpdates)
			return
		}
		log.Printf("failed to read operator updates: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read updates")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseOperatorUpdateReadRequest(r *http.Request) (operator.UpdateReadRequest, error) {
	if r == nil || r.URL == nil {
		return operator.UpdateReadRequest{}, errors.New("updates request is incomplete")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return operator.UpdateReadRequest{}, errors.New("updates does not accept an empty query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.UpdateReadRequest{}, errors.New("updates query encoding is invalid")
	}
	for key := range values {
		if key != "channel" && key != "status" && key != "version" && key != "limit" && key != "cursor" {
			return operator.UpdateReadRequest{}, fmt.Errorf("updates does not accept query parameter %q", key)
		}
	}
	channel, err := oneOperatorUpdateQueryValue(values, "channel", 16)
	if err != nil {
		return operator.UpdateReadRequest{}, err
	}
	if channel != "" && channel != "canary" && channel != "stable" {
		return operator.UpdateReadRequest{}, errors.New("updates channel must be canary or stable")
	}
	status, err := oneOperatorUpdateQueryValue(values, "status", 64)
	if err != nil {
		return operator.UpdateReadRequest{}, err
	}
	if status != "" && status != string(operator.ArtifactAvailableUnverified) &&
		status != string(operator.ArtifactUnavailable) && status != string(operator.ArtifactInvalid) {
		return operator.UpdateReadRequest{}, errors.New("invalid updates artifact status")
	}
	version, err := oneOperatorUpdateQueryValue(values, "version", 128)
	if err != nil {
		return operator.UpdateReadRequest{}, err
	}
	cursor, err := oneOperatorUpdateQueryValue(values, "cursor", 2048)
	if err != nil {
		return operator.UpdateReadRequest{}, err
	}
	request := operator.UpdateReadRequest{
		Channel: channel, Status: operator.ArtifactReadStatus(status), Version: version, Cursor: cursor,
	}
	if raw, present := values["limit"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return operator.UpdateReadRequest{}, errors.New("updates limit must appear once and not be empty")
		}
		request.Limit, err = strconv.Atoi(raw[0])
		if err != nil || request.Limit < 1 || request.Limit > operator.MaxArtifactReadLimit {
			return operator.UpdateReadRequest{}, fmt.Errorf("updates limit must be between 1 and %d", operator.MaxArtifactReadLimit)
		}
	}
	return request, nil
}

func oneOperatorUpdateQueryValue(values url.Values, key string, maxBytes int) (string, error) {
	raw, present := values[key]
	if !present {
		return "", nil
	}
	if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) || len(raw[0]) > maxBytes {
		return "", fmt.Errorf("updates %s must appear once, not be empty and have no leading or trailing spaces", key)
	}
	return raw[0], nil
}
