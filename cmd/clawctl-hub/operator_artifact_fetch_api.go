package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/requestbudget"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type artifactFetchPreviewOperatorRequest struct {
	Name    *string `json:"name"`
	Version *string `json:"version"`
}

type artifactFetchCreateOperatorRequest struct {
	Name           *string `json:"name"`
	Version        *string `json:"version"`
	PreviewDigest  *string `json:"preview_digest"`
	ConfirmName    *string `json:"confirm_name"`
	ConfirmVersion *string `json:"confirm_version"`
	Reason         *string `json:"reason"`
}

func (h *hub) handlePreviewOperatorArtifactFetch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "artifact fetch preview takes no query parameters")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body artifactFetchPreviewOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	if body.Name == nil || body.Version == nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "artifact fetch preview must list name and version")
		return
	}
	// Preview verifies any matching artifact already in the store.
	requestbudget.Allow(w, requestbudget.ArtifactVerification)
	result, err := operator.NewWithArtifacts(h.store, h.artifactsDir).PreviewArtifactFetch(r.Context(),
		operator.ArtifactFetchPreviewRequest{Name: *body.Name, Version: *body.Version})
	if err != nil {
		writeOperatorArtifactFetchPreviewError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleCreateOperatorArtifactFetch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor := operatorActor(r)
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		h.rejectOperatorArtifactFetchTransport(w, r, actor, http.StatusBadRequest, "BAD_REQUEST",
			"artifact fetch create takes no query parameters")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		h.rejectOperatorArtifactFetchTransport(w, r, actor, http.StatusUnsupportedMediaType,
			"UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body artifactFetchCreateOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		h.rejectOperatorArtifactFetchTransport(w, r, actor, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	if body.Name == nil || body.Version == nil || body.PreviewDigest == nil ||
		body.ConfirmName == nil || body.ConfirmVersion == nil || body.Reason == nil {
		h.rejectOperatorArtifactFetchTransport(w, r, actor, http.StatusBadRequest, "BAD_REQUEST",
			"artifact fetch create must list every field")
		return
	}
	result, err := operator.NewWithArtifacts(h.store, h.artifactsDir).ApplyArtifactFetch(r.Context(),
		operator.ArtifactFetchApplyRequest{
			Name: *body.Name, Version: *body.Version, PreviewDigest: *body.PreviewDigest,
			ConfirmName: *body.ConfirmName, ConfirmVersion: *body.ConfirmVersion, Reason: *body.Reason,
			IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
		})
	if err != nil {
		writeOperatorArtifactFetchError(w, err)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusAccepted, result)
}

func (h *hub) handleListOperatorArtifactFetches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseOperatorArtifactFetchListRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	result, err := h.store.ListArtifactFetchOperations(request)
	if err != nil {
		if errors.Is(err, store.ErrArtifactFetchInvalid) {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid artifact fetch operation filter")
			return
		}
		log.Printf("failed to read artifact fetch operations: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read artifact fetch operations")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleGetOperatorArtifactFetch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "artifact fetch operation detail takes no query parameters")
		return
	}
	result, err := h.store.GetArtifactFetchOperation(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrArtifactFetchNotFound) {
			writeErr(w, http.StatusNotFound, "ARTIFACT_FETCH_NOT_FOUND", "artifact fetch operation not found")
			return
		}
		log.Printf("failed to read artifact fetch operation operation=%q: %v", r.PathValue("id"), err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read artifact fetch operation")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseOperatorArtifactFetchListRequest(r *http.Request) (store.ArtifactFetchListRequest, error) {
	if r == nil || r.URL == nil {
		return store.ArtifactFetchListRequest{}, errors.New("artifact fetch operation list request is incomplete")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return store.ArtifactFetchListRequest{}, errors.New("artifact fetch operation list does not accept an empty query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return store.ArtifactFetchListRequest{}, errors.New("artifact fetch operation query encoding is invalid")
	}
	for key := range values {
		if key != "state" && key != "name" && key != "version" && key != "limit" {
			return store.ArtifactFetchListRequest{}, fmt.Errorf("artifact fetch operation list does not accept query parameter %q", key)
		}
	}
	state, err := oneOperatorArtifactFetchQueryValue(values, "state", 32)
	if err != nil {
		return store.ArtifactFetchListRequest{}, err
	}
	name, err := oneOperatorArtifactFetchQueryValue(values, "name", 128)
	if err != nil {
		return store.ArtifactFetchListRequest{}, err
	}
	version, err := oneOperatorArtifactFetchQueryValue(values, "version", 128)
	if err != nil {
		return store.ArtifactFetchListRequest{}, err
	}
	request := store.ArtifactFetchListRequest{State: store.ArtifactFetchState(state), Name: name, Version: version}
	if request.State != "" && request.State != store.ArtifactFetchQueued && request.State != store.ArtifactFetchRunning &&
		request.State != store.ArtifactFetchSucceeded && request.State != store.ArtifactFetchFailed {
		return store.ArtifactFetchListRequest{}, errors.New("invalid artifact fetch operation state")
	}
	if raw, present := values["limit"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return store.ArtifactFetchListRequest{}, errors.New("artifact fetch operation limit must appear once and not be empty")
		}
		request.Limit, err = strconv.Atoi(raw[0])
		if err != nil || request.Limit < 1 || request.Limit > store.MaxArtifactFetchReadLimit {
			return store.ArtifactFetchListRequest{}, fmt.Errorf("artifact fetch operation limit must be between 1 and %d", store.MaxArtifactFetchReadLimit)
		}
	}
	return request, nil
}

func oneOperatorArtifactFetchQueryValue(values url.Values, key string, maxBytes int) (string, error) {
	raw, present := values[key]
	if !present {
		return "", nil
	}
	if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) || len(raw[0]) > maxBytes {
		return "", fmt.Errorf("artifact fetch operation %s must appear once, not be empty and have no leading or trailing spaces", key)
	}
	return raw[0], nil
}

func writeOperatorArtifactFetchPreviewError(w http.ResponseWriter, err error) {
	var upstream *artifact.UpstreamVersionError
	if errors.As(err, &upstream) {
		if sentence := upstream.OperatorSentence(); sentence != "" {
			writeErr(w, http.StatusConflict, "UPSTREAM_VERSION_UNAVAILABLE", sentence)
			return
		}
		writeErr(w, http.StatusBadGateway, "REGISTRY_RESPONSE_REJECTED", "registry metadata did not pass the intake policy")
		return
	}
	switch {
	case errors.Is(err, operator.ErrInvalidArtifactFetchPreview), errors.Is(err, artifact.ErrInvalidFetchRequest):
		writeErr(w, http.StatusBadRequest, "BAD_ARTIFACT_FETCH_REQUEST", "invalid artifact name or exact version")
	case errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusGatewayTimeout, "REGISTRY_TIMEOUT", "reading registry metadata timed out")
	case errors.Is(err, artifact.ErrRegistryUnreachable):
		writeErr(w, http.StatusBadGateway, "REGISTRY_UNREACHABLE",
			"the Hub could not reach the package source; check the Hub's outbound HTTPS and its HTTPS_PROXY setting, then preview again")
	case errors.Is(err, artifact.ErrVersionNotFound):
		writeErr(w, http.StatusNotFound, "VERSION_NOT_FOUND",
			"the package source has no such version; check the exact version, then preview again")
	case errors.Is(err, artifact.ErrRegistryPolicy), errors.Is(err, artifact.ErrMetadataInvalid),
		errors.Is(err, artifact.ErrMetadataTooLarge):
		writeErr(w, http.StatusBadGateway, "REGISTRY_RESPONSE_REJECTED", "registry metadata did not pass the intake policy")
	default:
		log.Printf("failed to create artifact fetch preview: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to create artifact fetch preview")
	}
}

func writeOperatorArtifactFetchError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrArtifactFetchPrepareFailed) {
		writeErr(w, http.StatusBadGateway, store.OperatorCodeArtifactFetchPrepareFailed,
			"registry metadata verification failed and the request was not queued; retry with the same key")
		return
	}
	status, code, detail := operator.HTTPError(err)
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if status == http.StatusInternalServerError {
		log.Printf("failed to create artifact fetch operation: %v", err)
	}
	writeErr(w, status, code, detail)
}

func (h *hub) rejectOperatorArtifactFetchTransport(w http.ResponseWriter, r *http.Request,
	actor operator.Actor, status int, code, detail string,
) {
	h.recordOperatorTransportRejection(r, actor, store.AuditEntry{
		Action: store.AuditArtifactFetch, Subject: "artifact fetch request",
	}, code, detail)
	writeErr(w, status, code, detail)
}
