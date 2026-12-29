package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The file credential grants only errors:read and is never an operator principal.
func (h *hub) errorRoutes(mux *http.ServeMux) []string {
	enabled := h.operatorReportService().ErrorIngestEnabled()
	token, err := os.ReadFile(os.Getenv("ERROR_READ_TOKEN_FILE"))
	secret := strings.TrimSpace(string(token))
	configured := err == nil && secret != ""
	hash := sha256.Sum256([]byte(secret))
	upload := h.authed(h.handleErrors)
	mux.HandleFunc("POST /api/v1/machines/{id}/errors", func(w http.ResponseWriter, r *http.Request) {
		if !enabled {
			http.NotFound(w, r)
			return
		}
		upload(w, r)
	})
	read := func(w http.ResponseWriter, r *http.Request) {
		bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		candidate := sha256.Sum256([]byte(bearer))
		if !configured || !ok || subtle.ConstantTimeCompare(hash[:], candidate[:]) != 1 {
			if !enabled {
				http.NotFound(w, r)
				return
			}
			writeErr(w, 401, "UNAUTHORIZED", "errors:read token required")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !enabled {
			writeErr(w, http.StatusNotFound, "ERROR_INGEST_DISABLED", "Error records are off on this Hub.")
			return
		}
		allowed := []string{"since"}
		if r.URL.Path == "/api/v1/errors" {
			allowed = append(allowed, "component", "machine", "limit")
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		valid := err == nil
		for key, values := range query {
			if !slices.Contains(allowed, key) || len(values) != 1 {
				valid = false
				break
			}
		}
		if !valid {
			writeErr(w, 400, "INVALID_QUERY", "Use only these parameters, each at most once ("+strings.Join(allowed, ", ")+").")
			return
		}
		since := time.Now().UTC().Add(-30 * 24 * time.Hour)
		if v := query.Get("since"); v != "" {
			var e error
			since, e = time.Parse(time.RFC3339Nano, v)
			// Stored times are RFC3339 text in UTC; a bound past year 9999 there has no such form.
			if e != nil || since.UTC().Year() > 9999 {
				writeErr(w, 400, "INVALID_SINCE", "since must be RFC3339")
				return
			}
		}
		var result any
		var e error
		switch r.URL.Path {
		case "/api/v1/errors/top":
			result, e = h.store.TopErrors(r.Context(), since)
		case "/api/v1/errors/limits":
			result, e = h.store.ErrorIngestLimits(r.Context(), since)
		default:
			limit := 200
			if v := query.Get("limit"); v != "" {
				limit, e = strconv.Atoi(v)
				if e != nil || limit < 1 || limit > 1000 {
					writeErr(w, 400, "INVALID_LIMIT", "limit must be 1 to 1000")
					return
				}
			}
			result, e = h.store.ListErrors(r.Context(), store.ErrorFilter{Since: since, Component: query.Get("component"), Machine: query.Get("machine"), Limit: limit})
		}
		if e != nil {
			h.finishStoreError(w, "read errors", "", "internal error", e)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	}
	mux.HandleFunc("GET /api/v1/errors", read)
	mux.HandleFunc("GET /api/v1/errors/top", read)
	mux.HandleFunc("GET /api/v1/errors/limits", read)
	return []string{"POST /api/v1/machines/{id}/errors", "GET /api/v1/errors", "GET /api/v1/errors/top", "GET /api/v1/errors/limits"}
}

func (h *hub) handleErrors(w http.ResponseWriter, r *http.Request, machine string) {
	if r.PathValue("id") != machine {
		writeErr(w, 403, "FORBIDDEN", "Machine credential does not match target")
		return
	}
	body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, errlog.MaxBatchBytes))
	if e != nil {
		writeErr(w, 413, "BATCH_TOO_LARGE", "Batch exceeds 256 KB")
		return
	}
	var records []errlog.Record
	if e = json.Unmarshal(body, &records); e != nil {
		writeErr(w, 400, "INVALID_BATCH", "JSON record array required")
		return
	}
	if len(records) > errlog.MaxBatchRecords {
		writeErr(w, 413, "BATCH_TOO_LARGE", "Batch exceeds 200 records")
		return
	}
	clean := make([]errlog.Record, 0, len(records))
	dropped := 0
	for i, record := range records {
		if record.MachineID != "" && record.MachineID != machine {
			writeErr(w, 403, "FORBIDDEN", "Record machine does not match credential")
			return
		}
		if problem := record.Problem(); problem != "" {
			writeErr(w, http.StatusBadRequest, "INVALID_RECORD", fmt.Sprintf("Record %d: %s.", i+1, problem))
			return
		}
		// The Hub does not trust the sender's redaction: it stores its own.
		safe, ok := record.Sanitized()
		if ok {
			safe.MachineID = machine
			raw, _ := json.Marshal(safe)
			ok = !errlog.ContainsSecret(string(raw))
		}
		if !ok {
			dropped++
			continue
		}
		clean = append(clean, safe)
	}
	result, e := h.store.InsertErrors(r.Context(), clean)
	if e != nil {
		h.finishStoreError(w, "ingest errors", machine, "internal error", e)
		return
	}
	for _, id := range result.LimitOpened {
		log.Printf("error ingest limit reached machine=%q hour=%s", id, result.LimitHour)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"inserted": result.Inserted, "dropped": dropped, "limited": result.Limited})
}
