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
	"github.com/TED-H-com/AI-Intune/internal/requestbudget"
)

func (h *hub) handleListOperatorArtifacts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseOperatorArtifactListRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	result, err := operator.NewWithArtifacts(h.store, h.artifactsDir).ListArtifacts(request, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidArtifactRead) {
			writeInvalidListQuery(w, operatorListArtifacts)
			return
		}
		log.Printf("failed to read operator artifact list: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read artifact list")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleGetOperatorArtifact(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "artifact detail takes no query parameters")
		return
	}
	// Artifact detail hashes the entire stored file.
	requestbudget.Allow(w, requestbudget.ArtifactVerification)
	result, err := operator.NewWithArtifacts(h.store, h.artifactsDir).
		ArtifactDetail(r.Context(), r.PathValue("sha256"), time.Now().UTC())
	if err != nil {
		switch {
		case errors.Is(err, operator.ErrArtifactNotFound):
			writeErr(w, http.StatusNotFound, "ARTIFACT_NOT_FOUND", "artifact not found")
		case errors.Is(err, operator.ErrInvalidArtifactRead):
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid artifact identity")
		default:
			log.Printf("failed to read operator artifact detail artifact=%q: %v", r.PathValue("sha256"), err)
			writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read artifact detail")
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseOperatorArtifactListRequest(r *http.Request) (operator.ArtifactListRequest, error) {
	if r == nil || r.URL == nil {
		return operator.ArtifactListRequest{}, errors.New("artifact list request is incomplete")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return operator.ArtifactListRequest{}, errors.New("artifact list does not accept an empty query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.ArtifactListRequest{}, errors.New("artifact list query encoding is invalid")
	}
	for key := range values {
		if key != "status" && key != "version" && key != "limit" && key != "cursor" {
			return operator.ArtifactListRequest{}, fmt.Errorf("artifact list does not accept query parameter %q", key)
		}
	}
	status, err := oneOperatorArtifactQueryValue(values, "status", 64)
	if err != nil {
		return operator.ArtifactListRequest{}, err
	}
	version, err := oneOperatorArtifactQueryValue(values, "version", 128)
	if err != nil {
		return operator.ArtifactListRequest{}, err
	}
	cursor, err := oneOperatorArtifactQueryValue(values, "cursor", 2048)
	if err != nil {
		return operator.ArtifactListRequest{}, err
	}
	request := operator.ArtifactListRequest{
		Status: operator.ArtifactReadStatus(status), Version: version, Cursor: cursor,
	}
	if request.Status != "" && request.Status != operator.ArtifactAvailableUnverified &&
		request.Status != operator.ArtifactUnavailable && request.Status != operator.ArtifactInvalid {
		return operator.ArtifactListRequest{}, errors.New("invalid artifact list status")
	}
	if raw, present := values["limit"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return operator.ArtifactListRequest{}, errors.New("artifact list limit must appear once and not be empty")
		}
		request.Limit, err = strconv.Atoi(raw[0])
		if err != nil {
			return operator.ArtifactListRequest{}, errors.New("artifact list limit must be a decimal integer")
		}
		if request.Limit < 1 || request.Limit > operator.MaxArtifactReadLimit {
			return operator.ArtifactListRequest{}, fmt.Errorf("artifact list limit must be between 1 and %d", operator.MaxArtifactReadLimit)
		}
	}
	return request, nil
}

func oneOperatorArtifactQueryValue(values url.Values, key string, maxBytes int) (string, error) {
	raw, present := values[key]
	if !present {
		return "", nil
	}
	if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) || len(raw[0]) > maxBytes {
		return "", fmt.Errorf("artifact list %s must appear once, not be empty and have no leading or trailing spaces", key)
	}
	return raw[0], nil
}
