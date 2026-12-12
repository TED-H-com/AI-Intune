package store

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// Rows written before the Store's sentences were English must still replay.
// Each test lets the Store write a row, rewrites it to exactly what the
// earlier Store wrote, and replays it.

// rewriteRejectionRows turns the receipt and the original audit row of one
// rejected request into the earlier wording.
func rewriteRejectionRows(t *testing.T, st *Store, key, receiptDetail, auditDetail string) {
	t.Helper()
	if _, err := st.DB().Exec(`UPDATE operator_idempotency SET error_detail=? WHERE idempotency_key=?`,
		receiptDetail, key); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE audit_log SET detail=? WHERE idempotency_key=? AND outcome='failed'`,
		auditDetail, key); err != nil {
		t.Fatal(err)
	}
}

func wantReplayedRejection(t *testing.T, err, sentinel error, detail string) {
	t.Helper()
	var rejection *OperatorRequestError
	if !errors.Is(err, sentinel) || !errors.As(err, &rejection) || !rejection.Replayed || rejection.Detail != detail {
		t.Fatalf("replay err=%v rejection=%+v, want replayed %v with %q", err, rejection, sentinel, detail)
	}
}

func TestOperatorDeviceSyncReplaysRejectionWrittenInChinese(t *testing.T) {
	for _, tc := range []struct {
		name, receipt, audit string
		replays              bool
	}{
		{"earlier wording", "agent 工作單執行未啟用；將 jobs_enabled 設為 true 並重新啟動 clawctl-agent",
			"operator device sync rejection code=AGENT_EXECUTION_DISABLED；agent 工作單執行未啟用；將 jobs_enabled 設為 true 並重新啟動 clawctl-agent", true},
		{"another code's sentence", "reason 不可省略或只含空白",
			"operator device sync rejection code=AGENT_EXECUTION_DISABLED；reason 不可省略或只含空白", false},
		{"earlier sentence, current separator", "agent 工作單執行未啟用；將 jobs_enabled 設為 true 並重新啟動 clawctl-agent",
			"operator device sync rejection code=AGENT_EXECUTION_DISABLED; agent 工作單執行未啟用；將 jobs_enabled 設為 true 並重新啟動 clawctl-agent", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, machineID, now := deviceSyncFixture(t)
			disabled := false
			checkin := healthyCheckin(now.Add(-30 * time.Second))
			checkin.JobsEnabled, checkin.DeviceSyncV1 = &disabled, true
			if err := st.RecordCheckin(machineID, checkin, now.Add(-30*time.Second)); err != nil {
				t.Fatal(err)
			}
			preview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
			if err != nil {
				t.Fatal(err)
			}
			req := deviceSyncRequest(machineID, preview, "device-sync-chinese-row")
			if _, err := st.ApplyOperatorDeviceSync(req); !errors.Is(err, ErrAgentExecutionDisabled) {
				t.Fatalf("first rejection err=%v", err)
			}
			rewriteRejectionRows(t, st, req.IdempotencyKey, tc.receipt, tc.audit)
			_, err = st.ApplyOperatorDeviceSync(req)
			if !tc.replays {
				if err == nil || !strings.Contains(err.Error(), "idempotency cache invalid") {
					t.Fatalf("mismatched row replayed: err=%v", err)
				}
				return
			}
			wantReplayedRejection(t, err, ErrAgentExecutionDisabled, "The original request's agent did not run jobs.")
		})
	}
}

func TestOperatorDiagnosticNoopReplaysRejectionWrittenInChinese(t *testing.T) {
	st, machineID, _ := diagnosticNoopFixture(t)
	preview, err := st.PreviewOperatorDiagnosticNoop(machineID, 60)
	if err != nil {
		t.Fatal(err)
	}
	req := diagnosticNoopRequest(machineID, preview)
	req.Reason = ""
	if _, err := st.ApplyOperatorDiagnosticNoop(req); !errors.Is(err, ErrReasonRequired) {
		t.Fatalf("first rejection err=%v", err)
	}
	rewriteRejectionRows(t, st, req.IdempotencyKey, "reason 不可省略或只含空白",
		"operator diagnostic noop rejection code=REASON_REQUIRED；reason 不可省略或只含空白")
	_, err = st.ApplyOperatorDiagnosticNoop(req)
	wantReplayedRejection(t, err, ErrReasonRequired, "The original request had no reason.")
}

func TestOperatorMachineLifecycleReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		st, machineID, _, _, _ := newOperatorLifecycleFixture(t, "lifecycle-chinese-rejection")
		revision := int64(0)
		preview, err := st.PreviewOperatorMachineLifecycle(OperatorMachineLifecyclePreviewRequest{
			MachineID: machineID, DesiredState: MachineLifecycleRetired, ExpectedRevision: &revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := operatorLifecycleRequest(machineID, preview, "lifecycle-chinese-rejection")
		req.ConfirmDisplayName = "wrong"
		if _, err := st.ApplyOperatorMachineLifecycle(req); !errors.Is(err, ErrConfirmationMismatch) {
			t.Fatalf("first rejection err=%v", err)
		}
		rewriteRejectionRows(t, st, req.IdempotencyKey, "confirm_display_name 必須與目前顯示名稱逐字相同",
			"operator machine lifecycle rejection code=CONFIRMATION_MISMATCH；confirm_display_name 必須與目前顯示名稱逐字相同")
		_, err = st.ApplyOperatorMachineLifecycle(req)
		wantReplayedRejection(t, err, ErrConfirmationMismatch, "confirm_display_name must match the current display name exactly.")
	})
	t.Run("success", func(t *testing.T) {
		st, machineID, _, _, _ := newOperatorLifecycleFixture(t, "lifecycle-chinese-success")
		revision := int64(0)
		preview, err := st.PreviewOperatorMachineLifecycle(OperatorMachineLifecyclePreviewRequest{
			MachineID: machineID, DesiredState: MachineLifecycleRetired, ExpectedRevision: &revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := operatorLifecycleRequest(machineID, preview, "lifecycle-chinese-success")
		if _, err := st.ApplyOperatorMachineLifecycle(req); err != nil {
			t.Fatal(err)
		}
		var detail string
		if err := st.DB().QueryRow(`SELECT detail FROM audit_log WHERE idempotency_key=? AND outcome='ok'`,
			req.IdempotencyKey).Scan(&detail); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(detail, "machine lifecycle active→retired; changed=true ") {
			t.Fatalf("success line=%q", detail)
		}
		earlier := strings.Replace(detail, "; changed=", "；changed=", 1)
		if _, err := st.DB().Exec(`UPDATE audit_log SET detail=? WHERE idempotency_key=? AND outcome='ok'`,
			earlier, req.IdempotencyKey); err != nil {
			t.Fatal(err)
		}
		replay, err := st.ApplyOperatorMachineLifecycle(req)
		if err != nil || !replay.Replayed || replay.State != MachineLifecycleRetired {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

// operatorCodeValues lists the value of every OperatorCode constant in the
// package, read from the source so a new code is covered without a list.
func operatorCodeValues(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				values := spec.(*ast.ValueSpec)
				for i, ident := range values.Names {
					if !strings.HasPrefix(ident.Name, "OperatorCode") || i >= len(values.Values) {
						continue
					}
					if literal, ok := values.Values[i].(*ast.BasicLit); ok && literal.Kind == token.STRING {
						value, err := strconv.Unquote(literal.Value)
						if err != nil {
							t.Fatal(err)
						}
						codes = append(codes, value)
					}
				}
			}
		}
	}
	if len(codes) == 0 {
		t.Fatal("no OperatorCode constants found")
	}
	return codes
}

// The families below keep the bare sentence in the idempotency receipt and
// compare it on replay, so each sentence they write needs its earlier form,
// and a legacy entry whose key no longer matches a sentence would let old
// rows fail without a word.
func TestLegacyTextCoversEverySentenceThatIsCompared(t *testing.T) {
	families := map[string]func(string) (string, bool){
		"device sync":        canonicalOperatorDeviceSyncRejectionDetail,
		"diagnostic noop":    canonicalOperatorDiagnosticNoopRejectionDetail,
		"machine lifecycle":  canonicalOperatorMachineLifecycleRejectionDetail,
		"enrollment limit":   canonicalEnrollmentLimitRejectionDetail,
		"retention cleanup":  canonicalOperatorRetentionRejectionDetail,
		"restore drill":      restoreDrillRejectionDetail,
		"artifact fetch":     canonicalOperatorArtifactFetchRejectionDetail,
		"deployment":         canonicalOperatorDeploymentRejectionDetail,
		"profile assignment": storedOperatorProfileAssignmentRejectionDetail,
		"catalog manifest":   canonicalOperatorCatalogManifestRejectionDetail,
		"machine profile":    canonicalOperatorMachineProfileRejectionDetail,
	}
	written := make(map[string]bool)
	check := func(family, code, sentence string) {
		written[sentence] = true
		legacy, ok := legacyText[sentence]
		if !ok {
			t.Errorf("%s %s: %q has no earlier form in legacyText", family, code, sentence)
			return
		}
		if legacy == sentence && !containsChineseText(sentence) {
			return // already English then; only the separator was fullwidth
		}
		if !containsChineseText(legacy) || containsChineseText(sentence) {
			t.Errorf("%s %s: legacyText[%q] = %q, want an English key and the earlier Chinese sentence",
				family, code, sentence, legacy)
		}
	}
	for family, canonical := range families {
		for _, code := range operatorCodeValues(t) {
			if sentence, ok := canonical(code); ok {
				check(family, code, sentence)
			}
		}
	}
	if sentence, ok := storedOperatorProfileAssignmentRejectionDetail(historicalProfileReplacementCode); ok {
		check("profile assignment", historicalProfileReplacementCode, sentence)
	}
	for code, sentences := range tailnetPeerIgnoreRejections {
		for _, sentence := range sentences {
			check("tailnet peer ignore", code, sentence)
		}
	}
	for sentence := range legacyText {
		if !written[sentence] {
			t.Errorf("legacyText key %q is not a sentence any compared family writes", sentence)
		}
	}
}

// rewriteEvidenceRows turns a rejection kept as evidence (prefix, code,
// sentence) in both the receipt and the original audit row into the earlier
// form, which joined the code and the sentence with a fullwidth semicolon.
func rewriteEvidenceRows(t *testing.T, st *Store, key, prefix, code, earlierSentence string) {
	t.Helper()
	earlier := prefix + code + legacyCodeSeparator + earlierSentence
	rewriteRejectionRows(t, st, key, earlier, earlier)
}

// rewriteSuccessLine swaps the separators of a stored success audit line back
// to the ones the earlier Store wrote.
func rewriteSuccessLine(t *testing.T, st *Store, key, separator, earlierSeparator string) {
	t.Helper()
	var detail string
	if err := st.DB().QueryRow(`SELECT detail FROM audit_log WHERE idempotency_key=? AND outcome='ok'`,
		key).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, separator) || containsChineseText(detail) {
		t.Fatalf("success line %q does not use %q", detail, separator)
	}
	if _, err := st.DB().Exec(`UPDATE audit_log SET detail=? WHERE idempotency_key=? AND outcome='ok'`,
		strings.ReplaceAll(detail, separator, earlierSeparator), key); err != nil {
		t.Fatal(err)
	}
}

func wantReplayedCode(t *testing.T, err error, code, detail string) {
	t.Helper()
	var rejection *OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != code || !rejection.Replayed || rejection.Detail != detail {
		t.Fatalf("replay err=%v rejection=%+v, want replayed %s with %q", err, rejection, code, detail)
	}
}

func TestEnrollmentLimitReplaysRejectionWrittenInChinese(t *testing.T) {
	for _, tc := range []struct {
		name, receipt string
		replays       bool
	}{
		{"earlier wording", "上限 revision 已變更；請重新預覽", true},
		{"another code's sentence", "上限已經被別人改過；請重新預覽", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := enrollmentLimitTestStore(t, 1)
			stale, err := st.PreviewOperatorEnrollmentLimit(true, 9)
			if err != nil {
				t.Fatal(err)
			}
			setEnrollmentLimit(t, st, "k-first", true, 4)
			req := OperatorEnrollmentLimitRequest{
				Set: true, MaxMachines: 9, Reason: "stale",
				ExpectedRevision: stale.Current.Revision, PreviewDigest: stale.PreviewDigest,
				IdempotencyKey: "k-stale-chinese", RequestDigest: "sha256:k-stale-chinese", UpdatedBy: "tailscale-user:1",
				Audit: AuditEntry{SourceAddr: "100.64.0.10"},
			}
			if _, err := st.ApplyOperatorEnrollmentLimit(req); !isOperatorCode(err, OperatorCodePreconditionFailed) {
				t.Fatalf("first rejection err=%v", err)
			}
			if _, err := st.DB().Exec(`UPDATE operator_idempotency SET error_detail=? WHERE idempotency_key=?`,
				tc.receipt, req.IdempotencyKey); err != nil {
				t.Fatal(err)
			}
			_, err = st.ApplyOperatorEnrollmentLimit(req)
			if !tc.replays {
				if err == nil || !strings.Contains(err.Error(), "idempotency cache invalid") {
					t.Fatalf("mismatched row replayed: err=%v", err)
				}
				return
			}
			wantReplayedCode(t, err, OperatorCodePreconditionFailed,
				"The limit revision changed. Reload the limit, then preview again.")
		})
	}
}

func TestOperatorEnrollTokenReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		st := newOperatorEnrollTestStore(t)
		req := OperatorEnrollTokenCreateRequest{
			DisplayName: "onode-chinese", TTLSeconds: 3600,
			IdempotencyKey: "enroll-chinese-rejection", RequestDigest: "sha256:enroll-chinese-rejection",
			Audit: AuditEntry{SourceAddr: "100.64.0.11"},
		}
		if _, err := st.ApplyOperatorEnrollToken(req); !errors.Is(err, ErrPreviewRequired) {
			t.Fatalf("first rejection err=%v", err)
		}
		rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorEnrollTokenRejectionEvidencePrefix,
			OperatorCodePreviewRequired, "preview_digest 不可省略；請先重新預覽")
		_, err := st.ApplyOperatorEnrollToken(req)
		wantReplayedCode(t, err, OperatorCodePreviewRequired, "The original request had no preview_digest.")
	})
	t.Run("success", func(t *testing.T) {
		st := newOperatorEnrollTestStore(t)
		preview, err := st.PreviewOperatorEnrollToken("onode-chinese-ok", 3600)
		if err != nil {
			t.Fatal(err)
		}
		req := operatorEnrollTestRequest(preview)
		if _, err := st.ApplyOperatorEnrollToken(req); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, ", ", legacyFieldSeparator)
		replay, err := st.ApplyOperatorEnrollToken(req)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorEnrollTokenRevocationReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		st, machineID, _ := newOperatorRevocationFixture(t, "revoke-chinese-rejection")
		preview, err := st.PreviewOperatorEnrollTokenRevocation(machineID)
		if err != nil {
			t.Fatal(err)
		}
		req := operatorRevocationRequest(machineID, preview)
		req.PreviewDigest = ""
		if _, err := st.ApplyOperatorEnrollTokenRevocation(req); !errors.Is(err, ErrPreviewRequired) {
			t.Fatalf("first rejection err=%v", err)
		}
		rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorEnrollTokenRevocationRejectPrefix,
			OperatorCodePreviewRequired, "preview_digest 不可省略；請先重新預覽")
		_, err = st.ApplyOperatorEnrollTokenRevocation(req)
		historical, _ := historicalOperatorEnrollTokenRevocationRejectionDetail(OperatorCodePreviewRequired)
		wantReplayedCode(t, err, OperatorCodePreviewRequired, historical)
	})
	t.Run("success", func(t *testing.T) {
		st, machineID, _ := newOperatorRevocationFixture(t, "revoke-chinese-success")
		preview, err := st.PreviewOperatorEnrollTokenRevocation(machineID)
		if err != nil {
			t.Fatal(err)
		}
		req := operatorRevocationRequest(machineID, preview)
		if _, err := st.ApplyOperatorEnrollTokenRevocation(req); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, "; ", legacyCodeSeparator)
		replay, err := st.ApplyOperatorEnrollTokenRevocation(req)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorVerifierReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		st := newOperatorVerifierTestStore(t)
		req := operatorVerifierCreateRequest(operatorVerifierPreviewFor(t, st), "verifier-chinese-rejection")
		req.PreviewDigest = ""
		if _, err := st.ApplyOperatorVerifier(req); !isOperatorCode(err, OperatorCodePreviewRequired) {
			t.Fatalf("first rejection err=%v", err)
		}
		rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorVerifierRejectionEvidencePrefix,
			OperatorCodePreviewRequired, "preview_digest 不可省略；請先重新預覽")
		_, err := st.ApplyOperatorVerifier(req)
		historical, _ := historicalOperatorVerifierRejectionDetail(OperatorCodePreviewRequired)
		wantReplayedCode(t, err, OperatorCodePreviewRequired, historical)
	})
	t.Run("success", func(t *testing.T) {
		st := newOperatorVerifierTestStore(t)
		req := operatorVerifierCreateRequest(operatorVerifierPreviewFor(t, st), "verifier-chinese-success")
		if _, err := st.ApplyOperatorVerifier(req); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, ", ", legacyFieldSeparator)
		replay, err := st.ApplyOperatorVerifier(req)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorVerifierRevocationReplaysRowsWrittenInChinese(t *testing.T) {
	revocation := func(t *testing.T, key string) (*Store, OperatorVerifierRevocationRequest) {
		t.Helper()
		st := newOperatorVerifierTestStore(t)
		created, err := st.ApplyOperatorVerifier(operatorVerifierCreateRequest(
			operatorVerifierPreviewFor(t, st), key+"-create"))
		if err != nil {
			t.Fatal(err)
		}
		preview, err := st.PreviewOperatorVerifierRevocation(created.VerifierID)
		if err != nil {
			t.Fatal(err)
		}
		revision := preview.Revision
		return st, OperatorVerifierRevocationRequest{
			VerifierID: created.VerifierID, ExpectedRevision: &revision,
			ConfirmDisplayName: preview.DisplayName, PreviewDigest: preview.PreviewDigest,
			Reason: "rotating the peer credential", IdempotencyKey: key, RequestDigest: "sha256:" + key,
			Audit: AuditEntry{SourceAddr: "100.64.0.10", AuthSubject: "tailscale-user:1",
				AuthCapability: "example.com/cap/clawctl-admin", SourceKind: "operator-api"},
		}
	}
	t.Run("rejection", func(t *testing.T) {
		st, req := revocation(t, "verifier-revoke-chinese-rejection")
		req.PreviewDigest = ""
		if _, err := st.ApplyOperatorVerifierRevocation(req); !isOperatorCode(err, OperatorCodePreviewRequired) {
			t.Fatalf("first rejection err=%v", err)
		}
		rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorVerifierRevokeRejectPrefix,
			OperatorCodePreviewRequired, "preview_digest 不可省略；請先重新預覽")
		_, err := st.ApplyOperatorVerifierRevocation(req)
		wantReplayedCode(t, err, OperatorCodePreviewRequired, "The original request had no preview_digest.")
	})
	t.Run("success", func(t *testing.T) {
		st, req := revocation(t, "verifier-revoke-chinese-success")
		if _, err := st.ApplyOperatorVerifierRevocation(req); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, ", ", legacyFieldSeparator)
		replay, err := st.ApplyOperatorVerifierRevocation(req)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorVerificationAssignmentReplaysRejectionWrittenInChinese(t *testing.T) {
	s, _ := assignmentTestStore(t)
	registerDeployMachine(t, s, "cnode")
	registerDeployMachine(t, s, "onode")
	jobID := newJobForDeployTestOnMachine(t, s, "cnode")
	verifier, _, err := s.RegisterVerifier(VerifierKindFleetPeerAgent, "onode-peer", "onode", "")
	if err != nil {
		t.Fatal(err)
	}
	req := OperatorVerificationAssignmentRequest{
		VerifierID: verifier.VerifierID, JobID: jobID, ConfirmVerifierName: verifier.DisplayName,
		Reason: "replay", AssignedBy: "tailscale-user:1",
		IdempotencyKey: "assignment-chinese-rejection", RequestDigest: "sha256:assignment-chinese-rejection",
	}
	if _, err := s.ApplyOperatorVerificationAssignment(req); !isOperatorCode(err, OperatorCodePreviewRequired) {
		t.Fatalf("first rejection err=%v", err)
	}
	rewriteEvidenceRows(t, s, req.IdempotencyKey, operatorVerificationAssignmentRejectionEvidencePrefix,
		OperatorCodePreviewRequired, "preview_digest 不可省略；請先重新預覽")
	_, err = s.ApplyOperatorVerificationAssignment(req)
	wantReplayedCode(t, err, OperatorCodePreviewRequired, "The original request had no preview_digest.")
}

func TestAuditReadsClassifyMarkersWrittenInChinese(t *testing.T) {
	st := newTestStore(t)
	for _, entry := range []AuditEntry{
		{Action: AuditMachineChannel, Subject: "replayed", SourceAddr: "100.64.0.7",
			Detail: OperatorIdempotencyReplayPrefix + "the state and revision were not changed again"},
		{Action: AuditMachineChannel, Subject: "refused", SourceAddr: "100.64.0.7",
			Detail: OperatorTransportRejectionPrefix + "BAD_REQUEST: body is not JSON"},
		{Action: AuditMachineChannel, Subject: "decided"},
	} {
		if err := st.RecordAudit(entry); err != nil {
			t.Fatal(err)
		}
	}
	for subject, row := range map[string][2]string{
		"replayed": {"idempotency replay；沒有再次改 state 或 revision", "100.64.0.7"},
		"refused":  {"operator transport rejection；BAD_REQUEST: body is not JSON", "100.64.0.7"},
		"decided":  {"", "(呼叫端沒有傳來源位址)"},
	} {
		if _, err := st.DB().Exec(`UPDATE audit_log SET detail=NULLIF(?,''),source_addr=? WHERE subject=?`,
			row[0], row[1], subject); err != nil {
			t.Fatal(err)
		}
	}
	page, err := st.ListAuditReads(AuditReadFilter{Limit: 10})
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	for _, item := range page.Items {
		replay, refused, missing := item.IsOperatorReplay(), item.IsOperatorTransportRejection(),
			IsAuditMissingSourceAddr(item.SourceAddr)
		if replay != (item.Subject == "replayed") || refused != (item.Subject == "refused") ||
			missing != (item.Subject == "decided") {
			t.Errorf("%s: replay=%v transport rejection=%v missing source=%v", item.Subject, replay, refused, missing)
		}
	}
}

func TestOperatorDeviceSyncReplaysAuditWrittenWithChineseMarkers(t *testing.T) {
	st, machineID, _ := deviceSyncFixture(t)
	preview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	req := deviceSyncRequest(machineID, preview, "device-sync-chinese-markers")
	req.Audit.SourceAddr = ""
	req.Audit.UserAgent = "Mozilla/5.0 " + strings.Repeat("(extension) ", 30)
	original, err := st.ApplyOperatorDeviceSync(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE audit_log SET source_addr=?,user_agent=? WHERE idempotency_key=?`,
		"(呼叫端沒有傳來源位址)", req.Audit.UserAgent[:200]+"…（已截斷）", req.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	replay, err := st.ApplyOperatorDeviceSync(req)
	if err != nil || !replay.Replayed || replay.JobID != original.JobID {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestTailnetPeerIgnoreReplaysARejectionWrittenInChinese(t *testing.T) {
	st := newTestStore(t)
	now := time.Date(2026, 9, 10, 18, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }
	req := tailnetIgnoreStoreRequest(now)
	req.ExpectedRevision = 7
	req.IdempotencyKey = "tailnet-chinese-rejection"
	if _, err := st.ApplyOperatorTailnetPeerIgnore(req); err == nil {
		t.Fatal("a stale revision was accepted")
	}
	const earlier = "忽略規則 revision 已變更；請重新預覽"
	if _, err := st.db.Exec(`UPDATE operator_idempotency SET error_detail=? WHERE idempotency_key=?`,
		earlier, req.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE audit_log SET detail=? WHERE idempotency_key=?`,
		earlier, req.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	_, err := st.ApplyOperatorTailnetPeerIgnore(req)
	var rejection *OperatorRequestError
	if !errors.As(err, &rejection) || !rejection.Replayed || rejection.Code != OperatorCodePreconditionFailed ||
		rejection.Detail != earlier {
		t.Fatalf("replay rejection=%#v err=%v", rejection, err)
	}
}

func TestRetentionReplaysARejectionWrittenInChinese(t *testing.T) {
	st, now, preview := retentionFixture(t)
	if _, err := st.Prune(now, DefaultRetention(), false); err != nil {
		t.Fatal(err)
	}
	req := retentionApplyRequest(preview)
	req.IdempotencyKey = "retention-chinese-rejection"
	req.RequestDigest = OperatorPruneSemanticDigest(req)
	if _, err := st.ApplyOperatorPrune(req); err == nil {
		t.Fatal("a stale retention revision was accepted")
	}
	const earlier = "retention revision 已變更；請重新預覽"
	for _, table := range []string{"operator_idempotency SET error_detail", "audit_log SET detail"} {
		if _, err := st.db.Exec(`UPDATE `+table+`=? WHERE idempotency_key=?`, earlier, req.IdempotencyKey); err != nil {
			t.Fatal(err)
		}
	}
	_, err := st.ApplyOperatorPrune(req)
	var rejection *OperatorRequestError
	if !errors.As(err, &rejection) || !rejection.Replayed || rejection.Code != OperatorCodePreconditionFailed {
		t.Fatalf("replay rejection=%#v err=%v", rejection, err)
	}
}

func TestRestoreDrillReplaysRowsWrittenInChinese(t *testing.T) {
	st := newTestStore(t)
	st.nowFn = func() time.Time { return time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC) }
	first := restoreDrillTestRequest("restore-drill-chinese-1", "d")
	created, err := st.ApplyOperatorRestoreDrill(first)
	if err != nil {
		t.Fatal(err)
	}
	earlierSuccess := "queued operation_id=" + created.Operation.OperationID + "，backup=" +
		first.Prepared.Backup.Name + "，sha256=" + first.Prepared.Backup.SHA256
	if _, err := st.db.Exec(`UPDATE audit_log SET detail=? WHERE idempotency_key=?`,
		earlierSuccess, first.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	if replay, err := st.ApplyOperatorRestoreDrill(first); err != nil || !replay.Replayed {
		t.Fatalf("success replay=%+v err=%v", replay, err)
	}

	second := restoreDrillTestRequest("restore-drill-chinese-2", "e")
	if _, err := st.ApplyOperatorRestoreDrill(second); err == nil {
		t.Fatal("a second drill was accepted while one is queued")
	}
	earlierRejection := restoreDrillRejectPrefix + OperatorCodeRestoreDrillActive + "；已有還原演練正在排隊或執行"
	for _, table := range []string{"operator_idempotency SET error_detail", "audit_log SET detail"} {
		if _, err := st.db.Exec(`UPDATE `+table+`=? WHERE idempotency_key=?`, earlierRejection, second.IdempotencyKey); err != nil {
			t.Fatal(err)
		}
	}
	_, err = st.ApplyOperatorRestoreDrill(second)
	var rejection *OperatorRequestError
	if !errors.As(err, &rejection) || !rejection.Replayed || rejection.Code != OperatorCodeRestoreDrillActive {
		t.Fatalf("rejection replay=%#v err=%v", rejection, err)
	}
}

func TestOperatorArtifactFetchReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		for _, tc := range []struct {
			name, earlier string
			replays       bool
		}{
			{"earlier wording", "registry metadata identity 已改變；請重新預覽", true},
			{"another code's sentence", "同一 artifact 版本或 metadata identity 已有 active fetch", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := newTestStore(t)
				st.nowFn = func() time.Time { return time.Date(2026, 9, 8, 21, 0, 0, 0, time.UTC) }
				req := artifactFetchTestRequest("artifact-fetch-chinese-rejection", "c")
				stale := func() (ArtifactFetchPrepared, error) {
					return ArtifactFetchPrepared{}, &OperatorRequestError{Code: OperatorCodeArtifactFetchPreviewStale}
				}
				if _, err := st.ApplyOperatorArtifactFetch(req, stale); !errors.Is(err, ErrArtifactFetchPreviewStale) {
					t.Fatalf("first rejection err=%v", err)
				}
				rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorArtifactFetchRejectPrefix,
					OperatorCodeArtifactFetchPreviewStale, tc.earlier)
				_, err := st.ApplyOperatorArtifactFetch(req, stale)
				if !tc.replays {
					if !errors.Is(err, ErrArtifactFetchCacheInvalid) {
						t.Fatalf("replay err=%v, want the cache refused", err)
					}
					return
				}
				historical, _ := historicalOperatorArtifactFetchRejectionDetail(OperatorCodeArtifactFetchPreviewStale)
				wantReplayedCode(t, err, OperatorCodeArtifactFetchPreviewStale, historical)
			})
		}
	})
	t.Run("success", func(t *testing.T) {
		st := newTestStore(t)
		st.nowFn = func() time.Time { return time.Date(2026, 9, 8, 21, 0, 0, 0, time.UTC) }
		req := artifactFetchTestRequest("artifact-fetch-chinese-success", "b")
		prepare := func() (ArtifactFetchPrepared, error) { return artifactFetchTestPrepared(req), nil }
		if _, err := st.ApplyOperatorArtifactFetch(req, prepare); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, ", ", legacyFieldSeparator)
		replay, err := st.ApplyOperatorArtifactFetch(req, prepare)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorDeploymentReplaysRowsWrittenInChinese(t *testing.T) {
	reject := func(t *testing.T, code, earlierSentence string) error {
		t.Helper()
		st := rolloutStore(t)
		st.nowFn = func() time.Time { return time.Date(2026, 9, 8, 13, 30, 0, 0, time.UTC) }
		req := OperatorDeploymentRequest{
			PreviewDigest: operatorDeploymentTestPreviewDigest, IdempotencyKey: "deployment-chinese-rejection",
			ConfirmChannel: "canary", ConfirmVersion: "2026.9.2",
			RequestDigest: "sha256:chinese-rejection", Audit: AuditEntry{SourceAddr: "test", Reason: "reject me"},
		}
		prepare := func() (OperatorDeploymentPrepared, error) {
			return OperatorDeploymentPrepared{}, &OperatorRequestError{Code: code}
		}
		if _, err := st.ApplyOperatorDeploymentCreate(req, prepare); !isOperatorCode(err, code) {
			t.Fatalf("first rejection err=%v", err)
		}
		rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorDeploymentRejectPrefix, code, earlierSentence)
		_, err := st.ApplyOperatorDeploymentCreate(req, prepare)
		return err
	}
	historical := func(code string) string {
		detail, _ := historicalOperatorDeploymentRejectionDetail(code)
		return detail
	}
	t.Run("earlier wording", func(t *testing.T) {
		err := reject(t, OperatorCodeDeploymentPreviewStale,
			"preview_digest 或 deployment/material/target snapshot 已變更；請重新預覽")
		wantReplayedCode(t, err, OperatorCodeDeploymentPreviewStale, historical(OperatorCodeDeploymentPreviewStale))
	})
	t.Run("sentence that was already English", func(t *testing.T) {
		err := reject(t, OperatorCodeDeploymentContinueRefused, deploymentContinueRefusedDetail)
		wantReplayedCode(t, err, OperatorCodeDeploymentContinueRefused, historical(OperatorCodeDeploymentContinueRefused))
	})
	t.Run("another code's sentence", func(t *testing.T) {
		err := reject(t, OperatorCodeDeploymentPreviewStale, "找不到指定的 deployment")
		if err == nil || !strings.Contains(err.Error(), "idempotency cache is invalid") {
			t.Fatalf("replay err=%v, want the cache refused", err)
		}
	})
	t.Run("success", func(t *testing.T) {
		st := rolloutStore(t)
		st.nowFn = func() time.Time { return time.Date(2026, 9, 8, 14, 0, 0, 0, time.UTC) }
		addRolloutMachine(t, st, "create-target", "create-target", true)
		prepared := OperatorDeploymentPrepared{
			CurrentPreviewDigest: operatorDeploymentTestPreviewDigest,
			Deployment: NewDeployment{
				Channel: "canary", ResourceKind: "openclaw", ResourceID: "openclaw",
				Spec: rolloutTestOpenClawSpec, BatchSize: 1, CreatedBy: "operator-test",
				Targets: []NewDeploymentTarget{{MachineID: "create-target", BatchNo: 1}},
			},
		}
		req := OperatorDeploymentRequest{
			PreviewDigest: prepared.CurrentPreviewDigest, IdempotencyKey: "deployment-chinese-success",
			ConfirmChannel: "canary", ConfirmVersion: "2026.9.2",
			RequestDigest: "sha256:chinese-success", Audit: AuditEntry{SourceAddr: "test", Reason: "roll out"},
		}
		prepare := func() (OperatorDeploymentPrepared, error) { return prepared, nil }
		if _, err := st.ApplyOperatorDeploymentCreate(req, prepare); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, "; ", legacyCodeSeparator)
		replay, err := st.ApplyOperatorDeploymentCreate(req, prepare)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorProfileAssignmentReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		for _, tc := range []struct {
			name, earlier string
			replays       bool
		}{
			{"earlier wording", "機器從未回報", true},
			{"another code's sentence", "機器已退役", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st, machineID, _, prepared := operatorProfileAssignmentFixture(t)
				preview, err := st.PreviewOperatorMachineProfileAssignment(machineID, "node-profile", 1, prepared)
				if err != nil {
					t.Fatal(err)
				}
				req := operatorProfileAssignmentTestRequest(machineID, preview)
				prepare := func() (OperatorMachineProfileAssignmentPrepared, error) { return prepared, nil }
				if _, err := st.ApplyOperatorMachineProfileAssignment(req, prepare); !isOperatorCode(err, OperatorCodeNeverObserved) {
					t.Fatalf("first rejection err=%v", err)
				}
				rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorProfileAssignmentRejectPrefix,
					OperatorCodeNeverObserved, tc.earlier)
				_, err = st.ApplyOperatorMachineProfileAssignment(req, prepare)
				if !tc.replays {
					if err == nil || err.Error() != operatorProfileAssignmentCacheInvalid {
						t.Fatalf("replay err=%v, want the cache refused", err)
					}
					return
				}
				historical, _ := historicalOperatorProfileAssignmentRejectionDetail(OperatorCodeNeverObserved)
				wantReplayedCode(t, err, OperatorCodeNeverObserved, historical)
			})
		}
	})
	t.Run("rejection the Store no longer writes", func(t *testing.T) {
		st, machineID, _, prepared := operatorProfileAssignmentFixture(t)
		preview, err := st.PreviewOperatorMachineProfileAssignment(machineID, "node-profile", 1, prepared)
		if err != nil {
			t.Fatal(err)
		}
		req := operatorProfileAssignmentTestRequest(machineID, preview)
		prepare := func() (OperatorMachineProfileAssignmentPrepared, error) { return prepared, nil }
		if _, err := st.ApplyOperatorMachineProfileAssignment(req, prepare); !isOperatorCode(err, OperatorCodeNeverObserved) {
			t.Fatalf("first rejection err=%v", err)
		}
		if _, err := st.DB().Exec(`UPDATE operator_idempotency SET error_code=? WHERE idempotency_key=?`,
			historicalProfileReplacementCode, req.IdempotencyKey); err != nil {
			t.Fatal(err)
		}
		rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorProfileAssignmentRejectPrefix,
			historicalProfileReplacementCode, "目前已有不同 profile；請使用 replacement workflow")
		_, err = st.ApplyOperatorMachineProfileAssignment(req, prepare)
		historical, _ := historicalOperatorProfileAssignmentRejectionDetail(historicalProfileReplacementCode)
		wantReplayedCode(t, err, historicalProfileReplacementCode, historical)
	})
	t.Run("success", func(t *testing.T) {
		st, machineID, _, prepared := operatorProfileAssignmentFixture(t)
		if _, err := st.DB().Exec(`INSERT INTO machine_checkins
			(machine_id,sent_at,received_at,jobs_enabled) VALUES (?,?,?,1)`,
			machineID, "2026-09-14T11:59:00Z", "2026-09-14T11:59:00Z"); err != nil {
			t.Fatal(err)
		}
		preview, err := st.PreviewOperatorMachineProfileAssignment(machineID, "node-profile", 1, prepared)
		if err != nil {
			t.Fatal(err)
		}
		req := operatorProfileAssignmentTestRequest(machineID, preview)
		prepare := func() (OperatorMachineProfileAssignmentPrepared, error) { return prepared, nil }
		if _, err := st.ApplyOperatorMachineProfileAssignment(req, prepare); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, "; ", legacyCodeSeparator)
		replay, err := st.ApplyOperatorMachineProfileAssignment(req, prepare)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorCatalogManifestReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		for _, tc := range []struct {
			name, earlier string
			replays       bool
		}{
			{"earlier wording", "artifact sidecar 與 manifest identity 不一致；修正 manifest 後重新發布", true},
			{"another code's sentence", "catalog preview 已改變；重新預覽", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := newTestStore(t)
				req := operatorCatalogRequest(t, "catalog-chinese-rejection")
				verify := func() error { return operatorError(OperatorCodeCatalogArtifactMismatch, "not persisted") }
				if _, err := st.ApplyOperatorCatalogManifest(req, verify); !isOperatorCode(err, OperatorCodeCatalogArtifactMismatch) {
					t.Fatalf("first rejection err=%v", err)
				}
				rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorCatalogManifestRejectPrefix,
					OperatorCodeCatalogArtifactMismatch, tc.earlier)
				_, err := st.ApplyOperatorCatalogManifest(req, verify)
				if !tc.replays {
					if !errors.Is(err, ErrCatalogManifestCacheInvalid) {
						t.Fatalf("replay err=%v, want the cache refused", err)
					}
					return
				}
				historical, _ := historicalOperatorCatalogManifestRejectionDetail(OperatorCodeCatalogArtifactMismatch)
				wantReplayedCode(t, err, OperatorCodeCatalogArtifactMismatch, historical)
			})
		}
	})
	t.Run("success", func(t *testing.T) {
		st := newTestStore(t)
		req := operatorCatalogRequest(t, "catalog-chinese-success")
		if _, err := st.ApplyOperatorCatalogManifest(req, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, ", ", legacyFieldSeparator)
		replay, err := st.ApplyOperatorCatalogManifest(req, func() error { return nil })
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}

func TestOperatorMachineProfileReplaysRowsWrittenInChinese(t *testing.T) {
	t.Run("rejection", func(t *testing.T) {
		for _, tc := range []struct {
			name, earlier string
			replays       bool
		}{
			{"earlier wording", "profile package graph 無法解析；修正 package selection", true},
			{"another code's sentence", "machine profile preview 已改變；重新預覽", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := newTestStore(t)
				req := operatorMachineProfileRequest(t, "profile-chinese-rejection")
				verify := func(appcatalog.MachineProfile) error {
					return operatorError(OperatorCodeMachineProfileUnresolvable, "not persisted")
				}
				if _, err := st.ApplyOperatorMachineProfile(req, verify); !isOperatorCode(err, OperatorCodeMachineProfileUnresolvable) {
					t.Fatalf("first rejection err=%v", err)
				}
				rewriteEvidenceRows(t, st, req.IdempotencyKey, operatorMachineProfileRejectPrefix,
					OperatorCodeMachineProfileUnresolvable, tc.earlier)
				_, err := st.ApplyOperatorMachineProfile(req, verify)
				if !tc.replays {
					if !errors.Is(err, ErrMachineProfileCacheInvalid) {
						t.Fatalf("replay err=%v, want the cache refused", err)
					}
					return
				}
				historical, _ := historicalOperatorMachineProfileRejectionDetail(OperatorCodeMachineProfileUnresolvable)
				wantReplayedCode(t, err, OperatorCodeMachineProfileUnresolvable, historical)
			})
		}
	})
	t.Run("success", func(t *testing.T) {
		st := newTestStore(t)
		publishMachineProfileCatalog(t, st)
		req := operatorMachineProfileRequest(t, "profile-chinese-success")
		verify := func(appcatalog.MachineProfile) error { return nil }
		if _, err := st.ApplyOperatorMachineProfile(req, verify); err != nil {
			t.Fatal(err)
		}
		rewriteSuccessLine(t, st, req.IdempotencyKey, ", ", legacyFieldSeparator)
		replay, err := st.ApplyOperatorMachineProfile(req, verify)
		if err != nil || !replay.Replayed {
			t.Fatalf("replay=%+v err=%v", replay, err)
		}
	})
}
