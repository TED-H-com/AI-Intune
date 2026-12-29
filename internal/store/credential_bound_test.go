package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// Every fleet read walks stored credential evidence, so a batch and each
// credential in it are bounded.
func TestRecordObservationBoundsCredentialEvidence(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.UpsertMachine(Machine{MachineID: "cred-bound", DisplayName: "Example", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	mtime := now.Add(-time.Hour)
	sized := func(n int) model.Credential {
		t.Helper()
		c := model.Credential{Provider: "claude", Status: model.CredConfigured, FileMTime: &mtime, Note: "x"}
		base, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		c.Note = strings.Repeat("x", n-len(base)+1)
		got, err := json.Marshal(c)
		if err != nil || len(got) != n {
			t.Fatalf("credential sized %d bytes, want %d: %v", len(got), n, err)
		}
		return c
	}
	rows := func() int {
		t.Helper()
		var n int
		if err := s.rdb.QueryRow(`SELECT COUNT(*) FROM observed_state WHERE machine_id = 'cred-bound'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	b := model.ObservationBatch{MeasuredAt: now, Credentials: []model.Credential{sized(model.MaxCredentialBytes)}}
	if err := s.RecordObservation("cred-bound", b, now); err != nil {
		t.Fatalf("credential of %d bytes refused: %v", model.MaxCredentialBytes, err)
	}
	stored := rows()

	b.Credentials = []model.Credential{sized(model.MaxCredentialBytes + 1)}
	if err := s.RecordObservation("cred-bound", b, now.Add(time.Second)); !errors.Is(err, model.ErrInvalidCredential) {
		t.Fatalf("credential of %d bytes: %v, want ErrInvalidCredential", model.MaxCredentialBytes+1, err)
	}
	if got := rows(); got != stored {
		t.Fatalf("refused batch stored %d rows", got-stored)
	}

	b.Credentials = make([]model.Credential, model.MaxCredentialsPerBatch+1)
	for i := range b.Credentials {
		b.Credentials[i] = model.Credential{Provider: fmt.Sprintf("provider-%d", i), Status: model.CredConfigured}
	}
	if err := s.RecordObservation("cred-bound", b, now.Add(2*time.Second)); !errors.Is(err, model.ErrInvalidCredential) {
		t.Fatalf("%d credentials: %v, want ErrInvalidCredential", len(b.Credentials), err)
	}
	if got := rows(); got != stored {
		t.Fatalf("refused batch stored %d rows", got-stored)
	}
	b.Credentials = b.Credentials[:model.MaxCredentialsPerBatch]
	// The device's stored provider plus 63 new ones keeps it at the cap.
	b.Credentials[0].Provider = "claude"
	if err := s.RecordObservation("cred-bound", b, now.Add(3*time.Second)); err != nil {
		t.Fatalf("%d credentials refused: %v", len(b.Credentials), err)
	}
}

// A device keeps at most MaxCredentialsPerBatch providers, so naming new
// providers batch after batch cannot grow what every fleet read walks.
func TestRecordObservationCapsCredentialProvidersPerDevice(t *testing.T) {
	s := newTestStore(t)
	at := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"cred-cap", "cred-dup", "cred-earlier"} {
		if err := s.UpsertMachine(Machine{MachineID: id, DisplayName: "Example", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(id string) int {
		t.Helper()
		var n int
		if err := s.rdb.QueryRow(`SELECT COUNT(*) FROM observed_state WHERE machine_id = ?`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	record := func(id string, status model.CredStatus, providers ...string) error {
		cs := make([]model.Credential, len(providers))
		for i, p := range providers {
			cs[i] = model.Credential{Provider: p, Status: status}
		}
		at = at.Add(time.Second)
		return s.RecordObservation(id, model.ObservationBatch{MeasuredAt: at, Credentials: cs}, at)
	}

	full := make([]string, model.MaxCredentialsPerBatch)
	for i := range full {
		full[i] = fmt.Sprintf("provider-%d", i)
	}
	if err := record("cred-cap", model.CredConfigured, full[:10]...); err != nil {
		t.Fatalf("10 providers refused: %v", err)
	}
	if err := record("cred-cap", model.CredConfigured, full[5:]...); err != nil {
		t.Fatalf("providers up to the device's %dth refused: %v", len(full), err)
	}
	stored := rows("cred-cap")
	if err := record("cred-cap", model.CredConfigured, "provider-new"); !errors.Is(err, model.ErrInvalidCredential) {
		t.Fatalf("the device's %dth provider: %v, want ErrInvalidCredential", len(full)+1, err)
	}
	if err := record("cred-cap", model.CredExpired, "provider-0", "provider-new"); !errors.Is(err, model.ErrInvalidCredential) {
		t.Fatalf("a stored and a new provider: %v, want ErrInvalidCredential", err)
	}
	if got := rows("cred-cap"); got != stored {
		t.Fatalf("refused batches stored %d rows", got-stored)
	}
	if err := record("cred-cap", model.CredExpired, full...); err != nil {
		t.Fatalf("the device's own %d providers refused: %v", len(full), err)
	}
	if err := record("cred-cap", model.CredExpired, "provider-0"); err != nil {
		t.Fatalf("one of the device's providers refused: %v", err)
	}

	// A ledger an earlier Hub wrote can hold more providers than the cap: the
	// device still reports the ones it has, and cannot add another.
	earlier := at.Format(time.RFC3339)
	for i := 0; i < model.MaxCredentialsPerBatch+6; i++ {
		if _, err := s.db.Exec(`INSERT INTO observed_state(observation_id,machine_id,measured_at,received_at,kind,subject,payload,source)
			VALUES(?,?,?,?,?,?,?,?)`, fmt.Sprintf("earlier-%d", i), "cred-earlier", earlier, earlier, KindCredential,
			fmt.Sprintf("provider-%d", i), `{"provider":"x","status":"configured"}`, SourceAgentMeasurement); err != nil {
			t.Fatal(err)
		}
	}
	if err := record("cred-earlier", model.CredExpired, "provider-0", "provider-1", "provider-69"); err != nil {
		t.Fatalf("providers a device over the cap already has refused: %v", err)
	}
	stored = rows("cred-earlier")
	if err := record("cred-earlier", model.CredExpired, "provider-0", "provider-new"); !errors.Is(err, model.ErrInvalidCredential) {
		t.Fatalf("a new provider on a device over the cap: %v, want ErrInvalidCredential", err)
	}
	if got := rows("cred-earlier"); got != stored {
		t.Fatalf("refused batch stored %d rows", got-stored)
	}

	before := rows("cred-dup")
	if err := record("cred-dup", model.CredConfigured, "claude", "claude"); !errors.Is(err, model.ErrInvalidCredential) {
		t.Fatalf("a provider named twice: %v, want ErrInvalidCredential", err)
	}
	if got := rows("cred-dup"); got != before {
		t.Fatalf("refused batch stored %d rows", got-before)
	}
	if err := record("cred-dup", model.CredConfigured, "claude"); err != nil {
		t.Fatalf("one provider refused: %v", err)
	}
}
