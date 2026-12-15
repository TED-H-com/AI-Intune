package store

import (
	"errors"
	"github.com/TED-H-com/AI-Intune/internal/certificates"
	"path/filepath"
	"testing"
	"time"
)

func TestCertificateCRUDRevisionAndFailedProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := certificates.Config{Endpoint: "example.test:443", Expected: []string{"example.test"}, Owner: "Example team"}
	id, err := s.SaveCertificate("", 0, c)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := s.Certificates()
	if len(items) != 1 || items[0].ID != id || len(items[0].Days) != 3 {
		t.Fatal(items)
	}
	m := items[0]
	now := time.Now().UTC()
	r := certificates.Result{AttemptedAt: now, ObservedAt: now, NotAfter: now.Add(24 * time.Hour), SANs: []string{"example.test"}}
	if err = s.RecordCertificateProbe(m, r); err != nil {
		t.Fatal(err)
	}
	items, _ = s.Certificates()
	m = items[0]
	if err = s.RecordCertificateProbe(m, certificates.Result{AttemptedAt: now.Add(time.Hour), ProbeError: "TLS connection or handshake failed"}); err != nil {
		t.Fatal(err)
	}
	items, _ = s.Certificates()
	if !items[0].Result.NotAfter.Equal(r.NotAfter) || items[0].Result.ProbeError == "" {
		t.Fatal(items)
	}
	if _, err = s.SaveCertificate(id, m.Revision, c); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordCertificateProbe(m, r); err != nil {
		t.Fatal(err)
	}
	items, _ = s.Certificates()
	if !items[0].Result.ObservedAt.IsZero() {
		t.Fatal("old probe overwrote edit")
	}
	if s.DeleteCertificate(id, m.Revision) == nil {
		t.Fatal("stale delete accepted")
	}
	if err = s.RequestCertificateProbe(id, items[0].Revision); err != nil {
		t.Fatal(err)
	}
	items, _ = s.Certificates()
	if err = s.DeleteCertificate(id, items[0].Revision); err != nil {
		t.Fatal(err)
	}
	items, _ = s.Certificates()
	if len(items) != 0 {
		t.Fatal(items)
	}
}

func TestCertificateWriteIsKeyedRevisionBoundAndAudited(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	audits := func(action string, ok bool) int {
		t.Helper()
		var n int
		if err := s.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND outcome=?`, action, map[bool]string{true: "ok", false: "failed"}[ok]).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	code := func(err error) string {
		var rejection *OperatorRequestError
		if !errors.As(err, &rejection) {
			t.Fatalf("not an operator rejection: %v", err)
		}
		return rejection.Code
	}
	c := certificates.Config{Endpoint: "example.test:443", Expected: []string{"example.test"}, Owner: "Example team"}
	write := func(req CertificateWriteRequest) (CertificateWriteResult, error) {
		req.Audit = AuditEntry{AuthSubject: "admin@example.test"}
		return s.CertificateWrite(req)
	}

	if _, err := write(CertificateWriteRequest{Operation: "create", Config: c}); code(err) != OperatorCodeIdempotencyKeyRequired {
		t.Fatal(err)
	}
	created, err := write(CertificateWriteRequest{Operation: "create", Config: c, IdempotencyKey: "create-1"})
	if err != nil || created.ID == "" || created.Revision != 1 || created.Replayed {
		t.Fatal(created, err)
	}
	again, err := write(CertificateWriteRequest{Operation: "create", Config: c, IdempotencyKey: "create-1"})
	if err != nil || again.ID != created.ID || !again.Replayed {
		t.Fatal("create replay", again, err)
	}
	if items, _ := s.Certificates(); len(items) != 1 {
		t.Fatal("replay created a second monitor", items)
	}
	other := c
	other.Owner = "Another team"
	if _, err := write(CertificateWriteRequest{Operation: "create", Config: other, IdempotencyKey: "create-1"}); code(err) != OperatorCodeIdempotencyConflict {
		t.Fatal(err)
	}
	if got := audits("certificate_create", true); got != 2 {
		t.Fatalf("create audits ok=%d, want apply and replay", got)
	}

	bad := c
	bad.Endpoint = "https://example.test/path"
	for i := 0; i < 2; i++ {
		_, err := write(CertificateWriteRequest{Operation: "create", Config: bad, IdempotencyKey: "create-bad"})
		var rejection *OperatorRequestError
		if code(err) != OperatorCodeCertificateInvalid || !errors.As(err, &rejection) || rejection.Replayed != (i == 1) {
			t.Fatalf("invalid create attempt %d: %v", i, err)
		}
	}

	for _, test := range []struct {
		name string
		req  CertificateWriteRequest
		want string
	}{
		{"missing revision", CertificateWriteRequest{Operation: "update", ID: created.ID, Config: other, IdempotencyKey: "update-norev"}, OperatorCodePreconditionRequired},
		{"stale revision", CertificateWriteRequest{Operation: "delete", ID: created.ID, Revision: 7, IdempotencyKey: "delete-stale"}, "REVISION_CONFLICT"},
		{"unknown monitor", CertificateWriteRequest{Operation: "probe", ID: "no-such-monitor", Revision: 1, IdempotencyKey: "probe-missing"}, OperatorCodeCertificateNotFound},
		{"unknown operation", CertificateWriteRequest{Operation: "rename", ID: created.ID, Revision: 1, IdempotencyKey: "rename"}, OperatorCodeCertificateInvalid},
	} {
		if _, err := write(test.req); code(err) != test.want {
			t.Fatalf("%s: %v", test.name, err)
		}
	}
	if items, _ := s.Certificates(); len(items) != 1 || items[0].Revision != 1 || items[0].Owner != c.Owner {
		t.Fatal("a refused write changed the monitor", items)
	}
	if audits("certificate_update", false) != 1 || audits("certificate_delete", false) != 1 || audits("certificate_probe", false) != 1 {
		t.Fatal("refusals were not audited")
	}

	updated, err := write(CertificateWriteRequest{Operation: "update", ID: created.ID, Revision: 1, Config: other, IdempotencyKey: "update-1"})
	if err != nil || updated.Revision != 2 {
		t.Fatal(updated, err)
	}
	probed, err := write(CertificateWriteRequest{Operation: "probe", ID: created.ID, Revision: 2, IdempotencyKey: "probe-1"})
	if err != nil || probed.Revision != 3 {
		t.Fatal(probed, err)
	}
	// The update's key replays its own receipt even though the monitor moved on.
	if replay, err := write(CertificateWriteRequest{Operation: "update", ID: created.ID, Revision: 1, Config: other, IdempotencyKey: "update-1"}); err != nil || !replay.Replayed || replay.Revision != 2 {
		t.Fatal(replay, err)
	}
	deleted, err := write(CertificateWriteRequest{Operation: "delete", ID: created.ID, Revision: 3, IdempotencyKey: "delete-1"})
	if err != nil || !deleted.Deleted || deleted.Revision != 3 {
		t.Fatal(deleted, err)
	}
	if replay, err := write(CertificateWriteRequest{Operation: "delete", ID: created.ID, Revision: 3, IdempotencyKey: "delete-1"}); err != nil || !replay.Replayed || !replay.Deleted {
		t.Fatal(replay, err)
	}
	if items, _ := s.Certificates(); len(items) != 0 {
		t.Fatal(items)
	}
	var keyed int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action LIKE 'certificate_%' AND (idempotency_key IS NULL OR idempotency_key='' OR request_digest IS NULL OR request_digest='')`).Scan(&keyed); err != nil || keyed != 0 {
		t.Fatalf("%d certificate audit rows lack a key or request digest (%v)", keyed, err)
	}
}
