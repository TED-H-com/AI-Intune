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

// Every fleet read walks stored credential evidence, so one device cannot
// store more of it than an agent ever reports.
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
	if err := s.RecordObservation("cred-bound", b, now.Add(3*time.Second)); err != nil {
		t.Fatalf("%d credentials refused: %v", len(b.Credentials), err)
	}
}
