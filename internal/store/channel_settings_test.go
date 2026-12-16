package store

import (
	"context"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/channels"
)

// TestChannelSettingsWritesTakeTheSafeWritePattern walks one change of each
// kind the channels page makes through the shared revision: each change
// moves it on, a resent key replays, a form read before another change is
// refused, and every outcome leaves an audit row.
func TestChannelSettingsWritesTakeTheSafeWritePattern(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.UpsertMachine(Machine{MachineID: "machine-example", DisplayName: "Example", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	account, err := s.CreateFirstAdmin("admin", "long-test-password")
	if err != nil {
		t.Fatal(err)
	}
	revision, err := s.ChannelSettingsRevision()
	if err != nil || revision != 1 {
		t.Fatalf("unchanged settings read as revision %d, %v; want 1", revision, err)
	}
	webhook := channels.Config{ID: "example", Kind: "webhook", URLRef: "env://EXAMPLE_URL"}
	bot := ChannelBot{Name: "example-bot", Kind: "discord", MachineID: "machine-example", AgentType: "hermes", TokenRef: "env://EXAMPLE_TOKEN", Status: "active"}
	user := ChatUser{ChannelID: "example", UserID: "123", AccountID: account.AccountID}
	steps := []ChannelSettingsChange{
		{Operation: "save", Channel: webhook},
		{Operation: "bind", Channel: channels.Config{ID: "example"}, MachineID: "machine-example"},
		{Operation: "bot-save", Bot: bot},
		{Operation: "allow-save", User: user},
		{Operation: "allow-remove", User: ChatUser{ChannelID: "example", UserID: "123"}},
		{Operation: "bot-remove", Bot: ChannelBot{Name: "example-bot"}},
		{Operation: "unbind", Channel: channels.Config{ID: "example"}, MachineID: "machine-example"},
	}
	for i, step := range steps {
		step.IdempotencyKey = "channels-step-" + step.Operation
		step.ExpectedRevision = revision
		step.Audit = AuditEntry{At: now}
		out, err := s.WriteChannelSettings(ctx, step)
		if err != nil || out.Revision != revision+1 || out.Replayed {
			t.Fatalf("step %d %s: %+v %v", i, step.Operation, out, err)
		}
		again, err := s.WriteChannelSettings(ctx, step)
		if err != nil || !again.Replayed || again.Revision != out.Revision {
			t.Fatalf("step %d %s replay: %+v %v", i, step.Operation, again, err)
		}
		revision = out.Revision
		if current, err := s.ChannelSettingsRevision(); err != nil || current != revision {
			t.Fatalf("step %d %s: revision %d %v, want %d", i, step.Operation, current, err, revision)
		}
	}
	// A form read before the last change is refused and changes nothing.
	stale := ChannelSettingsChange{Operation: "remove", Channel: channels.Config{ID: "example"}, IdempotencyKey: "channels-stale", ExpectedRevision: revision - 1, Audit: AuditEntry{At: now}}
	if _, err := s.WriteChannelSettings(ctx, stale); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale form: %v, want %s", err, OperatorCodeRevisionConflict)
	}
	if configs, err := s.Channels(); err != nil || len(configs) != 1 {
		t.Fatalf("stale remove changed the channels: %+v %v", configs, err)
	}
	// The same key with different values is refused, not replayed.
	reused := steps[0]
	reused.IdempotencyKey, reused.ExpectedRevision, reused.Channel.URLRef = "channels-step-save", 1, "env://OTHER_URL"
	if _, err := s.WriteChannelSettings(ctx, reused); operatorCode(err) != OperatorCodeIdempotencyConflict {
		t.Fatalf("reused key: %v, want %s", err, OperatorCodeIdempotencyConflict)
	}
	if _, err := s.WriteChannelSettings(ctx, ChannelSettingsChange{Operation: "save", Channel: webhook, IdempotencyKey: "channels-no-revision"}); operatorCode(err) != OperatorCodePreconditionRequired {
		t.Fatalf("no revision: %v, want %s", err, OperatorCodePreconditionRequired)
	}
	if _, err := s.WriteChannelSettings(ctx, ChannelSettingsChange{Operation: "save", Channel: webhook, ExpectedRevision: revision}); operatorCode(err) != OperatorCodeIdempotencyKeyRequired {
		t.Fatalf("no key: %v, want %s", err, OperatorCodeIdempotencyKeyRequired)
	}
	// Each destination change, bot change and allowlist change keeps the
	// replays and the refusals in the audit log (a request with no key is
	// refused before it is read); allowlist rows use their own action, and
	// say which kind of change went ahead.
	if ok, failed := auditRows(t, s, AuditChannelManage); ok != 10 || failed != 3 {
		t.Errorf("channel audit rows ok=%d failed=%d, want 10 and 3", ok, failed)
	}
	if ok, failed := auditRows(t, s, AuditChatAllowlist); ok != 4 || failed != 0 {
		t.Errorf("allowlist audit rows ok=%d failed=%d, want 4 and 0", ok, failed)
	}
	var details []string
	rows, err := s.DB().Query(`SELECT detail FROM audit_log WHERE action=? AND outcome='ok' ORDER BY rowid`, string(AuditChatAllowlist))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if len(details) != 4 || details[0] != "identity mapping updated" || details[2] != "identity mapping removed" {
		t.Errorf("allowlist audit details = %q", details)
	}
	entries, err := s.Audit("", 100)
	if err != nil {
		t.Fatal(err)
	}
	readable := false
	for _, entry := range entries {
		if entry.Action == AuditChatAllowlist {
			readable = true
		}
	}
	if !readable {
		t.Error("allowlist audit rows are not read back with their action")
	}
}

// TestChannelSettingsRefusalsAreCodes checks that a change the tables would
// reject is refused with a code and an audit row, and leaves the revision.
func TestChannelSettingsRefusalsAreCodes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.UpsertMachine(Machine{MachineID: "machine-example", DisplayName: "Example", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteChannelSettings(ctx, ChannelSettingsChange{Operation: "save", Channel: channels.Config{ID: "example", Kind: "webhook", URLRef: "env://EXAMPLE_URL"}, IdempotencyKey: "setup", ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteChannelSettings(ctx, ChannelSettingsChange{Operation: "bind", Channel: channels.Config{ID: "example"}, MachineID: "machine-example", IdempotencyKey: "setup-bind", ExpectedRevision: 2}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		change ChannelSettingsChange
		code   string
	}{
		{"bad channel name", ChannelSettingsChange{Operation: "save", Channel: channels.Config{ID: "bad name!", Kind: "webhook"}}, OperatorCodeChannelInvalid},
		{"unknown operation", ChannelSettingsChange{Operation: "rename", Channel: channels.Config{ID: "example"}}, OperatorCodeChannelInvalid},
		{"test is not a settings change", ChannelSettingsChange{Operation: "test", Channel: channels.Config{ID: "example"}}, OperatorCodeChannelInvalid},
		{"binding to a channel that is not set up", ChannelSettingsChange{Operation: "bind", Channel: channels.Config{ID: "missing"}, MachineID: "machine-example"}, OperatorCodeChannelNotFound},
		{"binding to a machine that is not enrolled", ChannelSettingsChange{Operation: "bind", Channel: channels.Config{ID: "example"}, MachineID: "missing"}, OperatorCodeMachineNotFound},
		{"binding twice", ChannelSettingsChange{Operation: "bind", Channel: channels.Config{ID: "example"}, MachineID: "machine-example"}, OperatorCodeChannelInvalid},
		{"bot with no token reference", ChannelSettingsChange{Operation: "bot-save", Bot: ChannelBot{Name: "bot", Kind: "telegram", MachineID: "machine-example", AgentType: "hermes", Status: "active"}}, OperatorCodeChannelInvalid},
		{"bot on a machine that is not enrolled", ChannelSettingsChange{Operation: "bot-save", Bot: ChannelBot{Name: "bot", Kind: "telegram", MachineID: "missing", AgentType: "hermes", Status: "active", TokenRef: "env://EXAMPLE_TOKEN"}}, OperatorCodeMachineNotFound},
		{"user mapping for no account", ChannelSettingsChange{Operation: "allow-save", User: ChatUser{ChannelID: "example", UserID: "1", AccountID: "missing"}}, OperatorCodeChannelInvalid},
		{"user mapping with no user", ChannelSettingsChange{Operation: "allow-save", User: ChatUser{ChannelID: "example"}}, OperatorCodeChannelInvalid},
	} {
		c.change.IdempotencyKey, c.change.ExpectedRevision = "refusal-"+c.name, 3
		if _, err := s.WriteChannelSettings(ctx, c.change); operatorCode(err) != c.code {
			t.Errorf("%s: %v, want %s", c.name, err, c.code)
		}
	}
	if revision, err := s.ChannelSettingsRevision(); err != nil || revision != 3 {
		t.Errorf("refusals moved the revision to %d, %v; want 3", revision, err)
	}
	if _, failed := auditRows(t, s, AuditChannelManage); failed != 8 {
		t.Errorf("channel refusals audited %d times, want 8", failed)
	}
	if _, failed := auditRows(t, s, AuditChatAllowlist); failed != 2 {
		t.Errorf("allowlist refusals audited %d times, want 2", failed)
	}
}

// TestChannelChangesOutsideTheConsoleMoveTheRevision checks that a change
// made by the older Store calls still refuses a form read before it.
func TestChannelChangesOutsideTheConsoleMoveTheRevision(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.MutateChannel(ctx, "save", channels.Config{ID: "example", Kind: "webhook", URLRef: "env://EXAMPLE_URL"}, "", AuditEntry{}); err != nil {
		t.Fatal(err)
	}
	if revision, err := s.ChannelSettingsRevision(); err != nil || revision != 2 {
		t.Fatalf("after MutateChannel: revision %d %v, want 2", revision, err)
	}
	if _, err := s.WriteChannelSettings(ctx, ChannelSettingsChange{Operation: "remove", Channel: channels.Config{ID: "example"}, IdempotencyKey: "read-before", ExpectedRevision: 1}); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("form read before MutateChannel: %v, want %s", err, OperatorCodeRevisionConflict)
	}
}
