package web

import (
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// 註冊上限的畫面：這個 Hub 還收不收得下一台。
//
// 它擺在裝置註冊那一頁的最上面，因為它擋的就是那一頁上的那個按鈕。一個藏在設定
// 深處的上限，會讓「為什麼我開不了票」變成一個要問人的問題。
const enrollmentBack = "/machines/enrollment"

func (s *Server) previewEnrollmentLimit(w http.ResponseWriter, r *http.Request) {
	failed := localized("action.limit_preview.failed")
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, "", enrollmentBack, failed, localized("action.refusal.reason"))
		return
	}
	set, maxMachines, ok := parseEnrollmentLimitForm(r)
	if !ok {
		s.renderRefusal(w, r, http.StatusBadRequest, "", enrollmentBack, failed,
			localized("action.refusal.limit_invalid", operator.MaxEnrollmentLimitMachines))
		return
	}
	preview, err := s.operator.PreviewEnrollmentLimit(operator.EnrollmentLimitPreviewRequest{
		Set: set, MaxMachines: maxMachines,
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator enrollment limit preview failed: %v", err)
		}
		s.renderRefusal(w, r, status, "", enrollmentBack, failed, operatorRefusal(err)...)
		return
	}
	key, err := operator.NewIdempotencyKey("web-enrollment-limit")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, "", enrollmentBack, failed, localized("action.refusal.internal"))
		return
	}
	s.render(w, r, "enrollment_limit_review.html", page{
		ReturnTo:  enrollmentBack,
		TitleText: localized("enrollment.limit_review.heading"), Nav: "machines-enrollment",
		Now:                   time.Now().Local().Format("2006-01-02 15:04"),
		EnrollmentLimitReview: &preview, EnrollmentLimitReason: reason, IdempotencyKey: key,
	})
}

func (s *Server) applyEnrollmentLimit(w http.ResponseWriter, r *http.Request) {
	failed := localized("action.limit.failed")
	set, maxMachines, ok := parseEnrollmentLimitForm(r)
	if !ok {
		s.recordEnrollmentLimitWebTransportRejection(r, operator.EnrollmentLimitTransportRejectionFormInvalid)
		s.renderRefusal(w, r, http.StatusBadRequest, "", enrollmentBack, failed, localized("action.limit.form_invalid"))
		return
	}
	revision, err := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	if err != nil || revision < 0 {
		s.recordEnrollmentLimitWebTransportRejection(r, operator.EnrollmentLimitTransportRejectionRevisionInvalid)
		s.renderRefusal(w, r, http.StatusBadRequest, "", enrollmentBack, failed, localized("action.refusal.incomplete"))
		return
	}
	result, err := s.operator.SetEnrollmentLimit(operator.EnrollmentLimitApplyRequest{
		EnrollmentLimitPreviewRequest: operator.EnrollmentLimitPreviewRequest{
			Set: set, MaxMachines: maxMachines,
		},
		Reason: r.FormValue("reason"), ExpectedRevision: revision,
		PreviewDigest: r.FormValue("preview_digest"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, _, _ := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator enrollment limit apply failed: %v", err)
		}
		s.renderRefusal(w, r, status, "", enrollmentBack, failed, operatorRefusal(err)...)
		return
	}
	var detail []displayText
	if result.Replayed {
		detail = append(detail, localized("action.limit.replayed"))
	}
	detail = append(detail, enrollmentLimitText(result.State))
	if result.State.Set && result.State.AtLimit {
		detail = append(detail, localized("enrollment.limit.next_step"))
	}
	s.renderAction(w, r, http.StatusOK, actionResult{
		Back: enrollmentBack, Changed: true,
		Status: &actionStatus{Headline: localized("action.limit.updated"), Detail: detail},
	})
}

// enrollmentLimitText says what the limit allows: no limit, no room for
// another device, or how many more devices can enroll.
func enrollmentLimitText(state operator.EnrollmentLimitState) localizedText {
	switch {
	case !state.Set:
		return localized("enrollment.limit.unset", state.InDenominator, state.Retired)
	case state.AtLimit:
		return localized("enrollment.limit.at_limit", state.MaxMachines, state.InDenominator, state.Retired)
	default:
		return localized("enrollment.limit.headroom", state.MaxMachines, state.InDenominator, state.Retired, state.Headroom)
	}
}

func init() { funcs["enrollmentLimitText"] = enrollmentLimitText }

// parseEnrollmentLimitForm reads the two things the form can say: 取消上限,
// or a number.
//
// ⚠ 空白的台數不可以當成 0。「不設上限」跟「上限 0」是相反的兩個意思，一個把空
// 欄位讀成 0 的表單會在有人只想清掉輸入框的時候把整個機隊鎖死。
func parseEnrollmentLimitForm(r *http.Request) (bool, int, bool) {
	if r.FormValue("clear") != "" {
		return false, 0, true
	}
	// ⚠ 不 TrimSpace。一個會自己修掉輸入的欄位，會讓 " 4" 跟 "4" 變成兩個看起來
	// 一樣、canonical request digest 卻不同的請求。
	raw := r.FormValue("max_machines")
	if raw == "" {
		return false, 0, false
	}
	value, err := strconv.Atoi(raw)
	if err != nil || strconv.Itoa(value) != raw || value < 0 || value > operator.MaxEnrollmentLimitMachines {
		return false, 0, false
	}
	return true, value, true
}

func (s *Server) recordEnrollmentLimitWebTransportRejection(r *http.Request, code operator.EnrollmentLimitTransportRejectionCode) {
	err := s.operator.RecordEnrollmentLimitTransportRejection(operator.EnrollmentLimitTransportRejectionRequest{
		Code: code, IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		log.Printf("operator enrollment limit Web transport audit failed code=%s: %v", code, err)
	}
}
