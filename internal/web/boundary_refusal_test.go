package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"
)

func boundaryRefusalRequest(locale string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/tenant/schedules/preview", nil)
	if locale != "" {
		r.AddCookie(&http.Cookie{Name: navigationLocaleCookie, Value: locale})
	}
	return r
}

func TestBoundaryRefusalEnglishPageShowsTheHubSentence(t *testing.T) {
	w := httptest.NewRecorder()
	BoundaryRefusal(w, boundaryRefusalRequest(""), http.StatusForbidden, "CROSS_ORIGIN_REQUEST",
		"Cross-origin write refused; submit the form again from a Hub page")
	body := w.Body.String()
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	if got := w.Header().Get("Content-Language"); got != "en" {
		t.Fatalf("Content-Language = %q, want en", got)
	}
	for _, want := range []string{`<html lang="en">`, "Request refused", "Cross-origin write refused; submit the form again from a Hub page", "CROSS_ORIGIN_REQUEST"} {
		if !strings.Contains(body, want) {
			t.Fatalf("English refusal page lacks %q:\n%s", want, body)
		}
	}
	if strings.IndexFunc(body, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		t.Fatalf("English refusal page has Chinese text:\n%s", body)
	}
}

func TestBoundaryRefusalChinesePageShowsTheCatalogSentence(t *testing.T) {
	w := httptest.NewRecorder()
	BoundaryRefusal(w, boundaryRefusalRequest("zh-Hant"), http.StatusForbidden, "CROSS_ORIGIN_REQUEST",
		"Cross-origin write refused; submit the form again from a Hub page")
	body := w.Body.String()
	if got := w.Header().Get("Content-Language"); got != "zh-Hant" {
		t.Fatalf("Content-Language = %q, want zh-Hant", got)
	}
	for _, want := range []string{`<html lang="zh-Hant">`, "請求遭拒", "Hub 拒絕了這個跨來源寫入。請從 Hub 的頁面重新送出表單。", "CROSS_ORIGIN_REQUEST"} {
		if !strings.Contains(body, want) {
			t.Fatalf("Chinese refusal page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Cross-origin write refused") {
		t.Fatalf("Chinese refusal page shows the English sentence:\n%s", body)
	}
}

func TestBoundaryRefusalNamesAnUnlistedCode(t *testing.T) {
	w := httptest.NewRecorder()
	BoundaryRefusal(w, boundaryRefusalRequest("zh-Hant"), http.StatusTooManyRequests, "RATE_LIMITED", "Too many attempts")
	if want := "Hub 拒絕了這個要求（RATE_LIMITED）。"; !strings.Contains(w.Body.String(), want) {
		t.Fatalf("Chinese refusal page lacks %q:\n%s", want, w.Body.String())
	}
}

func TestBoundaryRefusalEscapesTheHubSentence(t *testing.T) {
	w := httptest.NewRecorder()
	BoundaryRefusal(w, boundaryRefusalRequest(""), http.StatusForbidden, "CODE<b>", `<script>alert(1)</script>`)
	body := w.Body.String()
	if strings.Contains(body, "<script>") || strings.Contains(body, "CODE<b>") {
		t.Fatalf("refusal page did not escape its text:\n%s", body)
	}
}

func TestEveryBoundaryRefusalRendersInBothLanguages(t *testing.T) {
	for code, text := range boundaryRefusalTexts {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			if _, err := text.render(locale); err != nil {
				t.Errorf("%s in %s: %v", code, locale, err)
			}
		}
	}
}
