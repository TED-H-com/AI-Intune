package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) handleListOperatorTickets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseOperatorTicketReadRequest(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid ticket usage query")
		return
	}
	service := h.operatorService
	if service == nil {
		service = operator.New(h.store)
	}
	result, err := service.ListTicketsContext(r.Context(), request, time.Now().UTC())
	if err != nil {
		switch {
		case errors.Is(err, operator.ErrInvalidTicketRead), errors.Is(err, store.ErrInvalidTicketRead):
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid ticket usage filter or time range")
		case errors.Is(err, store.ErrTicketReadTooBroad):
			writeErr(w, http.StatusUnprocessableEntity, "TICKET_READ_TOO_BROAD", "ticket usage query exceeds the safe cost limit; use fewer days")
		default:
			log.Printf("failed to read operator tickets: %v", err)
			writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read ticket usage")
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func parseOperatorTicketReadRequest(r *http.Request) (operator.TicketReadRequest, error) {
	if r == nil || r.URL == nil || r.URL.ForceQuery && r.URL.RawQuery == "" {
		return operator.TicketReadRequest{}, errors.New("ticket usage request is incomplete")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.TicketReadRequest{}, errors.New("ticket usage query encoding is invalid")
	}
	for key := range values {
		if key != "days" && key != "provider_ref" {
			return operator.TicketReadRequest{}, fmt.Errorf("ticket usage does not accept query parameter %q", key)
		}
	}
	request := operator.TicketReadRequest{}
	if raw, present := values["days"]; present {
		if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], 2) {
			return operator.TicketReadRequest{}, errors.New("days must appear once")
		}
		request.Days, err = strconv.Atoi(raw[0])
		if err != nil || strconv.Itoa(request.Days) != raw[0] || request.Days < 1 {
			return operator.TicketReadRequest{}, errors.New("days must be a canonical integer")
		}
	}
	if raw, present := values["provider_ref"]; present {
		if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], 71) {
			return operator.TicketReadRequest{}, errors.New("provider_ref must appear once")
		}
		request.ProviderRef = raw[0]
	}
	if err := operator.ValidateTicketReadRequest(request); err != nil {
		return operator.TicketReadRequest{}, err
	}
	return request, nil
}
