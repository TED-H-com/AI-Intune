package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestPlainErrorsOfReportsAppsAndDeploymentsFollowTheRequestLanguage covers
// the plain-text answers that the Apps, Deployments, Updates and report pages
// give a link they cannot take: the body is in the request language and the
// status code stays the same.
func TestPlainErrorsOfReportsAppsAndDeploymentsFollowTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	inconsistent, st := newServer(t)
	id := onlineMachine(t, st, "reported-without-redeem")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET enrolled_at=NULL WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		server *Server
		path   string
		status int
		id     string
	}{
		{s, "/apps?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/apps?view=bogus", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/apps/artifacts/missing?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/apps/artifact-fetches/missing?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/deployments?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/deployments?view=bogus", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/deployments/missing-deployment", http.StatusNotFound, "deployment.refusal.not_found"},
		{s, "/updates?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/updates?cursor=not-a-cursor", http.StatusBadRequest, "gaps.updates_cursor"},
		{s, "/reports?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/enrollment?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/enrollment.csv?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/install?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/profile?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/software?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{inconsistent, "/reports/enrollment", http.StatusBadRequest, "gaps.report_unavailable"},
	} {
		for _, tag := range []string{"en", "zh-Hant"} {
			rec := getWithLanguage(t, test.server, test.path, nil, tag)
			want := mustText(t, navigationLocale(tag), test.id)
			if rec.Code != test.status || rec.Header().Get("Content-Language") != tag ||
				strings.TrimSpace(rec.Body.String()) != want {
				t.Errorf("%s %s: status=%d Content-Language=%q body=%q, want %d %q", tag, test.path, rec.Code,
					rec.Header().Get("Content-Language"), rec.Body.String(), test.status, want)
			}
		}
	}
}
