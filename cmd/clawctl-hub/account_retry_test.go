package main

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/totp"
)

const passwordPauseText = "After 5 failed attempts in a row from one address, sign-in for that account from that address pauses for 15 minutes."
const factorPauseText = "After 10 failed codes in a row, authenticator codes for that account are locked for 1 hour."

func TestPasswordFailuresHaveIdenticalAnswers(t *testing.T) {
	h, st := localAccountHandler(t)
	if _, err := st.CreateFirstAdmin("sample-admin", usersPassword); err != nil {
		t.Fatal(err)
	}
	check := func(name, password string) string {
		w := accountRequest(h, "POST", "/login", url.Values{"username": {name}, "password": {password}}.Encode(), nil)
		body := w.Body.String()
		if w.Code != 401 || !strings.Contains(body, "Invalid username or password. "+passwordPauseText) || strings.Contains(body, name) {
			t.Errorf("HTTP %d, expected anonymous failure with sign-in rule", w.Code)
		}
		return body
	}
	want := check("sample-admin", "wrong")
	for range 4 {
		if _, err := st.VerifyPassword("sample-admin", "wrong", "192.0.2.1"); !errors.Is(err, store.ErrAccountAuth) {
			t.Fatal(err)
		}
	}
	for _, got := range []string{check("sample-admin", "wrong"), check("sample-admin", usersPassword), check("sample-unknown", "wrong")} {
		if got != want {
			t.Error("account or pause state disclosed")
		}
	}
}

func TestAccountFormRetry(t *testing.T) {
	for _, path := range []string{"/setup", "/login", "/login/mfa", "/account/security/password", "/account/users/create"} {
		t.Run(path, func(t *testing.T) {
			t.Setenv("CLAWCTL_REQUIRE_MFA", "0")
			h, st := localAccountHandler(t)
			var cookie *http.Cookie
			if strings.HasPrefix(path, "/account/") {
				a, err := st.CreateFirstAdmin("sample-admin", usersPassword)
				if err != nil {
					t.Fatal(err)
				}
				token, err := st.CreateSession(a, "192.0.2.1", "")
				if err != nil {
					t.Fatal(err)
				}
				cookie = &http.Cookie{Name: "__Host-clawctl_session", Value: token}
			}
			for i := 0; i < 6; i++ {
				w := accountRequest(h, "POST", path, "username=sample-admin&password=wrong", cookie)
				if i == 0 && cookie != nil && (w.Code != 400 || !strings.Contains(w.Body.String(), passwordPauseText)) {
					t.Errorf("confirmation HTTP %d missing password rule", w.Code)
				}
				if i == 5 && path == "/setup" && !strings.Contains(w.Body.String(), `value="sample-admin"`) {
					t.Error("setup retry lost username")
				}
				if i == 5 && (w.Code != 429 || w.Header().Get("Retry-After") != "6" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Body.String(), `role="alert">Too many attempts. Try again in 6 seconds.`) || !strings.Contains(w.Body.String(), `action="`+path+`"`)) {
					t.Errorf("HTTP %d, Retry-After %q, want retry guidance on %s", w.Code, w.Header().Get("Retry-After"), path)
				}
			}
		})
	}
}

func TestSignedInFactorRetry(t *testing.T) {
	for _, path := range []string{"/account/security/recovery-codes/regenerate", "/account/users/create"} {
		t.Run(path, func(t *testing.T) {
			t.Setenv("CLAWCTL_REQUIRE_MFA", "0")
			h, st := localAccountHandler(t)
			a, err := st.CreateFirstAdmin("sample-admin", usersPassword)
			if err != nil {
				t.Fatal(err)
			}
			secret, err := st.BeginTOTPEnrollment(a.AccountID)
			if err != nil {
				t.Fatal(err)
			}
			code, _ := totp.Code(secret, time.Now().Unix()/30)
			if _, err = st.ConfirmTOTP(a.AccountID, code); err != nil {
				t.Fatal(err)
			}
			a, err = st.VerifyPassword(a.Username, usersPassword, "192.0.2.1")
			if err != nil {
				t.Fatal(err)
			}
			token, err := st.CreateSession(a, "192.0.2.1", "", true)
			if err != nil {
				t.Fatal(err)
			}
			cookie := &http.Cookie{Name: "__Host-clawctl_session", Value: token}
			for _, password := range []string{"wrong", usersPassword} {
				w := accountRequest(h, "POST", path, url.Values{"password": {password}, "code": {"invalid"}}.Encode(), cookie)
				if w.Code != 400 || !strings.Contains(w.Body.String(), factorPauseText) || !strings.Contains(w.Body.String(), passwordPauseText) {
					t.Errorf("HTTP %d, missing confirmation rules", w.Code)
				}
			}
		})
	}
}
