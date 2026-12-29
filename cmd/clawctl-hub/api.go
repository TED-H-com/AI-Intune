package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Agent 面的 API。
//
// ⚠ 這裡沒有任何一支是 Hub 主動打進機器的。全部都是 Agent 向外連線。
// 機器上不開任何 inbound 控制 port —— 一旦開了，這東西就是一個批量後門。

// resolveAgentSettings answers what one machine must run under, and says so
// with the digest that machine will echo back on its next heartbeat.
//
// ⚠ 解析失敗時回產品預設值，不是回錯誤。心跳是判生死用的；因為一個設定問題
// 而拒收心跳，會把「設定讀不到」誤報成「機器死了」。
func (h *hub) resolveAgentSettings(machineID string) (settingpolicy.Settings, string) {
	answer := h.store.AnswerAgentSettings(machineID)
	logSettingsFallback(machineID, answer)
	return answer.Settings, answer.Digest
}

func logSettingsFallback(machineID string, answer store.AgentSettingsAnswer) {
	if answer.ResolveErr != nil {
		log.Printf("failed to resolve settings machine=%s: %v", machineID, answer.ResolveErr)
	}
}

// machineAndPublicRoutes registers the machine plane and the public liveness
// probe. /metrics is an operator view route; exposition unit tests mount
// handleMetrics on their own mux.
func (h *hub) machineAndPublicRoutes(mux *http.ServeMux) []string {
	patterns := h.agentRoutes(mux)
	patterns = append(patterns, h.errorRoutes(mux)...)
	patterns = append(patterns, "GET /healthz")
	mux.HandleFunc(patterns[len(patterns)-1], h.handleHealthz)
	mux.HandleFunc("GET /version", handleVersion)
	patterns = append(patterns, "GET /version")
	return patterns
}

// agentRoutes is the machine-to-Hub plane. Every route after enrollment is
// guarded by the machine bearer middleware. Do not add operator actions here:
// a machine token must never become operator app-cap authority.
func (h *hub) agentRoutes(mux *http.ServeMux) []string {
	patterns := []string{
		"POST /v1/enrollments",
		"POST /v1/checkins",
		"POST /v1/observations:batch",
		"GET /v1/jobs/next",
		"GET /v1/agent/readiness",
		"GET /v1/agent/terminal-link",
		"POST /v1/jobs/{id}/claims",
		"POST /v1/jobs/{id}/lease:renew",
		"POST /v1/jobs/{id}/events",
		"POST /v1/jobs/{id}/verifications",
		"POST /v1/jobs/{id}/complete",
		"POST /v1/jobs/{id}/reject",
		"GET /v1/capabilities",
		"GET /v1/artifacts/{sha256}",
		"HEAD /v1/artifacts/{sha256}",
		"POST /v1/verifications",
		"GET /v1/verification-assignments",
	}
	patterns = append(patterns, "GET /v1/ai-policy/restore-grants/{job_id}")
	mux.HandleFunc("GET /v1/ai-policy/restore-grants/{job_id}", h.authed(h.handleAIFileRestoreGrant))
	patterns = append(patterns, "POST /v1/usage/batches")
	mux.HandleFunc("POST /v1/usage/batches", h.authed(h.handleUsageBatches))
	patterns = append(patterns, "POST /v1/agent/credential")
	mux.HandleFunc("POST /v1/agent/credential", h.authed(h.handleAgentCredential))
	patterns = append(patterns, "POST /v1/agent/signins")
	mux.HandleFunc("POST /v1/agent/signins", h.authed(h.handleSigninUpdate))
	patterns = append(patterns, "POST /v1/disk-actions/{job_id}/results")
	mux.HandleFunc("POST /v1/disk-actions/{job_id}/results", h.authed(h.handleDiskActionResults))
	patterns = append(patterns, "GET /v1/ops-manifests/{id}")
	mux.HandleFunc("GET /v1/ops-manifests/{id}", h.authed(h.handleDiskManifestFetch))
	patterns = append(patterns, "POST /v1/disk-reports/{job_id}/chunks", "POST /v1/disk-reports/{job_id}/complete")
	mux.HandleFunc("POST /v1/disk-reports/{job_id}/chunks", h.authed(h.handleDiskReportUpload))
	mux.HandleFunc("POST /v1/disk-reports/{job_id}/complete", h.authed(h.handleDiskReportUpload))
	mux.HandleFunc(patterns[0], newIPLimiter(30, 30).wrap(h.handleEnroll, h.clientIP))
	mux.HandleFunc(patterns[1], h.authed(h.handleCheckin))
	mux.HandleFunc(patterns[2], h.authed(h.handleObservations))
	mux.HandleFunc(patterns[3], h.authed(h.handleNextJob))
	mux.HandleFunc(patterns[4], h.authed(h.handleAgentReadiness))
	mux.HandleFunc(patterns[5], h.authed(h.handleAgentTerminalLink))
	mux.HandleFunc(patterns[6], h.authed(h.handleClaimJob))
	mux.HandleFunc(patterns[7], h.authed(h.handleRenewJobLease))
	mux.HandleFunc(patterns[8], h.authed(h.handleJobEvent))
	mux.HandleFunc(patterns[9], h.authed(h.handleJobVerification))
	mux.HandleFunc(patterns[10], h.authed(h.handleCompleteJob))
	mux.HandleFunc(patterns[11], h.authed(h.handleRejectJob))
	mux.HandleFunc(patterns[12], h.authed(h.handleCapabilities))
	mux.HandleFunc(patterns[13], h.authed(h.handleGetArtifact))
	mux.HandleFunc(patterns[14], h.authed(h.handleGetArtifact))
	mux.HandleFunc(patterns[15], h.verifierAuthed(h.handleIndependentVerification))
	mux.HandleFunc(patterns[16], h.verifierAuthed(h.handleVerificationAssignments))
	return patterns
}

// authed 把 bearer token 換成 machine_id。
//
// ⚠ Phase 1 用 bearer token 而不是 mTLS，這是對 SPEC §5.1 的一個
// 有意識的偏離，理由與償還條件寫在 docs/PHASE1.md。簡單說：Phase 1 沒有
// 任何寫入路徑，被盜用的 token 最多能塞假的觀測進來 —— 那很糟，但不是
// 「有人拿它去改 30 台機器」。
//
// ⚠ 2026-09-06 Phase 4 開工時重新開過這個決定：**不做 mTLS**，改成把它
// 要保護的三個性質寫成強制不變量 —— 領工作單只領得到自己 machine_id 的、
// artifact digest 在 activation 之前驗、只綁 tailnet。理由與**它們擋不住
// 什麼**（被偷的 token 仍能塞假觀測；digest 擋不住 Hub 本身被拿下）
// 寫在 docs/PHASE1.md §4，連同重新開這個決定的三個觸發條件。
//
// ⚠ 終端連線（GET /v1/agent/terminal-link）之後，被偷的 token 還能冒充
// 這台機器的終端端點：開 session 仍要 operate 權限加指派使用者，但之後
// 那台機器的 operator 按鍵與 PTY 輸出會經過持有這條連線的人。所以終端連線
// 每 agentSessionRevocationInterval 重查一次 token（agentTerminalCredentialLoop），
// 重新 enroll 或退役會在幾秒內切斷舊連線與它的 session。
func (h *hub) authed(next func(w http.ResponseWriter, r *http.Request, machineID string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tok == "" {
			writeErr(w, http.StatusUnauthorized, model.ErrUnauthorized, "missing bearer token")
			return
		}
		machineID, err := h.store.AuthenticateAgentFrom(tok, h.clientIP.Resolve(r))
		if err != nil {
			// ⚠ 不要在錯誤訊息裡透露 token 是「不存在」還是「不對」。
			// 鎖競爭不是憑證錯誤：回 401 會讓 agent 丟掉 token。
			if errors.Is(err, store.ErrUnauthorized) {
				writeErr(w, http.StatusUnauthorized, model.ErrUnauthorized, "invalid token")
				return
			}
			h.finishStoreError(w, "authenticate agent", "", "internal error", err)
			return
		}
		if agentExecutionRoute(r.Method, r.URL.Path) {
			if err := h.store.MachineExecutionAllowed(machineID); err != nil {
				writeErr(w, http.StatusForbidden, "MACHINE_EXECUTION_BLOCKED", "Machine execution is blocked by policy.")
				return
			}
		}

		next(w, r, machineID)
	}
}

func (h *hub) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var req model.EnrollRequest
	if !decode(w, r, &req) {
		return
	}
	if req.SchemaVersion != model.SchemaVersion {
		// ⚠ 不認得的版本就拒絕並說清楚，不要盡力解析。
		// 盡力解析是 adapter 讀到屍體檔的同一類錯誤。
		writeErr(w, http.StatusBadRequest, model.ErrBadSchemaVersion,
			"this Hub accepts only schema_version=1 and received another version; upgrade the agent")
		return
	}

	machineID, token, err := h.store.RedeemEnrollToken(req.EnrollToken, req, time.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrEnrollToken) {
			writeErr(w, http.StatusForbidden, model.ErrEnrollTokenBad,
				"enrollment token is invalid, already used or expired")
			return
		}
		h.writeStoreError(w, "enroll", "", err)
		return
	}

	execution, policyErr := h.store.MachineExecutionPolicy(machineID)
	if policyErr != nil {
		h.writeStoreError(w, "execution policy", machineID, policyErr)
		return
	}
	var enrollmentPolicy *model.ExecutionPolicy
	if req.ExecutionPolicyV1 {
		enrollmentPolicy = &execution.ExecutionPolicy
	}
	log.Printf("enrolled machine=%s host=%s user=%s", machineID, req.Hostname, req.UnixUser)
	settings, settingsDigest := h.resolveAgentSettings(machineID)
	writeJSON(w, http.StatusOK, model.EnrollResponse{ExecutionPolicy: enrollmentPolicy,
		SchemaVersion:              model.SchemaVersion,
		MachineID:                  machineID,
		AgentToken:                 token,
		CheckinIntervalSeconds:     settings.CheckinIntervalSeconds,
		ObservationIntervalSeconds: settings.ObservationIntervalSeconds,
		SettingsDigest:             settingsDigest,
	})
}

func (h *hub) handleCheckin(w http.ResponseWriter, r *http.Request, machineID string) {
	var c model.Checkin
	if !decode(w, r, &c) {
		return
	}
	if err := store.ValidateLoopActivity(c.CallActivity); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid call activity")
		return
	}
	// ⚠ received_at 由 Hub 決定，不接受 Agent 給的時間。
	// 生死判斷一律用這個 —— 機器時鐘快兩天不能讓它看起來永遠新鮮。
	received := h.store.Now().UTC()

	// The answer is recorded with the check-in: the Hub judges the machine by
	// the settings it was answered with until its next check-in.
	answer, err := h.store.RecordCheckinAnswer(machineID, c, received)
	if err != nil {
		h.writeStoreError(w, "record check-in", machineID, err)
		return
	}
	logSettingsFallback(machineID, answer)
	// ⚠ 期望是按**顯示名稱**宣告的（人寫設定檔時想的是 "sampleagent2"，
	// 不是 machine_id 那串十六進位）。查不到名字就不下發 —— 寧可什麼都不量，
	// 也不要因為名字對不上而把 A 機器的期望套到 B 機器上。
	var exps []model.Expectation
	name := h.store.DisplayName(machineID)
	if name != "" {
		exps = h.store.Expectations().For(name)
	}
	policyToken, err := h.store.CurrentWorkloadPolicyToken(name)
	if err != nil {
		h.writeStoreError(w, "send expectations", machineID, err)
		return
	}
	execution, err := h.store.MachineExecutionPolicy(machineID)
	if err != nil {
		h.writeStoreError(w, "execution policy", machineID, err)
		return
	}
	allowed := execution.Mode == model.ExecutionManaged
	var executionPolicy *model.ExecutionPolicy
	if c.ExecutionPolicyV1 {
		executionPolicy = &execution.ExecutionPolicy
	}

	transitions, err := h.store.DiskTimerTransitions(machineID)
	if err != nil {
		h.writeStoreError(w, "disk timer transitions", machineID, err)
		return
	}
	readinessConfig, err := h.store.EffectiveReadinessConfig(machineID)
	if err != nil {
		h.writeStoreError(w, "readiness config", machineID, err)
		return
	}
	var hostProfile *model.HostProfile
	var hostDigest string
	linux, profileErr := h.store.LinuxMachine(machineID)
	if profileErr != nil {
		h.writeStoreError(w, "host platform", machineID, profileErr)
		return
	}
	if linux && allowed {
		p, e := h.store.HostProfile()
		if e != nil {
			h.writeStoreError(w, "host profile", machineID, e)
			return
		}
		hostProfile = &p
		hostDigest, _ = p.Digest()
	}
	var diskJobs []model.DiskJob
	if linux && allowed {
		diskJobs, err = h.store.DeliverDiskJobs(machineID)
		if err != nil {
			h.writeStoreError(w, "disk setup jobs", machineID, err)
			return
		}
	}
	if !allowed {
		readinessConfig.AutoRemediate = false
		transitions = nil
	}
	var signins []model.SigninCommand
	if allowed {
		signins = h.store.SigninCommands(machineID)
	}
	rotateCredential, err := h.store.AgentCredentialRotationRequested(machineID)
	if err != nil {
		h.writeStoreError(w, "credential rotation", machineID, err)
		return
	}
	writeJSON(w, http.StatusOK, model.CheckinResponse{ExecutionPolicy: executionPolicy, AIPolicy: answer.AIPolicy,
		DiskJobs: diskJobs, HostProfile: hostProfile, HostProfileDigest: hostDigest,
		ErrorIngest:                 h.operatorReportService().ErrorIngestEnabled(),
		SigninCommands:              signins,
		ReadinessConfig:             readinessConfig,
		DiskTimerTransitions:        transitions,
		ReceivedAt:                  received,
		CheckinIntervalSeconds:      answer.Settings.CheckinIntervalSeconds,
		ObservationIntervalSeconds:  answer.Settings.ObservationIntervalSeconds,
		SettingsDigest:              answer.Digest,
		Expectations:                exps,
		WorkloadPolicyToken:         policyToken,
		CredentialRotationRequested: rotateCredential,
	})
}

func (h *hub) handleAgentReadiness(w http.ResponseWriter, r *http.Request, machineID string) {
	result, err := h.store.AgentReadiness(machineID)
	if err != nil {
		h.finishStoreError(w, "read agent readiness", machineID, "read agent readiness failed", err)
		return
	}
	execution, policyErr := h.store.MachineExecutionPolicy(machineID)
	if policyErr != nil {
		h.writeStoreError(w, "execution policy", machineID, policyErr)
		return
	}
	writeJSON(w, http.StatusOK, model.AgentReadinessResponse{ExecutionPolicy: &execution.ExecutionPolicy,
		MachineID: result.MachineID, LastCheckinReceivedAt: result.LastCheckinReceivedAt,
		AgentStartedAt: result.AgentStartedAt, AgentVersion: result.AgentVersion, JobsEnabled: result.JobsEnabled,
		DeviceSyncV1: result.DeviceSyncV1, MaintenanceDiskCleanV1: result.MaintenanceDiskCleanV1,
		IdentityReceivedAt: result.IdentityReceivedAt,
		IdentityMeasuredAt: result.IdentityMeasuredAt, IdentityOS: result.IdentityOS, IdentityArch: result.IdentityArch,
	})
}

func (h *hub) handleObservations(w http.ResponseWriter, r *http.Request, machineID string) {
	var b model.ObservationBatch
	if !decode(w, r, &b) {
		return
	}
	if b.SchemaVersion != model.SchemaVersion {
		writeErr(w, http.StatusBadRequest, model.ErrBadSchemaVersion,
			"this Hub accepts only schema_version=1; upgrade the agent")
		return
	}
	if err := h.store.RecordObservation(machineID, b, h.store.Now().UTC()); err != nil {
		if errors.Is(err, model.ErrInvalidOOM) {
			writeErr(w, 400, "BAD_REQUEST", "invalid OOM evidence")
			return
		}
		if errors.Is(err, model.ErrInvalidCredential) {
			writeErr(w, 400, "BAD_REQUEST", "invalid credential evidence")
			return
		}
		h.writeStoreError(w, "record observations", machineID, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHealthz 只說「這個 process 還在」。
//
// ⚠ 它刻意不檢查資料庫、不檢查機隊狀態，也刻意不叫 /health ——
// 因為 Hub 說自己健康不算數。真正的 Hub 健康判定在外部死人之鐘那裡：
// 早報有沒有準時送到。這支只是給反向代理用的存活探針。
func (h *hub) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("alive\n"))
}

// ---------------------------------------------------------------- helpers

const (
	jsonObjectMessage = "Send the request body as one valid JSON object."
	jsonReadMessage   = "The request body could not be read. Send the request again."
)

func jsonDecodeMessage(err error) string {
	var mismatch *json.UnmarshalTypeError
	if !errors.As(err, &mismatch) {
		return jsonObjectMessage
	}
	const noPath = "Send each field with the type this request expects."
	if mismatch.Field == "" {
		// The top-level value itself has the wrong type.
		return jsonObjectMessage
	}
	if mismatch.Type == nil {
		return noPath
	}
	var kind string
	switch mismatch.Type.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		kind = "a whole number"
	case reflect.Float32, reflect.Float64:
		kind = "a number"
	case reflect.String:
		kind = "text"
	case reflect.Bool:
		kind = "true or false"
	case reflect.Array, reflect.Slice:
		kind = "a list"
	case reflect.Struct, reflect.Map:
		kind = "an object"
	default:
		return noPath
	}
	return "Set " + mismatch.Field + " to " + kind + "."
}

func readAgentBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	defer r.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		message := jsonReadMessage
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			message = "Send a request body of at most 4 MiB."
		}
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", message)
		return nil, false
	}
	return bytes.Trim(raw, " \t\r\n"), true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, ok := readAgentBody(w, r)
	if !ok {
		return false
	}
	if bytes.Equal(raw, []byte("null")) {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", jsonObjectMessage)
		return false
	}
	if err := json.Unmarshal(raw, v); err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", jsonDecodeMessage(err))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	// ⚠ 不做 HTML 轉義：工作單的 spec 是 json.RawMessage，預設轉義會把 `<`、`>`、`&`
	// 改寫成 \u003c…，agent 對線上位元組算 sha256 就跟 Hub 開單時釘的對不上。
	// 這裡的 JSON 只給 agent 與 CLI 讀，不進 HTML。
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("failed to write response: %v", err)
	}
}

// operatorList names a paged operator read whose filters or cursor the
// operator service can refuse.
type operatorList string

const (
	operatorListJobs             operatorList = "job list"
	operatorListMachines         operatorList = "machine list"
	operatorListAudit            operatorList = "audit"
	operatorListChanges          operatorList = "changes"
	operatorListDeployments      operatorList = "deployment list"
	operatorListUpdates          operatorList = "updates"
	operatorListArtifacts        operatorList = "artifact list"
	operatorListCatalogManifests operatorList = "catalog manifest list"
	operatorListMachineProfiles  operatorList = "machine profile list"
)

// writeInvalidListQuery answers a list read that the operator service
// refused. A cursor only continues the filters that produced it, so the
// message says to check the filters or start again from the first page.
func writeInvalidListQuery(w http.ResponseWriter, list operatorList) {
	writeErr(w, http.StatusBadRequest, "BAD_REQUEST", string(list)+" query is invalid; check the filters, or remove cursor to start again from the first page")
}

func writeErr(w http.ResponseWriter, code int, apiCode, msg string) {
	if apiCode == model.ErrHubBusy {
		w.Header().Set("Retry-After", strconv.Itoa(hubBusyRetryAfter()))
	}
	writeJSON(w, code, model.APIError{Code: apiCode, Message: msg})
}

// hubBusyRetryAfter is a uniform integer in [5, 15] seconds. Agents that
// honor Retry-After should spread their retries across that window.
func hubBusyRetryAfter() int {
	return 5 + rand.IntN(11)
}

// writeStoreError is the machine-plane mapping for a store failure. The
// public message keeps the caller's existing text; lock contention is the
// one case that changes status.
func (h *hub) writeStoreError(w http.ResponseWriter, action, machineID string, err error) {
	h.finishStoreError(w, action, machineID, action+" failed", err)
}

func (h *hub) finishStoreError(w http.ResponseWriter, action, machineID, publicMessage string, err error) {
	if machineID != "" {
		log.Printf("action=%s machine=%s err=%v", action, machineID, err)
	} else {
		log.Printf("action=%s err=%v", action, err)
	}
	if store.IsBusy(err) {
		if h != nil && h.store != nil {
			h.store.NoteBusy(err)
		}
		writeErr(w, http.StatusServiceUnavailable, model.ErrHubBusy, "the hub is busy; retry shortly")
		return
	}
	writeErr(w, http.StatusInternalServerError, "INTERNAL", publicMessage)
}

func agentExecutionRoute(method, path string) bool {
	return strings.HasPrefix(path, "/v1/jobs") || path == "/v1/agent/terminal-link" || strings.HasPrefix(path, "/v1/ops-manifests/") || strings.Contains(path, "/grants/")
}

func (h *hub) handleAIFileRestoreGrant(w http.ResponseWriter, r *http.Request, machineID string) {
	w.Header().Set("Cache-Control", "no-store")
	raw, err := h.store.AIFileRestoreGrant(machineID, r.PathValue("job_id"), h.store.Now())
	if err != nil {
		status, code, detail := operator.HTTPError(err)
		writeErr(w, status, code, detail)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(raw)
}
