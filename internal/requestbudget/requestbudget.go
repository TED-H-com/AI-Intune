// Package requestbudget names the time one operator request may take when the Hub has to read stored artifact bytes to answer it.
package requestbudget

import (
	"net/http"
	"time"
)

const ArtifactVerification = 10 * time.Minute

// Allow gives the response d from now. It replaces the server-wide read and write deadlines for this one request.
func Allow(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(d)
	_ = rc.SetWriteDeadline(deadline)
	_ = rc.SetReadDeadline(deadline)
}
