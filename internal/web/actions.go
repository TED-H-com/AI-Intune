package web

import (
	"errors"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/agenthub"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// 這個 console 的寫入路徑。
//
// 這些 handler 只由 Hub 的 operator boundary 掛載：每一個 request 都先經過
// Tailscale LocalAPI WhoIsForIP、該 route 的 exact app capability 與 Go 標準庫
// CrossOriginProtection。handler 只讀 context 中那次已驗證的 principal，不再
// 執行第二次 whois，也不相信 Forwarded/Tailscale-* 這類 caller headers。
//
// 所以三條規則，每一條都對應一種真的會發生的事：
//
//  1. **POST only。** GET 不准改任何東西。
//     瀏覽器、聊天軟體、iOS 的連結預覽都會替你 GET 一個網址 ——
//     一個 `GET /machines/x/retire` 會在你把連結貼進 Telegram 的那一刻執行。
//
//  2. **打字確認。** retire 要求把機器名字打對。
//     這不是為了防惡意，是為了讓「按錯」需要一個刻意的動作。
//
//  3. **可以反悔。** 每一個寫入都有反向操作，而且畫面上看得到。
//     retire 改的是**分母**，而「機器不准從名冊上消失」正好是這整個
//     產品存在的理由 —— 一個按下去就回不來的 retire 按鈕，是在這個
//     產品自己的核心承諾上開一個洞。
//
// ⚠ Tailscale 證明的是來源 node 與登入該 node 的 tailnet owner，不是 fresh
// MFA，也不證明此刻坐在鍵盤前的人。因此 POST-only、打字確認與可反悔仍然
// 有各自價值，不能因為有授權就拆掉。

func (s *Server) actionRoutes(mux *http.ServeMux) []string {
	patterns := []string{
		"GET /audit",
		"POST /machines/{id}/connect",
		"POST /machines/{id}/retire",
		"POST /machines/{id}/unretire",
		"POST /enrollments/preview",
		"POST /enrollments",
		"POST /machines/{id}/revoke-token/preview",
		"POST /machines/{id}/revoke-token",
		"POST /machines/{id}/channel",
		"POST /deployments/preview",
		"POST /deployments",
		"POST /deployments/{id}/continue-preview",
		"POST /deployments/{id}/continue",
		"POST /deployments/{id}/retry-preview",
		"POST /deployments/{id}/retry",
		"POST /deployments/{id}/abandon-preview",
		"POST /deployments/{id}/abandon",
		"POST /apps/artifact-fetches/preview",
		"POST /apps/artifact-fetches",
		"POST /apps/store/packages/preview",
		"POST /apps/store/packages",
		"POST /apps/profiles/preview",
		"POST /apps/profiles",
		"POST /apps/profile-assignments/preview",
		"POST /apps/profile-assignments",
		"POST /machines/{id}/lifecycle-preview",
		"POST /machines/configuration/policy-preview",
		"POST /machines/configuration/policies",
		"POST /machines/configuration/assignment-preview",
		"POST /machines/configuration/assignments",
		"POST /machines/compliance/policy-preview",
		"POST /machines/compliance/policies",
		"POST /machines/compliance/assignment-preview",
		"POST /machines/compliance/assignments",
		"POST /machines/{id}/diagnostic-noop-preview",
		"POST /machines/{id}/diagnostic-noop-jobs",
		"POST /jobs/{id}/verifier-assignment-preview",
		"POST /jobs/{id}/verifier-assignments",
		"POST /settings/tailnet/peer-ignore-preview",
		"POST /settings/tailnet/peer-ignores",
		"POST /tenant/maintenance/retention/prune-preview",
		"POST /tenant/maintenance/retention/prunes",
		"POST /tenant/maintenance/restore-drill-preview",
		"POST /tenant/maintenance/restore-drills",
		"POST /machines/enrollment/limit-preview",
		"POST /machines/enrollment/limits",
		"POST /machines/{id}/display-name-preview",
		"POST /machines/{id}/display-name",
		"POST /machines/{id}/notes-preview",
		"POST /machines/{id}/notes",
		"POST /machines/{id}/assigned-user-preview",
		"POST /machines/{id}/assigned-user",
		"POST /machines/{id}/terminals",
		"POST /deployments/{id}/skip-failed-batch-preview",
		"POST /deployments/{id}/skip-failed-batch",
		"POST /ai-policy/role-preview",
		"POST /ai-policy/roles",
		"POST /ai-policy/assignment-preview",
		"POST /ai-policy/assignments",
		"POST /machines/{id}/ai-files/{file}/restore/preview",
		"POST /machines/{id}/ai-files/{file}/restore",
	}
	mux.HandleFunc(patterns[0], s.auditPage)
	mux.HandleFunc(patterns[1], s.doConnect)
	mux.HandleFunc(patterns[2], s.doRetire)
	mux.HandleFunc(patterns[3], s.doUnretire)
	mux.HandleFunc(patterns[4], s.previewEnrollToken)
	mux.HandleFunc(patterns[5], s.doEnrollToken)
	mux.HandleFunc(patterns[6], s.previewRevokeToken)
	mux.HandleFunc(patterns[7], s.doRevokeToken)
	mux.HandleFunc(patterns[8], s.doMachineChannel)
	mux.HandleFunc(patterns[9], s.previewDeploymentCreate)
	mux.HandleFunc(patterns[10], s.applyDeploymentCreate)
	mux.HandleFunc(patterns[11], s.previewDeploymentContinue)
	mux.HandleFunc(patterns[12], s.applyDeploymentContinue)
	mux.HandleFunc(patterns[13], s.previewDeploymentRetry)
	mux.HandleFunc(patterns[14], s.applyDeploymentRetry)
	mux.HandleFunc(patterns[15], s.previewDeploymentAbandon)
	mux.HandleFunc(patterns[16], s.applyDeploymentAbandon)
	mux.HandleFunc(patterns[17], s.previewArtifactFetch)
	mux.HandleFunc(patterns[18], s.applyArtifactFetch)
	mux.HandleFunc(patterns[19], s.previewCatalogPackage)
	mux.HandleFunc(patterns[20], s.publishCatalogPackage)
	mux.HandleFunc(patterns[21], s.previewCatalogProfile)
	mux.HandleFunc(patterns[22], s.publishCatalogProfile)
	mux.HandleFunc(patterns[23], s.previewCatalogAssignment)
	mux.HandleFunc(patterns[24], s.applyCatalogAssignment)
	mux.HandleFunc(patterns[25], s.previewMachineLifecycle)
	mux.HandleFunc(patterns[26], s.previewSettingPolicy)
	mux.HandleFunc(patterns[27], s.publishSettingPolicy)
	mux.HandleFunc(patterns[28], s.previewSettingAssignment)
	mux.HandleFunc(patterns[29], s.applySettingAssignment)
	mux.HandleFunc(patterns[30], s.previewCompliancePolicy)
	mux.HandleFunc(patterns[31], s.publishCompliancePolicy)
	mux.HandleFunc(patterns[32], s.previewComplianceAssignment)
	mux.HandleFunc(patterns[33], s.applyComplianceAssignment)
	mux.HandleFunc(patterns[34], s.previewDiagnosticNoop)
	mux.HandleFunc(patterns[35], s.applyDiagnosticNoop)
	mux.HandleFunc(patterns[36], s.previewVerifierAssignment)
	mux.HandleFunc(patterns[37], s.applyVerifierAssignment)
	mux.HandleFunc(patterns[38], s.previewTailnetPeerIgnore)
	mux.HandleFunc(patterns[39], s.applyTailnetPeerIgnore)
	mux.HandleFunc(patterns[40], s.previewRetentionPrune)
	mux.HandleFunc(patterns[41], s.applyRetentionPrune)
	mux.HandleFunc(patterns[42], s.previewRestoreDrill)
	mux.HandleFunc(patterns[43], s.applyRestoreDrill)
	mux.HandleFunc(patterns[44], s.previewEnrollmentLimit)
	mux.HandleFunc(patterns[45], s.applyEnrollmentLimit)
	mux.HandleFunc(patterns[46], s.previewMachineRename)
	mux.HandleFunc(patterns[47], s.applyMachineRename)
	mux.HandleFunc(patterns[48], s.previewMachineNotes)
	mux.HandleFunc(patterns[49], s.applyMachineNotes)
	mux.HandleFunc(patterns[50], s.previewMachineAssignedUser)
	mux.HandleFunc(patterns[51], s.doMachineAssignedUser)
	mux.HandleFunc(patterns[52], s.openTerminal)
	mux.HandleFunc(patterns[53], s.previewDeploymentSkipFailedBatch)
	mux.HandleFunc(patterns[54], s.applyDeploymentSkipFailedBatch)
	mux.HandleFunc(patterns[55], s.previewAIRole)
	mux.HandleFunc(patterns[56], s.publishAIRole)
	mux.HandleFunc(patterns[57], s.previewAIAssignment)
	mux.HandleFunc(patterns[58], s.applyAIAssignment)
	mux.HandleFunc(patterns[59], s.previewAIFileRestore)
	mux.HandleFunc(patterns[60], s.applyAIFileRestore)
	patterns = append(patterns, "POST /machines/{id}/identity-preview", "POST /machines/{id}/identity")
	mux.HandleFunc("POST /machines/{id}/identity-preview", s.previewMachineIdentity)
	mux.HandleFunc("POST /machines/{id}/identity", s.applyMachineIdentity)
	patterns = append(patterns, "POST /deployments/{id}/pause-preview", "POST /deployments/{id}/pause")
	mux.HandleFunc("POST /deployments/{id}/pause-preview", s.previewDeploymentPause)
	mux.HandleFunc("POST /deployments/{id}/pause", s.applyDeploymentPause)
	patterns = append(patterns, "POST /deployments/expedite-preview", "POST /deployments/expedite")
	mux.HandleFunc("POST /deployments/expedite-preview", s.previewDeploymentExpedite)
	mux.HandleFunc("POST /deployments/expedite", s.applyDeploymentExpedite)
	patterns = append(patterns, "POST /apps/profiles/default-preview", "POST /apps/profiles/default")
	mux.HandleFunc("POST /apps/profiles/default-preview", s.previewDefaultProfiles)
	mux.HandleFunc("POST /apps/profiles/default", s.applyDefaultProfiles)
	patterns = append(patterns, "POST /machines/{id}/device-sync-preview", "POST /machines/{id}/device-sync-jobs")
	mux.HandleFunc("POST /machines/{id}/device-sync-preview", s.previewDeviceSync)
	mux.HandleFunc("POST /machines/{id}/device-sync-jobs", s.applyDeviceSync)
	patterns = append(patterns, "POST /machines/{id}/collect-diagnostics-preview",
		"POST /machines/{id}/collect-diagnostics-jobs", "GET /jobs/{id}/diagnostics")
	mux.HandleFunc("POST /machines/{id}/collect-diagnostics-preview", s.previewCollectDiagnostics)
	mux.HandleFunc("POST /machines/{id}/collect-diagnostics-jobs", s.applyCollectDiagnostics)
	mux.HandleFunc("GET /jobs/{id}/diagnostics", s.jobDiagnostics)
	patterns = append(patterns, s.agentCredentialRoutes(mux)...)
	return append(patterns, s.packageRemovalRoutes(mux)...)
}

func (s *Server) previewReason(w http.ResponseWriter, r *http.Request, raw, subject, back string, failed localizedText) (string, bool) {
	reason, err := boundedtext.Reason(raw)
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, back, failed, localized("flows.refusal.reason_bounded"))
		return "", false
	}
	return reason, true
}

func machineActionsURL(id string) string {
	return "/machines/" + url.PathEscape(id) + "?section=actions"
}

func (s *Server) previewMachineNotes(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	failed := localized("flows.notes.preview_failed")
	reason, ok := s.previewReason(w, r, r.FormValue("reason"), id, "/machines/"+id, failed)
	if !ok {
		return
	}
	preview, err := s.operator.PreviewMachineNotes(operator.MachineNotesPreviewRequest{
		MachineID: id, Notes: r.FormValue("notes"),
	})
	if errors.Is(err, store.ErrNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, id, "/machines/"+id, failed, localized("action.refusal.machine_not_found"))
		return
	}
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "machine notes preview", id, "/machines/"+id, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-machine-notes")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, "/machines/"+id,
			failed, localized("flows.refusal.request_key"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "machine_notes_review.html", page{
		ReturnTo: machineActionsURL(id),
		Title:    "確認名冊備註 " + preview.DisplayName, TitleText: localized("flows.notes.page", preview.DisplayName), Nav: "machines-detail",
		Now: time.Now().Local().Format("2006-01-02 15:04"), MachineNotesPreview: &preview,
		MachineNotesReason: reason, IdempotencyKey: key,
	})
}

func (s *Server) applyMachineNotes(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.operator.UpdateMachineNotes(operator.MachineNotesRequest{
		MachineID: id, Notes: r.FormValue("notes"),
		ConfirmDisplayName: r.FormValue("confirm_display_name"),
		PreviewDigest:      r.FormValue("preview_digest"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "machine notes apply", id, "/machines/"+id, localized("flows.notes.failed"))
		return
	}
	http.Redirect(w, r, "/machines/"+id+"?section=actions#actions", http.StatusSeeOther)
}

func (s *Server) previewMachineRename(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	failed := localized("flows.rename.preview_failed")
	reason, ok := s.previewReason(w, r, r.FormValue("reason"), id, "/machines/"+id, failed)
	if !ok {
		return
	}
	preview, err := s.operator.PreviewMachineRename(operator.MachineRenamePreviewRequest{
		MachineID: id, DisplayName: r.FormValue("display_name"),
	})
	if errors.Is(err, store.ErrNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, id, "/machines/"+id, failed, localized("action.refusal.machine_not_found"))
		return
	}
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "machine rename preview", id, "/machines/"+id, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-machine-rename")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.CurrentDisplayName, "/machines/"+id,
			failed, localized("flows.refusal.request_key"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "machine_rename_review.html", page{
		ReturnTo: machineActionsURL(id),
		Title:    "確認重新命名 " + preview.CurrentDisplayName, TitleText: localized("flows.rename.page", preview.CurrentDisplayName), Nav: "machines-detail",
		Now: time.Now().Local().Format("2006-01-02 15:04"), MachineRenamePreview: &preview,
		MachineRenameReason: reason, IdempotencyKey: key,
	})
}

func (s *Server) applyMachineRename(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	result, err := s.operator.RenameMachine(operator.MachineRenameRequest{
		MachineID: id, DisplayName: r.FormValue("display_name"),
		ConfirmDisplayName: r.FormValue("confirm_display_name"),
		PreviewDigest:      r.FormValue("preview_digest"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "machine rename apply", id, "/machines/"+id, localized("flows.rename.failed"))
		return
	}
	_ = result
	http.Redirect(w, r, "/machines/"+id+"?section=actions#actions", http.StatusSeeOther)
}

func (s *Server) previewRestoreDrill(w http.ResponseWriter, r *http.Request) {
	failed := localized("maintenance.drill.preview_failed")
	reason, ok := s.previewReason(w, r, r.FormValue("reason"), "", maintenanceBack, failed)
	if !ok {
		return
	}
	preview, err := s.operator.PreviewRestoreDrill(r.Context(), time.Now().UTC())
	if err != nil {
		log.Printf("operator restore drill preview failed: %v", err)
		s.renderRefusal(w, r, http.StatusServiceUnavailable, "", maintenanceBack, failed,
			localized("maintenance.drill.no_readable_backup"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-restore-drill")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, "", maintenanceBack, failed, localized("action.refusal.internal"))
		return
	}
	s.render(w, r, "maintenance_restore_drill_review.html", page{
		ReturnTo: maintenanceBack,
		Title:    "確認還原演練", TitleText: localized("maintenance.drill_review.heading"), Nav: "tenant-maintenance",
		Now: time.Now().Local().Format("2006-01-02 15:04"), RestoreDrillPreview: &preview,
		RestoreDrillReason: reason, IdempotencyKey: key,
	})
}

func (s *Server) applyRestoreDrill(w http.ResponseWriter, r *http.Request) {
	result, err := s.operator.ApplyRestoreDrill(r.Context(), operator.RestoreDrillApplyRequest{
		PreviewDigest: r.FormValue("preview_digest"), Confirm: r.FormValue("confirm"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		detail := maintenanceRefusal(err)
		if errors.Is(err, operator.ErrRestoreDrillUnavailable) {
			status, detail = http.StatusServiceUnavailable, []displayText{localized("maintenance.drill.unavailable")}
		}
		if status == http.StatusInternalServerError {
			status = http.StatusServiceUnavailable
			log.Printf("operator restore drill apply failed: %v", err)
		}
		s.renderRefusal(w, r, status, "", maintenanceBack, localized("maintenance.drill.failed"), detail...)
		return
	}
	http.Redirect(w, r, "/tenant/maintenance/restore-drills/"+result.Operation.OperationID, http.StatusSeeOther)
}

func (s *Server) previewRetentionPrune(w http.ResponseWriter, r *http.Request) {
	failed := localized("maintenance.prune.preview_failed")
	reason, ok := s.previewReason(w, r, r.FormValue("reason"), "", maintenanceBack, failed)
	if !ok {
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	preview, err := s.operator.PreviewRetentionPrune(operator.RetentionPrunePreviewRequest{
		EvaluatedAt: now, Policy: s.retentionPolicy,
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator retention preview failed: %v", err)
		}
		s.renderRefusal(w, r, status, "", maintenanceBack, failed, maintenanceRefusal(err)...)
		return
	}
	if preview.TotalDeleted == 0 {
		s.renderRefusal(w, r, http.StatusOK, "", maintenanceBack, localized("maintenance.prune.nothing"),
			localized("maintenance.prune.nothing.detail", preview.KeptNewest))
		return
	}
	key, err := operator.NewIdempotencyKey("web-retention-prune")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, "", maintenanceBack, failed, localized("action.refusal.internal"))
		return
	}
	s.render(w, r, "maintenance_prune_review.html", page{
		ReturnTo: maintenanceBack,
		Title:    "確認永久清理", TitleText: localized("maintenance.prune_review.heading"), Nav: "tenant-maintenance",
		Now: now.Local().Format("2006-01-02 15:04"), RetentionPrunePreview: &preview,
		RetentionPruneReason: reason, IdempotencyKey: key,
	})
}

func (s *Server) applyRetentionPrune(w http.ResponseWriter, r *http.Request) {
	failed := localized("maintenance.prune.failed")
	evaluatedAt, err := time.Parse(time.RFC3339Nano, r.FormValue("evaluated_at"))
	if err != nil || !evaluatedAt.Equal(evaluatedAt.UTC().Truncate(time.Second)) {
		s.recordRetentionWebTransportRejection(r, operator.RetentionTransportRejectionEvaluatedAtInvalid)
		s.renderRefusal(w, r, http.StatusBadRequest, "", maintenanceBack, failed, localized("maintenance.prune.evaluated_at_invalid"))
		return
	}
	parseCoordinate := func(name string) (int64, error) {
		return strconv.ParseInt(r.FormValue(name), 10, 64)
	}
	observations, obsErr := parseCoordinate("observations_seconds")
	checkins, checkErr := parseCoordinate("checkins_seconds")
	occupancy, occupancyErr := parseCoordinate("occupancy_seconds")
	revision, revisionErr := parseCoordinate("expected_revision")
	if obsErr != nil || checkErr != nil || occupancyErr != nil || revisionErr != nil || revision < 0 {
		s.recordRetentionWebTransportRejection(r, operator.RetentionTransportRejectionCoordinatesInvalid)
		s.renderRefusal(w, r, http.StatusBadRequest, "", maintenanceBack, failed, localized("maintenance.prune.coordinates_invalid"))
		return
	}
	result, err := s.operator.ApplyRetentionPrune(operator.RetentionPruneApplyRequest{
		EvaluatedAt: evaluatedAt,
		Policy: store.OperatorRetentionPolicy{
			ObservationsSeconds: observations, CheckinsSeconds: checkins, OccupancySeconds: occupancy,
		},
		ExpectedRevision: revision, Confirm: r.FormValue("confirm"),
		PreviewDigest: r.FormValue("preview_digest"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator retention apply failed: %v", err)
		}
		s.renderRefusal(w, r, status, "", maintenanceBack, failed, maintenanceRefusal(err)...)
		return
	}
	detail := localized("maintenance.prune.done.detail", result.TotalDeleted, result.KeptNewest, result.Revision)
	if result.Replayed {
		detail = localized("maintenance.prune.replayed", result.TotalDeleted, result.Revision)
	}
	s.renderAction(w, r, http.StatusOK, actionResult{Back: maintenanceBack, Changed: true, Status: &actionStatus{
		Headline: localized("maintenance.prune.done"), Detail: []displayText{detail},
	}})
}

func (s *Server) recordRetentionWebTransportRejection(r *http.Request, code operator.RetentionTransportRejectionCode) {
	err := s.operator.RecordRetentionTransportRejection(operator.RetentionTransportRejectionRequest{
		Code: code, IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		log.Printf("operator retention Web transport audit failed code=%s: %v", code, err)
	}
}

func (s *Server) previewTailnetPeerIgnore(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	action := strings.TrimSpace(r.FormValue("action"))
	var expiresAt time.Time
	if action == "ignore" {
		days, err := strconv.Atoi(r.FormValue("days"))
		if err != nil || days < 1 || days > 366 {
			s.renderRefusal(w, r, http.StatusBadRequest, r.FormValue("peer_id"), "/settings/tailnet",
				localized("flows.tailnet.preview_failed"), localized("flows.tailnet.refusal.days"))
			return
		}
		expiresAt = now.Add(time.Duration(days) * 24 * time.Hour)
	}
	reason, err := boundedtext.Reason(r.FormValue("reason"))
	if err != nil || len(reason) > 500 {
		s.renderRefusal(w, r, http.StatusBadRequest, r.FormValue("peer_id"), "/settings/tailnet", localized("flows.tailnet.preview_failed"), localized("flows.refusal.reason_bounded"))
		return
	}
	preview, err := s.operator.PreviewTailnetPeerIgnore(r.Context(), operator.TailnetPeerIgnorePreviewRequest{
		PeerID: r.FormValue("peer_id"), Action: action, ExpiresAt: expiresAt, Reason: reason,
	}, now)
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "tailnet preview", r.FormValue("peer_id"), "/settings/tailnet",
			localized("flows.tailnet.preview_failed"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-tailnet-ignore")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.Hostname, "/settings/tailnet",
			localized("flows.tailnet.preview_failed"), localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "tailnet_ignore_review.html", page{
		ReturnTo: "/settings/tailnet",
		Title:    "確認 Tailnet 規則", TitleText: localized("flows.tailnet_review.page"), Nav: "tailnet", Now: now.Local().Format("2006-01-02 15:04"),
		TailnetIgnorePreview: &preview, IdempotencyKey: key,
	})
}

func (s *Server) applyTailnetPeerIgnore(w http.ResponseWriter, r *http.Request) {
	expectedRevision, err := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	if err != nil || expectedRevision < 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, r.FormValue("peer_id"), "/settings/tailnet",
			localized("flows.tailnet.failed"), localized("action.refusal.incomplete"))
		return
	}
	var expiresAt time.Time
	if raw := strings.TrimSpace(r.FormValue("expires_at")); raw != "" {
		expiresAt, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			s.renderRefusal(w, r, http.StatusBadRequest, r.FormValue("peer_id"), "/settings/tailnet",
				localized("flows.tailnet.failed"), localized("action.refusal.incomplete"))
			return
		}
	}
	result, err := s.operator.ApplyTailnetPeerIgnore(r.Context(), operator.TailnetPeerIgnoreApplyRequest{
		TailnetPeerIgnorePreviewRequest: operator.TailnetPeerIgnorePreviewRequest{
			PeerID: r.FormValue("peer_id"), Action: r.FormValue("action"),
			ExpiresAt: expiresAt, Reason: r.FormValue("reason"),
		},
		ExpectedRevision: expectedRevision, ConfirmHostname: r.FormValue("confirm_hostname"),
		PreviewDigest: r.FormValue("preview_digest"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	}, time.Now().UTC())
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "tailnet apply", r.FormValue("peer_id"), "/settings/tailnet",
			localized("flows.tailnet.failed"))
		return
	}
	_ = result
	http.Redirect(w, r, "/settings/tailnet", http.StatusSeeOther)
}

// doMachineChannel 改一台機器的可反悔通道指派。
func (s *Server) doMachineChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	channel := r.FormValue("channel")
	revision, parseErr := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	var expected *int64
	if parseErr == nil {
		expected = &revision
	}
	req := operator.MachineChannelRequest{
		MachineID: id, Channel: channel, ExpectedRevision: expected,
		ConfirmDisplayName: r.FormValue("confirm"),
		IdempotencyKey:     r.FormValue("idempotency_key"),
		Actor:              operator.ActorFromRequest(r, operator.SourceKindWeb),
	}
	if _, err := s.operator.ChangeMachineChannel(req); err != nil {
		s.renderOperatorRefusal(w, r, err, "machine channel", id, "/machines/"+id, localized("flows.channel.failed"))
		return
	}
	http.Redirect(w, r, "/machines/"+id, http.StatusSeeOther)
}

// enrollTTL 是網頁開出來的票的壽命。
//
// ⚠ 比 CLI 的 24h 短。理由是這兩個動作的情境不一樣：CLI 開票通常是
// 「等一下要去裝那台」，網頁開票是「我現在人就在這台前面」。
// 一張活 24 小時的票，在它被用掉之後還會在瀏覽器歷史裡躺一整天。
const enrollTTL = 2 * time.Hour

const enrollTTLSeconds = int64(enrollTTL / time.Second)

// A missing or unrecognized mode must never default to Managed.
func ticketMode(values []string) (monitorOnly, ok bool) {
	if len(values) != 1 {
		return false, false
	}
	switch values[0] {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// previewEnrollToken is deliberately a separate POST from creation.  The
// first form has no secret and changes no state: it freezes the domain-owned
// impact digest and mints exactly one request key for the confirmation page.
// Refreshing or resubmitting the eventual create therefore cannot mint a
// second credential under a conveniently new key.
func (s *Server) previewEnrollToken(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	failed := localized("action.enroll_preview.failed")
	monitorOnly, ok := ticketMode(r.PostForm["monitor_only"])
	if !ok {
		s.renderRefusal(w, r, http.StatusBadRequest, name, enrollmentBack, failed, localized("enrollment.mode.choose"))
		return
	}
	if err := EnrollmentRefusal(s.hubBase); err != nil {
		s.renderRefusal(w, r, http.StatusConflict, name, enrollmentBack, failed, publicURLRefusalText(err))
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason != "" {
		if _, ok := s.previewReason(w, r, reason, name, enrollmentBack, failed); !ok {
			return
		}
	}
	preview, err := s.operator.PreviewEnrollToken(operator.EnrollTokenPreviewRequest{
		MonitorOnly: monitorOnly, DisplayName: r.FormValue("name"),
		TTLSeconds: enrollTTLSeconds,
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator enroll preview failed: %v", err)
		}
		s.renderRefusal(w, r, status, name, enrollmentBack, failed, operatorRefusal(err)...)
		return
	}
	if err := validateEnrollPreviewRenderResult(preview); err != nil {
		log.Printf("operator enroll preview returned inconsistent result: %v", err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, enrollmentBack,
			failed, localized("action.refusal.internal"))
		return
	}

	key, err := operator.NewIdempotencyKey("web-enroll-token")
	if err != nil {
		log.Printf("operator enroll preview failed to generate idempotency key: %v", err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, enrollmentBack,
			failed, localized("action.refusal.internal"))
		return
	}

	s.render(w, r, "enrollment_preview.html", page{
		ReturnTo:  enrollmentBack,
		TitleText: localized("enrollment.preview.heading", preview.DisplayName), Nav: "machines-enrollment",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		EnrollPreview: &enrollPreviewResult{
			MonitorOnly: preview.MonitorOnly, Name: preview.DisplayName, Reason: reason,
			PreviewDigest: preview.PreviewDigest, IdempotencyKey: key,
			ExpiresAt:                  preview.ExpiresAtIfCreatedNow.Local().Format("2006-01-02 15:04"),
			TTLHours:                   int(preview.TTLSeconds / 3600),
			CreatesExpectedMachine:     preview.CreatesExpectedMachine,
			InitialState:               preview.InitialState,
			RevocationKeepsRegistryRow: preview.RevocationKeepsRegistryRow,
			SecretDelivery:             preview.SecretDelivery,
		},
	})
}

func validateEnrollPreviewRenderResult(result operator.EnrollTokenPreviewResult) error {
	if result.DisplayName == "" || result.TTLSeconds != enrollTTLSeconds || result.PreviewDigest == "" ||
		result.PreviewedAt.IsZero() || result.ExpiresAtIfCreatedNow.IsZero() {
		return errors.New("missing enrollment preview identity, digest, or fixed expiry")
	}
	if !result.ExpiresAtIfCreatedNow.Equal(result.PreviewedAt.Add(enrollTTL)) {
		return errors.New("enrollment preview expiry does not match fixed TTL")
	}
	if !result.CreatesExpectedMachine || result.InitialState != store.OperatorEnrollTokenInitialStateNeverReported ||
		!result.RevocationKeepsRegistryRow || result.SecretDelivery != store.OperatorEnrollTokenSecretDeliveryFirstOnly {
		return errors.New("unexpected enrollment impact policy")
	}
	return nil
}

// doEnrollToken 開一張票，並且把明文**只顯示這一次**。
//
// ⚠⚠ 這條路徑跟 retire 的風險是不同類的：
//
// retire 可以反悔 —— 按錯了就 unretire，狀態回得去。
// 一張畫在畫面上的 token **收不回來**：它在被畫出來的那一刻就已經進了
// 瀏覽器歷史、可能進了截圖、進了任何一個看得到那個畫面的人眼裡。
// `RevokeEnrollToken` 能做的是讓那串字**不能再兌換**，不是讓它消失。
//
// 所以這一頁的三條規則：
//
//  1. **不留、不重顯。** 資料庫裡只有 hash，這一頁重新整理就沒了。
//     沒有「顯示上一次發的 token」這種功能 —— 那等於把一次性變成永久。
//  2. **audit 記「發過一張給誰」，不記 token 本身。**
//     一個把憑證寫進 audit 的系統，是把稽核紀錄變成第二個外洩點。
//  3. **畫面上要講出「開票就進分母」。** 開票的那一刻名冊就多一台，
//     而它會亮紅燈直到報到 —— 那是刻意的，但沒講的話會被當成 bug。
func (s *Server) doEnrollToken(w http.ResponseWriter, r *http.Request) {
	// Production's operator boundary already sets this globally; keep the
	// secret-bearing handler safe when embedded or tested without that wrapper.
	w.Header().Set("Cache-Control", "no-store")
	name := strings.TrimSpace(r.FormValue("name"))
	failed := localized("action.enroll.failed")
	monitorOnly, ok := ticketMode(r.PostForm["monitor_only"])
	if !ok {
		s.renderRefusal(w, r, http.StatusBadRequest, name, enrollmentBack, failed, localized("enrollment.mode.choose"))
		return
	}
	if err := EnrollmentRefusal(s.hubBase); err != nil {
		s.renderRefusal(w, r, http.StatusConflict, name, enrollmentBack, failed, publicURLRefusalText(err))
		return
	}
	result, err := s.operator.CreateEnrollToken(operator.EnrollTokenCreateRequest{
		MonitorOnly: monitorOnly, DisplayName: r.FormValue("name"),
		TTLSeconds:     enrollTTLSeconds,
		PreviewDigest:  r.FormValue("preview_digest"),
		Reason:         r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator enroll create failed: %v", err)
		}
		s.renderRefusal(w, r, status, name, enrollmentBack, failed, operatorRefusal(err)...)
		return
	}
	if err := validateEnrollTokenRenderResult(result); err != nil {
		// Never log the result: a malformed fresh result may contain the one-time
		// secret.  The flags below are enough to diagnose a service-contract bug.
		log.Printf("operator enroll create returned inconsistent result: %v (replayed=%t secret_available=%t recovery_required=%t)",
			err, result.Replayed, result.SecretAvailable, result.RecoveryRequired)
		s.renderRefusal(w, r, http.StatusInternalServerError, result.DisplayName, enrollmentBack,
			localized("action.enroll.not_shown"), localized("action.enroll.not_shown.detail"))
		return
	}

	s.render(w, r, "token.html", page{
		ReturnTo:  enrollmentBack,
		TitleText: localized("token.heading", result.DisplayName), Nav: "machines-enrollment",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		Token: &tokenResult{
			Name: result.DisplayName, MachineID: result.MachineID,
			Token: result.EnrollmentToken, SecretAvailable: result.SecretAvailable,
			Replayed: result.Replayed, RecoveryRequired: result.RecoveryRequired,
			RecoveryAction: result.RecoveryAction,
			ExpiresAt:      result.ExpiresAt.Local().Format("2006-01-02 15:04"),
			TTLHours:       int(result.TTLSeconds / 3600),
			HubBase:        s.hubBase,
		},
	})
}

func validateEnrollTokenRenderResult(result operator.EnrollTokenCreateResult) error {
	if result.MachineID == "" || result.DisplayName == "" || result.TTLSeconds != enrollTTLSeconds ||
		result.PreviewDigest == "" || result.CreatedAt.IsZero() || result.ExpiresAt.IsZero() {
		return errors.New("missing enrollment identity or expiry")
	}
	if !result.ExpiresAt.Equal(result.CreatedAt.Add(enrollTTL)) {
		return errors.New("enrollment expiry does not match fixed TTL")
	}
	if result.Replayed {
		if result.EnrollmentToken != "" || result.SecretAvailable || !result.RecoveryRequired ||
			result.RecoveryAction != store.OperatorEnrollTokenRecoveryRevokeAndReissue {
			return errors.New("replay did not redact secret or prescribe recovery")
		}
		return nil
	}
	if result.EnrollmentToken == "" || !result.SecretAvailable || result.RecoveryRequired || result.RecoveryAction != "" {
		return errors.New("fresh result did not contain exactly one recoverable secret")
	}
	return nil
}

// previewRevokeToken is a read-only review of the exact pending enrollment
// ticket and the fixed impact policy.  It deliberately does not inspect or
// mutate active agent credentials: those are a different lifecycle.
func (s *Server) previewRevokeToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	failed := localized("action.revoke_preview.failed")
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason != "" {
		if _, ok := s.previewReason(w, r, reason, id, "/machines/"+id, failed); !ok {
			return
		}
	}
	preview, err := s.operator.PreviewEnrollTokenRevocation(
		operator.EnrollTokenRevocationPreviewRequest{MachineID: id})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator pending enrollment ticket revocation preview failed machine=%s: %v", id, err)
		}
		s.renderRefusal(w, r, status, id, "/machines/"+id, failed, operatorRefusal(err)...)
		return
	}
	if err := validateEnrollTokenRevocationPreviewRenderResult(id, preview); err != nil {
		log.Printf("operator pending enrollment ticket revocation preview returned inconsistent result machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, "/machines/"+id,
			failed, localized("action.refusal.internal"))
		return
	}

	key, err := operator.NewIdempotencyKey("web-enroll-token-revoke")
	if err != nil {
		log.Printf("operator pending enrollment ticket revocation preview failed to generate idempotency key machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, "/machines/"+id,
			failed, localized("action.refusal.internal"))
		return
	}

	// The page carries a one-attempt request key. It is not a bearer secret,
	// but caching it would make a later browser revisit unexpectedly replay an
	// old operator decision.
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "revoke_token_preview.html", page{
		ReturnTo:  machineActionsURL(id),
		TitleText: localized("revoke.heading", preview.DisplayName), Nav: "machines-detail",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		EnrollTokenRevocationPreview: &enrollTokenRevocationPreviewResult{
			MachineID: preview.MachineID, Name: preview.DisplayName,
			Reason:        reason,
			PreviewDigest: preview.PreviewDigest, IdempotencyKey: key,
			TokenCreatedAt: preview.TokenCreatedAt.Local().Format("2006-01-02 15:04:05 MST"),
			TokenExpiresAt: preview.TokenExpiresAt.Local().Format("2006-01-02 15:04:05 MST"),
			PreviewedAt:    preview.PreviewedAt.Local().Format("2006-01-02 15:04:05 MST"),
			TokenExpired:   preview.TokenExpired, RegistryRetained: preview.RegistryRetained,
			DenominatorDelta:              preview.DenominatorDelta,
			ActiveAgentCredentialAffected: preview.ActiveAgentCredentialAffected,
		},
	})
}

func validateEnrollTokenRevocationPreviewRenderResult(machineID string,
	result operator.EnrollTokenRevocationPreviewResult,
) error {
	if result.MachineID == "" || result.MachineID != machineID || result.DisplayName == "" ||
		result.TokenCreatedAt.IsZero() || result.TokenExpiresAt.IsZero() || result.PreviewedAt.IsZero() ||
		len(result.PreviewDigest) != len("sha256:")+64 || !strings.HasPrefix(result.PreviewDigest, "sha256:") {
		return errors.New("missing or mismatched pending enrollment ticket identity")
	}
	if !result.TokenExpiresAt.After(result.TokenCreatedAt) || result.PreviewedAt.Before(result.TokenCreatedAt) ||
		result.TokenExpired != !result.PreviewedAt.Before(result.TokenExpiresAt) {
		return errors.New("pending enrollment ticket timestamps are inconsistent")
	}
	if !result.RegistryRetained || result.DenominatorDelta != 0 || result.ActiveAgentCredentialAffected {
		return errors.New("unexpected pending enrollment ticket revocation policy")
	}
	return nil
}

// doRevokeToken confirms revocation of the exact pending enrollment ticket
// reviewed above.  It does not append a second best-effort audit row: the
// canonical operator service owns the atomic delete, receipt, idempotency and
// original audit evidence.
func (s *Server) doRevokeToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reason := strings.TrimSpace(r.FormValue("reason"))
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.operator.RevokeEnrollToken(operator.EnrollTokenRevocationRequest{
		MachineID: id, PreviewDigest: r.FormValue("preview_digest"),
		Reason:         reason,
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator pending enrollment ticket revocation failed machine=%s: %v", id, err)
		}
		s.renderRefusal(w, r, status, id, "/machines/"+id,
			localized("action.revoke.failed"), operatorRefusal(err)...)
		return
	}
	headline := localized("action.revoke.done")
	if result.Replayed {
		headline = localized("action.revoke.replayed")
	}
	reasonText := localized("action.revoke.no_reason")
	if reason != "" {
		reasonText = localized("action.revoke.reason", reason)
	}
	expiry := localized("action.revoke.unexpired")
	if result.TokenWasExpired {
		expiry = localized("action.revoke.expired")
	}
	s.renderAction(w, r, http.StatusOK, actionResult{
		Subject: result.DisplayName, Back: "/machines/" + id, Changed: true,
		Status: &actionStatus{Headline: headline, Detail: []displayText{
			reasonText,
			localized("action.revoke.revoked_at", result.RevokedAt.Local().Format("2006-01-02 15:04:05 MST")),
			expiry,
			localized("action.revoke.impact"),
		}},
	})
}

// tokenResult 是「票只出現這一次」的那一頁。
type tokenResult struct {
	Name, MachineID, Token string
	ExpiresAt              string
	TTLHours               int
	SecretAvailable        bool
	Replayed               bool
	RecoveryRequired       bool
	RecoveryAction         string
	// HubBase 空字串代表 serve path 沒有提供可信的部署位址。
	HubBase string
}

type enrollPreviewResult struct {
	MonitorOnly                                 bool
	Name, Reason, PreviewDigest, IdempotencyKey string
	ExpiresAt                                   string
	TTLHours                                    int
	CreatesExpectedMachine                      bool
	InitialState                                string
	RevocationKeepsRegistryRow                  bool
	SecretDelivery                              string
}

type enrollTokenRevocationPreviewResult struct {
	MachineID, Name, Reason, PreviewDigest, IdempotencyKey string
	TokenCreatedAt, TokenExpiresAt, PreviewedAt            string
	TokenExpired, RegistryRetained                         bool
	DenominatorDelta                                       int64
	ActiveAgentCredentialAffected                          bool
}

// doConnect 記下「有人要連過去」，然後把瀏覽器轉過去。
//
// ⚠⚠ 這裡**不是代理**。轉址之後 Hub 就完全離開那條路徑了 ——
// 它從來沒有拿到過 BAT 的憑證，也不轉發任何一個位元組。
// 這一頁同時把位址印成可複製的文字，所以人隨時可以繞過這個按鈕；
// 那是刻意的，而且 audit 頁面上會講出來：這裡記的是**走這個按鈕的**連線，
// 不是「所有的連線」。一個宣稱自己記下了全部連線的 audit 是在說謊。
func (s *Server) doConnect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	machine, err := s.operator.MachineDetail(id, time.Now().UTC())
	if err != nil {
		s.recordMachineConnectWebAudit(r, operator.MachineConnectAuditRequest{
			Outcome: operator.MachineConnectAuditDetailUnavailable, MachineID: id,
		})
		s.renderRefusal(w, r, http.StatusNotFound, "", "/machines", localized("action.refusal.machine_not_found"))
		return
	}
	if err := s.store.MachineExecutionAllowed(id); err != nil {
		s.renderRefusal(w, r, http.StatusForbidden, machine.Item.DisplayName, "/machines/"+id,
			localized("flows.connect.monitor_only"), localized("flows.connect.monitor_only.detail"))
		return
	}
	connect, err := s.operator.MachineConnect(machine)
	if err != nil {
		s.recordMachineConnectWebAudit(r, operator.MachineConnectAuditRequest{
			Outcome: operator.MachineConnectAuditProjectionUnavailable, MachineID: id,
		})
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("machine.connect.unavailable"))
		return
	}
	reason := r.FormValue("reason")

	if !connect.Available || connect.URL == nil {
		// ⚠ 連不上也要記。「有人試著連 sampleagent2，而它綁在 localhost」
		// 正好是事後最想知道的那種事 —— 它會告訴你哪一台該去改設定了。
		s.recordMachineConnectWebAudit(r, operator.MachineConnectAuditRequest{
			Outcome: operator.MachineConnectAuditAddressUnavailable, MachineID: id,
			Connect: &connect, Reason: reason,
		})
		s.renderRefusal(w, r, http.StatusOK, connect.DisplayName, "/machines/"+id,
			localized("flows.connect.no_address"), connectWhyText(connect))
		return
	}

	s.recordMachineConnectWebAudit(r, operator.MachineConnectAuditRequest{
		Outcome: operator.MachineConnectAuditRedirected, MachineID: id,
		Connect: &connect, Reason: reason,
	})
	// 303：讓瀏覽器用 GET 去打那個位址，而且重新整理不會再 POST 一次。
	http.Redirect(w, r, connect.URL.Text, http.StatusSeeOther)
}

// Connect audit is observational and best-effort: failure to write the row
// does not change whether the already measured redirect is available. The
// operator service owns the row shape; Web supplies only typed outcome,
// measured projection, reason, and the boundary's verified actor.
func (s *Server) recordMachineConnectWebAudit(r *http.Request, request operator.MachineConnectAuditRequest) {
	request.Actor = operator.ActorFromRequest(r, operator.SourceKindWeb)
	if err := s.operator.RecordMachineConnectAudit(request); err != nil {
		log.Printf("operator machine connect Web audit failed outcome=%s: %v", request.Outcome, err)
	}
}

type lifecyclePreviewView struct {
	MachineID, DisplayName, CurrentState, DesiredState                  string
	Reason, PreviewDigest, IdempotencyKey                               string
	Revision                                                            int64
	InDenominatorBefore, InDenominatorAfter                             bool
	DenominatorDelta                                                    int64
	RegistryRetained, HistoryPreserved, ChannelPreserved                bool
	Channel                                                             string
	ChannelRevision                                                     int64
	AgentCredentialPresent                                              bool
	AgentAuthenticationBefore, AgentAuthenticationAfter                 bool
	PendingEnrollmentTokenCount, PendingEnrollmentTokenExpiredCount     int64
	PendingEnrollmentRedemptionBefore, PendingEnrollmentRedemptionAfter bool
	ActiveJobCount, OpenAgentSessionCount                               int64
	Blockers                                                            []localizedText
	Effects                                                             []localizedText
}

// lifecycleEffectTexts says what the change does to the device's Attention
// items and to its queued jobs.
func lifecycleEffectTexts(preview operator.MachineLifecyclePreviewResult) []localizedText {
	var texts []localizedText
	switch {
	case preview.CurrentState == preview.DesiredState:
		return nil
	case preview.DesiredState == store.MachineLifecycleActive:
		return []localizedText{localized("flows.lifecycle_preview.restore_attention")}
	case preview.AttentionItemsClosed == 1:
		texts = append(texts, localized("flows.lifecycle_preview.retire_attention_one",
			preview.AttentionItemsClosed-preview.AttentionItemsQuiet, preview.AttentionItemsQuiet))
	case preview.AttentionItemsClosed > 1:
		texts = append(texts, localized("flows.lifecycle_preview.retire_attention", preview.AttentionItemsClosed,
			preview.AttentionItemsClosed-preview.AttentionItemsQuiet, preview.AttentionItemsQuiet))
	}
	switch {
	case preview.QueuedJobsWithdrawn == 1:
		texts = append(texts, localized("flows.lifecycle_preview.retire_queued_one"))
	case preview.QueuedJobsWithdrawn > 1:
		texts = append(texts, localized("flows.lifecycle_preview.retire_queued", preview.QueuedJobsWithdrawn))
	}
	return texts
}

// lifecycleBlockerTexts says why a lifecycle change cannot be applied yet.
func lifecycleBlockerTexts(blockers []store.MachineLifecycleBlocker) []localizedText {
	texts := make([]localizedText, 0, len(blockers))
	for _, blocker := range blockers {
		if blocker == store.MachineLifecycleBlockerNonterminalJobs {
			texts = append(texts, localized("flows.lifecycle_preview.blocker.nonterminal_jobs"))
			continue
		}
		texts = append(texts, localized("flows.lifecycle_preview.blocker.other", string(blocker)))
	}
	return texts
}

func (s *Server) previewMachineLifecycle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	reason := strings.TrimSpace(r.FormValue("reason"))
	failed := localized("flows.lifecycle.preview_failed")
	if reason == "" {
		s.renderRefusal(w, r, http.StatusBadRequest, id, "/machines/"+id, failed, localized("flows.lifecycle.refusal.reason"))
		return
	}
	if _, ok := s.previewReason(w, r, reason, id, "/machines/"+id, failed); !ok {
		return
	}
	revision, parseErr := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	var expected *int64
	if parseErr == nil {
		expected = &revision
	}
	preview, err := s.operator.PreviewMachineLifecycle(operator.MachineLifecyclePreviewRequest{
		MachineID: id, DesiredState: store.MachineLifecycleState(r.FormValue("desired_state")),
		ExpectedRevision: expected,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "lifecycle preview", id, "/machines/"+id, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-machine-lifecycle")
	if err != nil {
		log.Printf("operator lifecycle preview failed to generate idempotency key machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, "/machines/"+id,
			failed, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "lifecycle_preview.html", page{
		ReturnTo: machineActionsURL(id),
		Title:    "確認 " + preview.DisplayName + " 的生命週期變更", TitleText: localized("flows.lifecycle_preview.page", preview.DisplayName), Nav: "machines-detail",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		LifecyclePreview: &lifecyclePreviewView{
			MachineID: preview.MachineID, DisplayName: preview.DisplayName,
			CurrentState: string(preview.CurrentState), DesiredState: string(preview.DesiredState),
			Reason: reason, PreviewDigest: preview.PreviewDigest,
			IdempotencyKey: key, Revision: preview.LifecycleRevision,
			InDenominatorBefore: preview.InDenominatorBefore, InDenominatorAfter: preview.InDenominatorAfter,
			DenominatorDelta: preview.DenominatorDelta, RegistryRetained: preview.RegistryRetained,
			HistoryPreserved: preview.HistoryPreserved, Channel: preview.Channel,
			ChannelRevision: preview.ChannelRevision, ChannelPreserved: preview.ChannelPreserved,
			AgentCredentialPresent:             preview.AgentCredentialPresent,
			AgentAuthenticationBefore:          preview.AgentAuthenticationBefore,
			AgentAuthenticationAfter:           preview.AgentAuthenticationAfter,
			PendingEnrollmentTokenCount:        preview.PendingEnrollmentTokenCount,
			PendingEnrollmentTokenExpiredCount: preview.PendingEnrollmentTokenExpiredCount,
			PendingEnrollmentRedemptionBefore:  preview.PendingEnrollmentRedemptionBefore,
			PendingEnrollmentRedemptionAfter:   preview.PendingEnrollmentRedemptionAfter,
			ActiveJobCount:                     preview.ActiveJobCount,
			OpenAgentSessionCount:              preview.OpenAgentSessionCount,
			Blockers:                           lifecycleBlockerTexts(preview.Blockers),
			Effects:                            lifecycleEffectTexts(preview),
		},
	})
}

// The legacy route names remain stable bookmarks/forms, but both now enter
// the same canonical lifecycle service and cannot bypass preview, revision,
// typed confirmation, idempotency, or atomic audit.
func (s *Server) doRetire(w http.ResponseWriter, r *http.Request) {
	s.applyMachineLifecycle(w, r, store.MachineLifecycleRetired)
}

func (s *Server) doUnretire(w http.ResponseWriter, r *http.Request) {
	s.applyMachineLifecycle(w, r, store.MachineLifecycleActive)
}

func (s *Server) applyMachineLifecycle(w http.ResponseWriter, r *http.Request, desired store.MachineLifecycleState) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	revision, parseErr := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	var expected *int64
	if parseErr == nil {
		expected = &revision
	}
	result, err := s.operator.ChangeMachineLifecycle(operator.MachineLifecycleRequest{
		MachineID: id, DesiredState: desired, ExpectedRevision: expected,
		ConfirmDisplayName: r.FormValue("confirm"), PreviewDigest: r.FormValue("preview_digest"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "lifecycle apply "+string(desired), id, "/machines/"+id,
			localized("flows.lifecycle.failed"))
		return
	}
	if result.MachineID != id || result.State != desired || result.DisplayName == "" {
		log.Printf("operator lifecycle apply returned inconsistent result machine=%s desired=%s", id, desired)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, "/machines/"+id,
			localized("flows.lifecycle.unconfirmed"), localized("flows.refusal.receipt"))
		return
	}
	http.Redirect(w, r, "/machines/"+id+"?section=actions#actions", http.StatusSeeOther)
}

// renderAction writes the page a form submission returns when the handler
// states the result as catalog text in action.Status.
func (s *Server) renderAction(w http.ResponseWriter, r *http.Request, status int, action actionResult) {
	// A fragment belongs to the browser and cannot be part of return_to.
	path, _, _ := strings.Cut(action.Back, "#")
	// Also avoid reopening a refused GET link, including a terminal session URL.
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && status >= 400 && status < 500 {
		if back, err := navigationReturnTarget(path); err == nil {
			r = r.Clone(r.Context())
			r.URL = back
		}
	}
	s.renderStatus(w, r, status, "action.html", page{
		ReturnTo:  path,
		TitleText: action.Status.Headline, Nav: actionNav(action.Back),
		Now:    time.Now().Local().Format("2006-01-02 15:04"),
		Action: &action,
	})
}

// renderStatus renders a page under a status other than 200 OK. The status
// line goes out before render runs, so the language headers render sets
// would come too late; they are set here first, from the same request.
func (s *Server) renderStatus(w http.ResponseWriter, r *http.Request, status int, name string, data page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", string(navigationLocaleFromRequest(r)))
	w.Header().Add("Vary", "Cookie, Accept-Language")
	w.WriteHeader(status)
	s.render(w, r, name, data)
}

// renderRefusal is the page for a request the Hub did not carry out.
func (s *Server) renderRefusal(w http.ResponseWriter, r *http.Request, status int,
	subject, back string, headline localizedText, detail ...displayText) {
	s.renderAction(w, r, status, actionResult{
		Subject: subject, Back: back, Status: &actionStatus{Headline: headline, Detail: detail},
	})
}

// Handlers shared with /v1 keep the API's plain error body. If the
// console page itself is forbidden, link to the overview.
func (s *Server) renderRequestRefusal(w http.ResponseWriter, r *http.Request, status int, back string, reason localizedText) {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		localizedHTTPError(w, r, status, reason)
		return
	}
	if status == http.StatusForbidden && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		back = "/"
	}
	s.renderRefusal(w, r, status, "", back, localized("boundary.refusal.title"), reason)
}

// renderQueryRefusal returns to the same page without carrying a rejected
// filter into the navigation or language switch.
func (s *Server) renderQueryRefusal(w http.ResponseWriter, r *http.Request, status int, detail localizedText) {
	clean := r.Clone(r.Context())
	clean.URL.RawQuery, clean.URL.ForceQuery = "", false
	s.renderAction(w, clean, status, actionResult{
		QueryRefusal: true, Back: clean.URL.EscapedPath(),
		Status: &actionStatus{Headline: localized("link.invalid"), Detail: []displayText{detail}},
	})
}

// Report readers serve both a console page and its CSV download. When
// the report itself is unavailable, return to the list that links to it.
func (s *Server) reportReadError(w http.ResponseWriter, r *http.Request, status int, back string, reason localizedText) {
	if strings.HasSuffix(r.URL.Path, ".csv") {
		localizedHTTPError(w, r, status, reason)
		return
	}
	s.renderRefusal(w, r, status, "", back, reason)
}

func (s *Server) reportQueryError(w http.ResponseWriter, r *http.Request, status int, detail localizedText) {
	if strings.HasSuffix(r.URL.Path, ".csv") {
		localizedHTTPError(w, r, status, detail)
		return
	}
	switch detail.ID {
	case "timeline.refusal.range":
		detail = localized("link.timeline.period")
	case "tickets.query_invalid":
		detail = localized("link.tickets.period")
	case "gaps.link_invalid":
		if r.URL.Path == "/reports/updates" {
			detail = localized("link.rings")
		}
	}
	s.renderQueryRefusal(w, r, status, detail)
}

// localizedHTTPError is http.Error with a body in the request's language,
// for a response that has no page to render into.
func localizedHTTPError(w http.ResponseWriter, r *http.Request, status int, text localizedText) {
	locale := navigationLocaleFromRequest(r)
	body, err := text.render(locale)
	if err != nil {
		log.Printf("render error body %s: %v", text.ID, err)
		body = http.StatusText(status)
	}
	w.Header().Set("Content-Language", string(locale))
	w.Header().Add("Vary", "Cookie, Accept-Language")
	http.Error(w, body, status)
}

// renderOperatorRefusal is the page for an operator service refusal. Only an
// unexpected failure is logged, and never with a request body.
func (s *Server) renderOperatorRefusal(w http.ResponseWriter, r *http.Request, err error,
	step, subject, back string, headline localizedText) {
	status, _, _ := operator.HTTPError(err)
	if status == http.StatusInternalServerError {
		log.Printf("operator %s failed subject=%q: %v", step, subject, err)
	}
	s.renderRefusal(w, r, status, subject, back, headline, operatorRefusal(err)...)
}

// actionResult is the page a submitted form returns. Status holds the result
// as catalog text, so the page follows the request language. Handlers not yet
// converted leave Status nil and pass Traditional Chinese in Headline, Detail
// and BackLabel.
type actionResult struct {
	Subject, Back string
	Changed       bool
	QueryRefusal  bool
	Status        *actionStatus
}

type actionStatus struct {
	// DiskWritesOff states that disk changes are off on this Hub.
	DiskWritesOff bool
	Headline      localizedText
	Detail        []displayText
	// Evidence is a check's own words, such as a validator message, shown as
	// machine output under the detail.
	Evidence string
}

// BackText is the label of the link back to the page the form came from.
func (a actionResult) BackText() localizedText {
	if a.QueryRefusal {
		return localized("link.without_filters")
	}
	return actionBackText(a.Back)
}

// actionNav is the Nav of the page an action result returns to, so the
// result keeps that page's workload and rail.
func actionNav(back string) string {
	path, _, _ := strings.Cut(back, "#")
	path, _, _ = strings.Cut(path, "?")
	if nav, ok := actionNavs[path]; ok {
		return nav
	}
	switch {
	case strings.HasPrefix(path, aiPolicyBack+"/"):
		return "ai-policy"
	case strings.HasPrefix(path, "/machines/"), strings.HasPrefix(path, "/disk-reports/"):
		return "machines-detail"
	case strings.HasPrefix(path, "/apps/"):
		return "apps"
	case strings.HasPrefix(path, "/deployments/"):
		return "deployments-detail"
	case strings.HasPrefix(path, "/jobs/"):
		return "jobs-detail"
	case strings.HasPrefix(path, maintenanceBack+"/"):
		return "tenant-maintenance"
	case strings.HasPrefix(path, diskPoliciesBack+"/"):
		return "tenant-disk-policies"
	case strings.HasPrefix(path, schedulesBack+"/"):
		return "tenant-schedules"
	case strings.HasPrefix(path, verifiersBack+"/"):
		return "tenant-verifiers"
	case strings.HasPrefix(path, updateRingsBack+"/"):
		return "updates-ring"
	default:
		return ""
	}
}

// actionNavs maps the console pages a form can return to onto their Nav.
// Pages under a resource path (a device, a deployment, a job) are matched by
// prefix in actionNav instead.
var actionNavs = map[string]string{
	"/":                      "dashboard",
	"/machines":              "machines",
	enrollmentBack:           "machines-enrollment",
	"/machines/join":         "machines-join",
	configurationBack:        "machines-configuration",
	"/machines/host-profile": "machines-configuration",
	complianceBack:           "machines-compliance",
	aiPolicyBack:             "ai-policy",
	"/readiness":             "readiness",
	"/machines/lifecycle":    "machines-lifecycle",
	"/updates":               "updates",
	updateRingsBack:          "updates-rings",
	"/apps":                  "apps",
	"/signins":               "signins",
	"/deployments":           "deployments",
	"/settings/tailnet":      "tailnet",
	"/jobs":                  "jobs",
	"/reports":               "reports",
	"/checks":                "checks",
	"/reports/changes":       "changes",
	"/reports/tickets":       "tickets",
	"/reports/usage":         "usage-report",
	"/reports/enrollment":    "enrollment-report",
	"/reports/software":      "software-report",
	"/reports/install":       "install-report",
	"/reports/errors":        "error-report",
	errorRecordsPath:         "error-report",
	"/reports/updates":       "update-report",
	"/reports/profile":       "profile-report",
	"/audit":                 "audit",
	dailyReportPath:          "daily-report",
	maintenanceBack:          "tenant-maintenance",
	offlineAlertsBack:        "tenant-offline-alerts",
	usageAlertsBack:          "tenant-usage-alerts",
	"/channels":              "channels",
	diskPoliciesBack:         "tenant-disk-policies",
	diskCleanBack:            "tenant-disk-clean",
	diskApprovalsBack:        "tenant-approvals",
	"/tenant/disk-alerts":    "tenant-disk-alerts",
	schedulesBack:            "tenant-schedules",
	"/tenant/certificates":   "tenant-certificates",
	"/secrets":               "secrets",
	verifiersBack:            "tenant-verifiers",
	"/tenant/data":           "tenant-data",
	apiReferencePath:         "tenant-api",
	networkRequirementsPath:  "tenant-network",
	diagnosticsBack:          "machines-diagnostics",
	"/attention":             "attention",
	"/attention/loops":       "loops",
}

func actionBackText(back string) localizedText {
	switch {
	case back == "/attention":
		return localized("nav.attention")
	case back == "/machines" || strings.HasPrefix(back, "/machines?"):
		return localized("nav.all_devices")
	case back == "/jobs":
		return localized("nav.jobs")
	case back == "/deployments":
		return localized("nav.deployments")
	case back == "/signins":
		return localized("nav.signins")
	case back == "/reports":
		return localized("nav.reports_overview")
	case back == "/machines/enrollment" || strings.HasPrefix(back, "/machines/enrollment?"):
		return localized("enrollment.back")
	case back == "/machines/diagnostics":
		return localized("action.back.diagnostics")
	case back == complianceBack:
		return localized("flows.back.compliance")
	case back == aiPolicyBack:
		return localized("flows.back.ai_policy")
	case strings.HasPrefix(back, aiPolicyBack+"/roles/"):
		return localized("flows.back.ai_role")
	case back == configurationBack:
		return localized("flows.back.configuration")
	case back == "/machines/join":
		return localized("flows.back.join")
	case back == "/machines/host-profile":
		return localized("host_profile.back_to_form")
	case strings.HasPrefix(back, "/machines/"):
		return localized("action.back.device")
	case back == "/apps" || strings.HasPrefix(back, "/apps?"):
		return localized("flows.back.apps")
	case back == "/settings/tailnet":
		return localized("flows.back.tailnet")
	case strings.HasPrefix(back, "/deployments/"):
		return localized("action.back.deployment")
	case back == diskCleanBack:
		return localized("diskclean.back")
	case back == "/" || strings.HasPrefix(back, "/?"):
		return localized("action.back.overview")
	case back == "/tenant/maintenance":
		return localized("action.back.maintenance")
	case back == schedulesBack:
		return localized("schedules.back")
	case back == "/checks":
		return localized("schedules.setup.back")
	case back == usageAlertsBack:
		return localized("usage.light.settings")
	case back == offlineAlertsBack:
		return localized("schedules.offline.back")
	case back == "/channels":
		return localized("channels.back")
	case back == verifiersBack:
		return localized("verifiers.back.list")
	case strings.HasPrefix(back, verifiersBack+"/"):
		return localized("verifiers.back.detail")
	case back == updateRingsBack:
		return localized("update_ring.back")
	case strings.HasPrefix(back, updateRingsBack+"/"):
		return localized("update_ring.back_to_ring")
	default:
		return localized("action.back.previous")
	}
}

// operatorRefusalTexts says, for each refusal the enrollment and verifier
// handlers can get from the operator service, what happened and the next step.
var operatorRefusalTexts = map[string]localizedText{
	"role_invalid":                              localized("ai_policy.refusal.role_invalid"),
	"role_not_found":                            localized("ai_policy.refusal.role_not_found"),
	"scope_not_found":                           localized("ai_policy.refusal.scope_not_found"),
	"signing_key_unavailable":                   localized("ai_policy.refusal.signing"),
	store.OperatorCodeHelperDownloadUnavailable: localized("ai_policy.refusal.helper"),
	"stale_preview":                             localized("action.refusal.preview_stale"),
	"revision_conflict":                         localized("action.refusal.preview_stale"),
	"missing_expected_revision":                 localized("action.refusal.incomplete"),

	store.OperatorCodeIdentityNoConflict:             localized("machine.identity.no_conflict"),
	store.OperatorCodeIdentityHintInvalid:            localized("machine.identity.invalid_choice"),
	store.OperatorCodeBadDisplayName:                 localized("action.refusal.display_name"),
	store.OperatorCodeBadTTL:                         localized("action.refusal.preview_stale"),
	store.OperatorCodePreviewStale:                   localized("action.refusal.preview_stale"),
	store.OperatorCodePreconditionFailed:             localized("action.refusal.preview_stale"),
	store.OperatorCodePreviewRequired:                localized("action.refusal.incomplete"),
	store.OperatorCodeIdempotencyKeyRequired:         localized("action.refusal.incomplete"),
	store.OperatorCodeRequestDigestRequired:          localized("action.refusal.incomplete"),
	store.OperatorCodeIdempotencyConflict:            localized("action.refusal.idempotency_conflict"),
	store.OperatorCodeReasonRequired:                 localized("action.refusal.reason"),
	store.OperatorCodeEnrollmentLimitReached:         localized("action.refusal.limit_reached"),
	store.OperatorCodeEnrollmentLimitInvalid:         localized("action.refusal.limit_invalid", operator.MaxEnrollmentLimitMachines),
	store.OperatorCodeEnrollmentLimitPreviewStale:    localized("action.refusal.limit_changed"),
	store.OperatorCodeMachineNotFound:                localized("action.refusal.machine_not_found"),
	store.OperatorCodeEnrollTokenNotPending:          localized("action.refusal.no_pending_ticket"),
	store.OperatorCodePreconditionRequired:           localized("action.refusal.incomplete"),
	store.OperatorCodeConfirmationMismatch:           localized("action.refusal.confirmation_mismatch"),
	store.OperatorCodeDeploymentPreviewStale:         localized("action.refusal.preview_stale"),
	store.OperatorCodeDeploymentPreconditionFailed:   localized("deployment.refusal.changed"),
	store.OperatorCodeDeploymentContinueRefused:      localized("deployment.blocker.failed_batch_requires_explicit_skip"),
	store.OperatorCodeDeploymentNotFound:             localized("deployment.refusal.not_found"),
	store.OperatorCodeDeploymentNotPaused:            localized("deployment.refusal.not_paused"),
	store.OperatorCodeDeploymentNotRunning:           localized("deployment.refusal.not_running"),
	store.OperatorCodeDeploymentActiveJobs:           localized("deployment.refusal.active_jobs"),
	store.OperatorCodeDeploymentNoRetryTargets:       localized("deployment.blocker.no_terminal_failure_targets"),
	store.OperatorCodeDeploymentNoIncludedTargets:    localized("deployment.refusal.no_targets"),
	store.OperatorCodeDeploymentPromotionBlocked:     localized("deployment.refusal.promotion_blocked"),
	store.OperatorCodeDeploymentConfirmationMismatch: localized("action.refusal.confirmation_mismatch"),
	store.OperatorCodeRingPaused:                     localized("deployment.refusal.ring_paused"),
	store.OperatorCodeDeploymentExpediteNotNeeded:    localized("deployment.refusal.expedite_not_needed"),
	store.OperatorCodeUpdateRingAlreadyPaused:        localized("update_ring.blocker.ring_already_paused"),
	store.OperatorCodeUpdateRingSoakUnchanged:        localized("update_ring.blocker.soak_unchanged"),
	store.OperatorCodeUpdateRingNotPaused:            localized("update_ring.blocker.ring_not_paused"),
	store.OperatorCodeUpdateRingPreviewStale:         localized("action.refusal.preview_stale"),
	store.OperatorCodeVerifierInvalid:                localized("verifiers.refusal.invalid"),
	store.OperatorCodeVerifierDomainInvalid:          localized("verifiers.refusal.domain"),
	store.OperatorCodeVerifierNameTaken:              localized("verifiers.refusal.name_taken"),
	store.OperatorCodeVerifierNotFound:               localized("verifiers.refusal.not_found"),
	store.OperatorCodeVerifierAlreadyRevoked:         localized("verifiers.refusal.already_revoked"),
	store.OperatorCodeVerifierPreviewStale:           localized("action.refusal.preview_stale"),

	// Diagnostics and other job-creating flows.
	store.OperatorCodeBadDiagnosticTimeout: localized("jobs.diagnostics.refusal.timeout_range",
		store.OperatorDiagnosticNoopMinTimeoutSeconds, store.OperatorDiagnosticNoopMaxTimeoutSeconds),
	store.OperatorCodeDiagnosticPreviewStale: localized("action.refusal.preview_stale"),
	store.OperatorCodeBadDeviceSyncTimeout: localized("jobs.diagnostics.refusal.timeout_range",
		model.DeviceSyncMinTimeoutSeconds, model.DeviceSyncMaxTimeoutSeconds),
	store.OperatorCodeDeviceSyncPreviewStale:          localized("action.refusal.preview_stale"),
	store.OperatorCodeDeviceSyncCapabilityUnconfirmed: localized("machine.device_sync.blocker.capability"),
	store.OperatorCodeBadCollectDiagnosticsTimeout: localized("jobs.diagnostics.refusal.timeout_range",
		model.CollectDiagnosticsMinTimeoutSeconds, model.CollectDiagnosticsMaxTimeoutSeconds),
	store.OperatorCodeCollectDiagnosticsPreviewStale:          localized("action.refusal.preview_stale"),
	store.OperatorCodeCollectDiagnosticsCapabilityUnconfirmed: localized("machine.collect_diagnostics.blocker.capability"),
	store.OperatorCodeAgentExecutionUnknown:                   localized("jobs.diagnostics.blocker.execution_unknown"),
	store.OperatorCodeAgentExecutionDisabled:                  localized("jobs.diagnostics.blocker.execution_disabled"),

	"MACHINE_MONITOR_ONLY":                                 localized("flows.refusal.monitor_only"),
	store.OperatorCodeMachineRetired:                       localized("flows.refusal.machine_retired"),
	store.OperatorCodeNeverObserved:                        localized("flows.refusal.never_observed"),
	store.OperatorCodeMachineActiveJob:                     localized("flows.refusal.active_job"),
	store.OperatorCodeLifecycleRevisionLimit:               localized("flows.refusal.lifecycle_revision"),
	store.OperatorCodeBadLifecycle:                         localized("store.refusal.bad_lifecycle"),
	store.OperatorCodeBadChannel:                           localized("store.refusal.bad_channel"),
	store.OperatorCodeBadAssignedUser:                      localized("store.refusal.bad_assigned_user"),
	store.OperatorCodeMachineRenameInvalid:                 localized("flows.refusal.rename_invalid"),
	store.OperatorCodeMachineRenameUnchanged:               localized("flows.refusal.rename_unchanged"),
	store.OperatorCodeMachineRenameNameTaken:               localized("flows.refusal.rename_taken"),
	store.OperatorCodeMachineRenamePreviewRequired:         localized("action.refusal.incomplete"),
	store.OperatorCodeMachineRenamePreviewStale:            localized("action.refusal.preview_stale"),
	store.OperatorCodeMachineRenameConfirmationMismatch:    localized("action.refusal.confirmation_mismatch"),
	store.OperatorCodeMachineNotesInvalid:                  localized("flows.refusal.notes_invalid"),
	store.OperatorCodeMachineNotesUnchanged:                localized("flows.refusal.notes_unchanged"),
	store.OperatorCodeMachineNotesPreviewRequired:          localized("action.refusal.incomplete"),
	store.OperatorCodeMachineNotesPreviewStale:             localized("action.refusal.preview_stale"),
	store.OperatorCodeMachineNotesConfirmationMismatch:     localized("action.refusal.confirmation_mismatch"),
	store.OperatorCodeTailnetPeerInvalid:                   localized("flows.refusal.tailnet_invalid"),
	store.OperatorCodeTailnetPeerNotFound:                  localized("flows.refusal.tailnet_peer_not_found"),
	store.OperatorCodeTailnetPeerPreviewStale:              localized("action.refusal.preview_stale"),
	store.OperatorCodeTailnetSourceUnavailable:             localized("flows.refusal.tailnet_unavailable"),
	store.OperatorCodeAssignedUserNotInRoster:              localized("flows.refusal.user_not_in_roster"),
	store.OperatorCodeVerificationAssignmentJobNotFound:    localized("flows.refusal.job_not_found"),
	store.OperatorCodeVerificationAssignmentDomainConflict: localized("flows.refusal.domain_conflict"),
	store.OperatorCodeVerificationAssignmentPreviewStale:   localized("action.refusal.preview_stale"),
	store.OperatorCodeCompliancePolicyNotFound:             localized("operator.refusal.compliance_policy_not_found"),
	store.OperatorCodeSettingPolicyNotFound:                localized("operator.refusal.setting_policy_not_found"),

	// Configuration and compliance policies.
	store.OperatorCodeSettingPolicyConflict:    localized("refusal.configuration_conflict"),
	store.OperatorCodeSettingPreviewStale:      localized("action.refusal.preview_stale"),
	store.OperatorCodeSettingScopeInvalid:      localized("refusal.policy_scope"),
	store.OperatorCodeCompliancePolicyConflict: localized("refusal.compliance_conflict"),
	store.OperatorCodeCompliancePreviewStale:   localized("action.refusal.preview_stale"),
	store.OperatorCodeComplianceScopeInvalid:   localized("refusal.policy_scope"),

	// Catalog packages, machine profiles and profile assignments.
	store.OperatorCodeCatalogManifestInvalid:             localized("refusal.package_invalid"),
	store.OperatorCodeCatalogAdapterUnsupported:          localized("refusal.package_adapter"),
	store.OperatorCodeCatalogArtifactUnavailable:         localized("refusal.package_artifact_unavailable"),
	store.OperatorCodeCatalogArtifactMismatch:            localized("refusal.package_artifact_mismatch"),
	store.OperatorCodeCatalogManifestConflict:            localized("refusal.package_version_taken"),
	store.OperatorCodeCatalogCapacity:                    localized("refusal.package_catalog_full"),
	store.OperatorCodeCatalogPreviewStale:                localized("action.refusal.preview_stale"),
	store.OperatorCodeCatalogConfirmationMismatch:        localized("refusal.package_confirmation"),
	store.OperatorCodeCatalogDependencyInvalid:           localized("refusal.package_node_runtime"),
	store.OperatorCodeMachineProfileInvalid:              localized("refusal.profile_invalid"),
	store.OperatorCodeMachineProfileUnresolvable:         localized("refusal.profile_unresolvable"),
	store.OperatorCodeMachineProfileConflict:             localized("refusal.profile_revision_taken"),
	store.OperatorCodeMachineProfileCapacity:             localized("refusal.profile_catalog_full"),
	store.OperatorCodeMachineProfilePreviewStale:         localized("action.refusal.preview_stale"),
	store.OperatorCodeMachineProfileConfirmationMismatch: localized("refusal.profile_confirmation"),
	store.OperatorCodeMachineProfileNotFound:             localized("refusal.profile_not_found"),
	store.OperatorCodeProfileAssignmentInvalid:           localized("refusal.assignment_invalid"),
	store.OperatorCodeProfileAssignmentPreviewStale:      localized("action.refusal.preview_stale"),
	store.OperatorCodeMachinePlatformUnknown:             localized("refusal.platform_unknown"),
	store.OperatorCodeMachinePlatformUnsupported:         localized("refusal.platform_unsupported"),
	store.OperatorCodeOpenClawLaunchdUnconfirmed:         localized("refusal.openclaw_launchd_unconfirmed"),
	store.OperatorCodeOpenClawScheduledTaskUnconfirmed:   localized("refusal.openclaw_scheduled_task_unconfirmed"),
}

// operatorRefusal is an operator service error as catalog text. For a
// refusal the catalog has no sentence for, an English page shows the
// operator's own sentence when it is English and names the code otherwise,
// and a Traditional Chinese page shows the operator's sentence. A replayed
// refusal first says that the Hub repeated its original answer.
func operatorRefusal(err error) []displayText {
	if store.IsBusy(err) {
		return []displayText{localized("action.refusal.busy")}
	}
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) {
		return []displayText{localized("action.refusal.internal")}
	}
	var detail displayText = localized("action.refusal.other", rejection.Code)
	if text, ok := operatorRefusalTexts[rejection.Code]; ok {
		detail = text
	} else if strings.IndexFunc(rejection.Detail, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		detail = chineseSourceText{rejection.Detail, localized("action.refusal.other", rejection.Code)}
	} else if rejection.Detail != "" {
		detail = englishSourceText{rejection.Detail, localized("action.refusal.other", rejection.Code)}
	}
	if rejection.Replayed {
		return []displayText{localized("action.refusal.replayed"), detail}
	}
	return []displayText{detail}
}

// englishSourceText is a sentence the Hub wrote in English, such as a disk
// operation's own reason. English pages show the sentence; Traditional
// Chinese pages show the catalog stand-in, so each page stays in one
// language.
type englishSourceText struct {
	sentence string
	standIn  displayText
}

func (t englishSourceText) render(locale navigationLocale) (string, error) {
	if locale != navigationLocaleTraditionalChinese {
		return t.sentence, nil
	}
	return t.standIn.render(locale)
}

// publicURLRefusalText says which Hub URL agents refuse and what to set.
func publicURLRefusalText(err error) localizedText {
	var refusal *agenthub.PublicURLRefusal
	switch {
	case !errors.As(err, &refusal):
		return localized("action.refusal.internal")
	case refusal.LoopbackPublicURL != "":
		return localized("enrollment.unavailable.loopback", refusal.PublicURL, refusal.LoopbackPublicURL, refusal.LoopbackListen)
	default:
		return localized("enrollment.unavailable.https", refusal.PublicURL)
	}
}
