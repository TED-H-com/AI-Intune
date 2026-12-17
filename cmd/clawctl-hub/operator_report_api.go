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
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) handleGetOperatorDailyReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	window, err := parseOperatorDailyReportWindow(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid daily-report since_seconds")
		return
	}
	result, err := h.dailyReportAt(jobNow(), window)
	if err != nil {
		log.Printf("failed to read operator daily report: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to generate the daily report")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) dailyReportAt(now time.Time, window time.Duration) (operator.DailyReportResult, error) {
	var result operator.DailyReportResult
	if window < time.Second || window > operator.MaxDailyReportWindow || window%time.Second != 0 {
		return result, errors.New("invalid daily report window")
	}
	now = now.UTC().Truncate(time.Second)
	since := now.Add(-window)
	body, err := h.buildReport(now, since)
	if err != nil {
		return result, err
	}
	if body == "" || len(body) > operator.MaxDailyReportBodyBytes || !utf8.ValidString(body) ||
		!strings.HasSuffix(body, "\n") {
		return result, errors.New("daily report body is empty, exceeds limit, has invalid encoding, or is missing trailing newline")
	}
	for _, char := range body {
		if char != '\n' && (unicode.IsControl(char) || unicode.Is(unicode.Cf, char)) {
			return result, errors.New("daily report body contains control or formatting characters")
		}
	}
	return operator.DailyReportResult{
		SchemaVersion: operator.DailyReportSchemaVersion,
		EvaluatedAt:   now,
		Since:         since,
		WindowSeconds: int64(window / time.Second),
		Body:          body,
	}, nil
}

func parseOperatorDailyReportWindow(r *http.Request) (time.Duration, error) {
	if r == nil || r.URL == nil || r.URL.ForceQuery && r.URL.RawQuery == "" {
		return 0, errors.New("daily-report request is incomplete")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, errors.New("daily-report query encoding is invalid")
	}
	for key := range values {
		if key != "since_seconds" {
			return 0, fmt.Errorf("daily-report does not accept query parameter %q", key)
		}
	}
	raw, present := values["since_seconds"]
	if !present {
		return operator.DefaultDailyReportWindow, nil
	}
	if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], 7) {
		return 0, errors.New("since_seconds must appear once")
	}
	seconds, err := strconv.ParseInt(raw[0], 10, 64)
	if err != nil || strconv.FormatInt(seconds, 10) != raw[0] || seconds < 1 ||
		seconds > int64(operator.MaxDailyReportWindow/time.Second) {
		return 0, errors.New("since_seconds is out of range")
	}
	return time.Duration(seconds) * time.Second, nil
}

// handleGetOperatorReports lists every report this Hub can produce, how far
// back each one can still see, and which of them can be taken away whole.
//
// 它讀的是這個 Hub 現行的保留期，不是預設值：一個印著預設保留期的落地頁，會在
// 有人把保留期調短之後繼續承諾它給不出來的資料。
func (h *hub) handleGetOperatorReports(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "reports takes no query parameters")
		return
	}
	index, err := h.operatorReportService().ReportIndex(h.retention, time.Now().UTC())
	if err != nil {
		log.Printf("failed to read operator reports: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read report list")
		return
	}
	writeJSON(w, http.StatusOK, index)
}

// handleGetOperatorEnrollmentReport says which of the machines this Hub was told
// to manage have actually turned up.
//
// 名冊就是分母，而分母是這個產品的第一個承諾：開一張票就是有人說出「我打算納管
// 這台」，從那一刻起它就算數。這一份把那些宣告攤開來，逐台說出它走到哪一步。
func (h *hub) handleGetOperatorEnrollmentReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "enrollment-report takes no query parameters")
		return
	}
	report, err := h.operatorReportService().EnrollmentReport(time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidEnrollmentReport) {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "the roster in its current state cannot produce an enrollment report")
			return
		}
		log.Printf("failed to read operator enrollment report: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read enrollment report")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleGetOperatorSoftwareReport says what is installed across the fleet.
//
// 它讀的是每一台最新一筆工具觀測，加上名冊上一台都還沒回報過的那幾台。⚠ 它講得出
// 口的只有「這個機隊裡最新的是哪一版」——這個 Hub 沒有上游的版本來源，所以那句限制
// 跟報告一起回，不是只寫在原始碼裡。
func (h *hub) handleGetOperatorSoftwareReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "software-report takes no query parameters")
		return
	}
	report, err := h.operatorReportService().SoftwareReport(time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidSoftwareReport) {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "the fleet in its current state cannot produce a software inventory")
			return
		}
		log.Printf("failed to read operator software report: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read software inventory")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleGetOperatorInstallReport says how what this Hub assigned compares with
// what it sees on each machine.
//
// ⚠ 它只比兩件 Hub 自己持有的事實：最後一筆安裝意圖，與最新一筆觀測。它不知道機器
// 上的東西是從哪條路徑裝上去的，所以「指派的比看到的舊」是一個講得出口的狀態，
// 而那句限制跟報告一起回，不是只寫在原始碼裡。
func (h *hub) handleGetOperatorInstallReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "install-report takes no query parameters")
		return
	}
	report, err := h.operatorReportService().InstallReport(time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidInstallReport) {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "the fleet in its current state cannot produce per-machine install status")
			return
		}
		log.Printf("failed to read operator install report: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read per-machine install status")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleGetOperatorProfileReport says what happened to each published profile.
//
// ⚠ 它只講三件 Hub 自己持有的事：這份 profile 現在穿在幾台身上、它點名的版本這個
// Hub 有沒有指派過、有沒有在任何一台上看到過。它不講「那一版是不是最新」——那句話
// 需要一個上游版本來源，而這個 Hub 沒有，所以那句限制跟報告一起回。
func (h *hub) handleGetOperatorProfileReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "profile-report takes no query parameters")
		return
	}
	report, err := h.operatorReportService().ProfileReport(time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidProfileReport) {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "the fleet in its current state cannot produce the publication and assignment report")
			return
		}
		log.Printf("failed to read operator profile report: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read publication and assignment report")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleGetOperatorUpdateReport says, for every device, which OpenClaw version
// its ring asks for, which one it runs, where its newest deployment stands and
// what holds it back. It takes ring (canary, stable, none) and held=1.
func (h *hub) handleGetOperatorUpdateReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid update-report query")
		return
	}
	request, err := operator.ParseUpdateReportQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid update-report query: ring takes canary, stable or none, and held takes 1")
		return
	}
	report, err := h.operatorReportService().UpdateReport(request, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidUpdateReport) {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "the fleet in its current state cannot produce the update report")
			return
		}
		log.Printf("failed to read operator update report: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read the update report")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleGetOperatorMachineTimeline merges what the Hub itself recorded about
// one machine into one ordered story.
func (h *hub) handleGetOperatorMachineTimeline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	machineID := r.PathValue("id")
	days, err := parseOperatorTimelineDays(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid timeline query")
		return
	}
	result, err := h.operatorReportService().MachineTimeline(
		operator.MachineTimelineRequest{MachineID: machineID, Days: days}, time.Now().UTC())
	if err != nil {
		writeOperatorMachineTimelineError(w, err, machineID)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) operatorReportService() *operator.Service {
	if h.operatorService != nil {
		return h.operatorService
	}
	return operator.New(h.store)
}

func parseOperatorTimelineDays(r *http.Request) (int, error) {
	if r == nil || r.URL == nil || r.URL.ForceQuery && r.URL.RawQuery == "" {
		return 0, errors.New("timeline request is incomplete")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, errors.New("timeline query encoding is invalid")
	}
	for key := range values {
		if key != "days" {
			return 0, fmt.Errorf("timeline does not accept query parameter %q", key)
		}
	}
	raw, present := values["days"]
	if !present {
		return 0, nil
	}
	if len(raw) != 1 || !validOperatorChangeQueryText(raw[0], 2) {
		return 0, errors.New("days must appear once")
	}
	days, err := strconv.Atoi(raw[0])
	if err != nil || strconv.Itoa(days) != raw[0] || days < 1 {
		return 0, errors.New("days must be a canonical integer")
	}
	return days, nil
}

func writeOperatorMachineTimelineError(w http.ResponseWriter, err error, machineID string) {
	var rejection *store.OperatorRequestError
	switch {
	case errors.Is(err, operator.ErrInvalidMachineTimeline):
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid timeline range")
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, store.OperatorCodeMachineNotFound, "machine not found")
	case errors.As(err, &rejection) && rejection.Code == store.OperatorCodeMachineNotFound:
		writeErr(w, http.StatusNotFound, store.OperatorCodeMachineNotFound, "machine not found")
	default:
		log.Printf("failed to read operator machine timeline machine=%q: %v", machineID, err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read machine event timeline")
	}
}
