package web

import (
	"fmt"
	"html"
	"log"
	"net/http"
)

// boundaryRefusalTexts says, for each refusal the Hub boundary writes in its
// own words, what happened and the next step on a Traditional Chinese page.
var boundaryRefusalTexts = map[string]localizedText{
	"CROSS_ORIGIN_REQUEST":         localized("boundary.refusal.cross_origin"),
	"OPERATOR_AUTHORITY_REQUIRED":  localized("boundary.refusal.authority"),
	"AUTH_CONFIGURATION_INVALID":   localized("boundary.refusal.auth_unavailable"),
	"INTERNAL":                     localized("boundary.refusal.auth_unavailable"),
	"OPERATOR_IDENTITY_REQUIRED":   localized("boundary.refusal.identity"),
	"HUMAN_PRINCIPAL_REQUIRED":     localized("boundary.refusal.person"),
	"OPERATOR_CAPABILITY_REQUIRED": localized("boundary.refusal.capability"),
	"AUTH_SOURCE_UNAVAILABLE":      localized("boundary.refusal.source"),
}

// BoundaryRefusal writes the page the Hub boundary returns when it refuses a
// browser request before the console handles it, in the request's language.
// An English page shows the Hub's sentence. A Traditional Chinese page shows
// the catalog sentence for the code, or names the code.
func BoundaryRefusal(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	locale := navigationLocaleFromRequest(r)
	standIn, ok := boundaryRefusalTexts[code]
	if !ok {
		standIn = localized("action.refusal.other", code)
	}
	title, err := localized("boundary.refusal.title").render(locale)
	if err != nil {
		log.Printf("render boundary refusal title: %v", err)
		title = http.StatusText(status)
	}
	sentence, err := englishSourceText{detail, standIn}.render(locale)
	if err != nil {
		log.Printf("render boundary refusal %s: %v", code, err)
		sentence = detail
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", string(locale))
	w.Header().Add("Vary", "Cookie, Accept-Language")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="%s"><meta charset="utf-8"><title>%s</title><body><main><h1>%s</h1><p>%s</p><p><code>%s</code></p></main></body></html>`,
		locale, html.EscapeString(title), html.EscapeString(title), html.EscapeString(sentence), html.EscapeString(code))
}
