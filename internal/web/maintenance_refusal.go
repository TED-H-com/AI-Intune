package web

import "net/http"

// RefuseDuringMaintenance answers a write that arrives while an upgrade owns
// the database: 503 with Retry-After, in the request's language, so the same
// sentence reaches a browser form and an operator CLI.
func RefuseDuringMaintenance(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "5")
	localizedHTTPError(w, r, http.StatusServiceUnavailable, localized("errors.maintenance"))
}
