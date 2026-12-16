package web

import (
	"html"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDiskSetupFormsAndReadAPI(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	if err := st.UpsertMachine(store.Machine{MachineID: "example-disk", DisplayName: "Example disk host", OS: "linux", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	d := model.BlockDevice{Type: "disk", Path: "/dev/nvme1n1", KName: "nvme1n1", Serial: "example", Model: "Example", SizeBytes: 2 << 30}
	used := d
	used.Path = "/dev/sda"
	used.FSType = "ext4"
	b := model.ObservationBatch{MeasuredAt: now, BlockDevices: []model.BlockDevice{d, used}, Readiness: &model.ReadinessFacts{ServiceUser: "agent", Config: model.ReadinessConfig{AutoRemediate: true}}}
	if err := st.RecordObservation("example-disk", b, now); err != nil {
		t.Fatal(err)
	}
	admin := diskWebPrincipal(true, false, "")
	viewer := diskWebPrincipal(false, false, "")
	path := "/machines/example-disk"
	w := diskWebRequest(t, s, "GET", path, nil, viewer, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Ready to set up") || strings.Contains(w.Body.String(), "Review disk setup") || !strings.Contains(w.Body.String(), "</html>") {
		t.Fatal(w.Code, "viewer disk page incorrect")
	}
	w = diskWebRequest(t, s, "GET", path, nil, admin, false)
	if w.Code != 200 || strings.Count(w.Body.String(), ">Review disk setup</button>") != 1 || !strings.Contains(w.Body.String(), `name="owner" value="agent"`) {
		t.Fatal(w.Code, "admin form incorrect")
	}
	form := url.Values{"device": {d.Path}, "mount_point": {"/data"}, "fstype": {"ext4"}, "label": {"data"}, "owner": {"agent"}}
	approve := path + "/disks/approve"
	if w = diskWebRequest(t, s, "POST", approve, form, viewer, false); w.Code != 403 {
		t.Fatal(w.Code)
	}
	stale := diskWebPrincipal(true, true, "example-admin")
	if w = diskWebRequest(t, s, "POST", approve, form, stale, false); w.Code != 403 {
		t.Fatal("missing MFA accepted", w.Code)
	}
	stale.MFAVerifiedAt = now.Add(-time.Hour)
	if w = diskWebRequest(t, s, "POST", approve, form, stale, false); w.Code != 403 {
		t.Fatal("stale MFA accepted", w.Code)
	}
	for key, value := range map[string]string{"mount_point": "/etc/data", "fstype": "other", "label": "bad label", "owner": "root", "device": "/dev/sda"} {
		original := form.Get(key)
		form.Set(key, value)
		w = diskWebRequest(t, s, "POST", approve, form, admin, false)
		form.Set(key, original)
		if w.Code != 400 {
			t.Fatalf("%s: %d", key, w.Code)
		}
	}
	form.Set("force", "true")
	w = diskWebRequest(t, s, "POST", approve, form, admin, false)
	form.Del("force")
	if w.Code != 400 {
		t.Fatal("unknown field", w.Code)
	}

	// The first POST is the review: it changes nothing and carries the
	// digest and key the approval must send back.
	stale.MFAVerifiedAt = time.Now()
	w = diskWebRequest(t, s, "POST", approve, form, stale, false)
	review := w.Body.String()
	if w.Code != 200 || !strings.Contains(review, "Review disk setup on /dev/nvme1n1") || !strings.Contains(review, ">example<") || !strings.Contains(review, "2.0 GiB") {
		t.Fatal(w.Code, review)
	}
	if jobs, _ := st.MachineDisks("example-disk"); len(jobs.Jobs) != 0 {
		t.Fatal("the review approved a job", jobs.Jobs)
	}
	digest, key := hiddenValue(t, review, "preview_digest"), hiddenValue(t, review, "idempotency_key")
	if !strings.HasPrefix(digest, "sha256:") || !strings.HasPrefix(key, "web-disk-setup") {
		t.Fatal(digest, key)
	}
	confirmed := func(change func(url.Values)) url.Values {
		out := url.Values{"confirm": {"yes"}, "preview_digest": {digest}, "idempotency_key": {key}}
		for k, v := range form {
			out[k] = v
		}
		change(out)
		return out
	}
	if w = diskWebRequest(t, s, "POST", approve, confirmed(func(v url.Values) { v.Del("idempotency_key") }), stale, false); w.Code != 400 || !strings.Contains(w.Body.String(), "Reload the page") {
		t.Fatal("no key", w.Code, w.Body.String())
	}
	if w = diskWebRequest(t, s, "POST", approve, confirmed(func(v url.Values) { v.Set("idempotency_key", "unreviewed"); v.Del("preview_digest") }), stale, false); w.Code != 428 {
		t.Fatal("no digest", w.Code, w.Body.String())
	}
	if w = diskWebRequest(t, s, "POST", approve, confirmed(func(v url.Values) { v.Set("idempotency_key", "changed-label"); v.Set("label", "other") }), stale, false); w.Code != 412 || !strings.Contains(w.Body.String(), "changed after review") {
		t.Fatal("setup changed after review", w.Code, w.Body.String())
	}
	if w = diskWebRequest(t, s, "POST", approve, confirmed(func(url.Values) {}), stale, false); w.Code != 303 || w.Header().Get("Idempotency-Replayed") != "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = diskWebRequest(t, s, "POST", approve, confirmed(func(url.Values) {}), stale, false); w.Code != 303 || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatal("double submit did not replay", w.Code, w.Body.String())
	}
	if w = diskWebRequest(t, s, "POST", approve, confirmed(func(v url.Values) { v.Set("mount_point", "/srv") }), stale, false); w.Code != 409 || !strings.Contains(w.Body.String(), "already used") {
		t.Fatal("reused form", w.Code, w.Body.String())
	}
	if jobs, _ := st.MachineDisks("example-disk"); len(jobs.Jobs) != 1 {
		t.Fatal("want one job", jobs.Jobs)
	}

	w = diskWebRequest(t, s, "GET", path, nil, admin, false)
	page := w.Body.String()
	if strings.Contains(page, ">Review disk setup</button>") || !strings.Contains(page, ">Cancel setup</button>") || !strings.Contains(page, "Waiting for the machine") {
		t.Fatal("active job form wrong")
	}
	if w = diskWebRequest(t, s, "GET", "/v1/operator/machines/example-disk/disks", nil, viewer, false); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"pending"`) || !strings.Contains(w.Body.String(), `"digest":"sha256:`) {
		t.Fatal(w.Code, w.Body.String())
	}
	jobs, _ := st.MachineDisks("example-disk")
	cancelForm := `/disks/cancel">`
	cancel := url.Values{"job_id": {jobs.Jobs[0].Job.ID}, "preview_digest": {hiddenValueAfter(t, page, cancelForm, "preview_digest")}, "idempotency_key": {hiddenValueAfter(t, page, cancelForm, "idempotency_key")}}
	if cancel.Get("preview_digest") != jobs.Jobs[0].Digest || !strings.HasPrefix(cancel.Get("idempotency_key"), "web-disk-setup-cancel") {
		t.Fatal("cancel form", cancel)
	}
	if w = diskWebRequest(t, s, "POST", path+"/disks/cancel", url.Values{"job_id": cancel["job_id"], "preview_digest": cancel["preview_digest"]}, admin, false); w.Code != 400 {
		t.Fatal("cancel without key", w.Code)
	}
	if w = diskWebRequest(t, s, "POST", path+"/disks/cancel", cancel, admin, false); w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = diskWebRequest(t, s, "POST", path+"/disks/cancel", cancel, admin, false); w.Code != 303 || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatal("double cancel did not replay", w.Code)
	}
	cancel.Set("idempotency_key", "second-cancel")
	if w = diskWebRequest(t, s, "POST", path+"/disks/cancel", cancel, admin, false); w.Code != 412 || !strings.Contains(w.Body.String(), "it is now expired") {
		t.Fatal("cancel of a job that changed", w.Code, w.Body.String())
	}
}

// hiddenValue reads the first hidden input called name from a page.
func hiddenValue(t *testing.T, page, name string) string {
	t.Helper()
	m := regexp.MustCompile(`name="` + regexp.QuoteMeta(name) + `" value="([^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no hidden %s in page", name)
	}
	return html.UnescapeString(m[1])
}

// hiddenValueAfter reads the first hidden field named name that follows
// marker, so a page with several forms does not hand a test another form's
// value.
func hiddenValueAfter(t *testing.T, page, marker, name string) string {
	t.Helper()
	i := strings.Index(page, marker)
	if i < 0 {
		t.Fatalf("no %q in page", marker)
	}
	return hiddenValue(t, page[i:], name)
}

// TestDiskSetupSpeaksThePageLanguage covers the disk panel on the machine
// page, the review page and a refusal in both console languages.
func TestDiskSetupSpeaksThePageLanguage(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	if err := st.UpsertMachine(store.Machine{MachineID: "language-disk", DisplayName: "Language disk host", OS: "linux", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	d := model.BlockDevice{Type: "disk", Path: "/dev/nvme1n1", KName: "nvme1n1", Serial: "example", Model: "Example", SizeBytes: 2 << 30}
	if err := st.RecordObservation("language-disk", model.ObservationBatch{MeasuredAt: now, BlockDevices: []model.BlockDevice{d}}, now); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"device": {d.Path}, "mount_point": {"/data"}, "fstype": {"ext4"}, "label": {"data"}, "owner": {"agent"}}
	for _, tag := range []string{"en", "zh-Hant"} {
		locale := navigationLocale(tag)
		machine := adminRequestInLanguage(t, s, "GET", "/machines/language-disk", nil, tag).Body.String()
		// Only the disk panel: other panels of the machine page are covered
		// by their own tests.
		start, end := strings.Index(machine, `id="disks"`), strings.Index(machine, "</tbody></table></div>")
		if start < 0 || end < start {
			t.Fatalf("%s: no disk panel", tag)
		}
		machine = "<html><body><div " + machine[start:end] + "</tbody></table></div></body></html>"
		review := adminRequestInLanguage(t, s, "POST", "/machines/language-disk/disks/approve", form, tag)
		refusal := adminRequestInLanguage(t, s, "POST", "/machines/language-disk/disks/approve", url.Values{"device": {"/dev/sdz"}, "mount_point": {"/data"}, "fstype": {"ext4"}, "label": {"data"}, "owner": {"agent"}}, tag)
		if review.Code != 200 || refusal.Code != 400 {
			t.Fatalf("%s: review %d, refusal %d", tag, review.Code, refusal.Code)
		}
		for name, check := range map[string]struct {
			body string
			says []string
		}{
			"machine page": {machine, []string{mustText(t, locale, "machine.disks.heading"), mustText(t, locale, "machine.disks.ready"), mustText(t, locale, "machine.disks.review")}},
			"review page":  {review.Body.String(), []string{mustText(t, locale, "flows.disk_setup.review.heading", d.Path), mustText(t, locale, "flows.disk_setup.review.submit")}},
			"refusal":      {refusal.Body.String(), []string{mustText(t, locale, "flows.disk_setup.failed")}},
		} {
			assertOneLanguage(t, tag+" "+name, check.body, tag)
			if tag != "en" && strings.Contains(check.body, "Disk setup") {
				t.Errorf("%s %s shows the English words Disk setup", tag, name)
			}
			for _, want := range check.says {
				if !strings.Contains(html.UnescapeString(check.body), want) {
					t.Errorf("%s %s does not say %q", tag, name, want)
				}
			}
		}
		// The plain refusals before the review: no access, MFA too old and
		// a form with a field the page never sends.
		stale := diskWebPrincipal(true, true, "language-admin")
		stale.MFAVerifiedAt = now.Add(-time.Hour)
		extra := url.Values{"device": {d.Path}, "force": {"true"}}
		for name, check := range map[string]struct {
			w    *httptest.ResponseRecorder
			code int
			id   string
		}{
			"no access": {principalRequestInLanguage(t, s, "POST", "/machines/language-disk/disks/approve", form, diskWebPrincipal(false, false, ""), tag), 403, "flows.disk_setup.refusal.access"},
			"stale MFA": {principalRequestInLanguage(t, s, "POST", "/machines/language-disk/disks/approve", form, stale, tag), 403, "flows.disk_setup.refusal.mfa"},
			"bad form":  {adminRequestInLanguage(t, s, "POST", "/machines/language-disk/disks/approve", extra, tag), 400, "flows.disk_setup.refusal.form"},
		} {
			if check.w.Code != check.code || strings.TrimSpace(check.w.Body.String()) != mustText(t, locale, check.id) || check.w.Header().Get("Content-Language") != tag {
				t.Errorf("%s %s: %d %q (%s)", tag, name, check.w.Code, check.w.Body.String(), check.w.Header().Get("Content-Language"))
			}
		}
	}
}
