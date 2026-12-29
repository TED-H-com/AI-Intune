package web

import (
	"html/template"
	"net/http"
)

// AccountPageLanguage is the language of the setup, sign-in and account
// pages. account-layout.html declares the same tag in <html lang>.
const AccountPageLanguage = "en"

// DeclareAccountLanguage serves h with the account pages' Content-Language,
// set before h writes its status.
func DeclareAccountLanguage(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Language", AccountPageLanguage)
		h.ServeHTTP(w, r)
	})
}

type AccountForm struct {
	Setup, SetupCodeSupplied bool
	Next, Error, Username    string
}

// RenderAccountForm deliberately does not require authenticated page data.
func (s *Server) RenderAccountForm(w http.ResponseWriter, form AccountForm) {
	name := "login.html"
	if form.Setup {
		name = "setup.html"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", AccountPageLanguage)
	_ = s.tmpl.ExecuteTemplate(w, name, form)
}

// NewAccountTemplate gives account and identity checks the shared interface layout.
// Source is a compile-time template; values remain escaped by html/template.
func NewAccountTemplate(name, source string) *template.Template {
	t := template.Must(template.New(name).ParseFS(templateFS, "templates/styles.html", "templates/account-layout.html"))
	return template.Must(t.Parse(source))
}
