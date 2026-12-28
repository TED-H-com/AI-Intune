package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/ledgerlock"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// lifecycleLoseAnswer lets the Hub decide every request, then cuts short the
// answer to the next PUT while lose is set, as when the connection drops after
// the Hub has decided.
func lifecycleLoseAnswer(next http.Handler, lose *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || !lose.CompareAndSwap(true, false) {
			next.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		body := rec.Body.Bytes()
		for name, values := range rec.Header() {
			w.Header()[name] = values
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(rec.Code)
		_, _ = w.Write(body[:len(body)/2])
	})
}

// lifecycleRetryCommand returns the one command an unanswered apply prints
// after "Retry: ".
func lifecycleRetryCommand(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("apply returned no error; want an unanswered apply")
	}
	_, command, found := strings.Cut(err.Error(), "\nRetry: ")
	if !found || strings.Contains(command, "\n") {
		t.Fatalf("error has no single Retry command: %q", err)
	}
	return command
}

// lifecycleCommandArgs splits a printed command the way a POSIX shell splits
// single-quoted words, without the leading "clawctl-hub machine".
func lifecycleCommandArgs(t *testing.T, command string) []string {
	t.Helper()
	rest, found := strings.CutPrefix(command, "clawctl-hub machine ")
	if !found {
		t.Fatalf("command does not start with clawctl-hub machine: %q", command)
	}
	var args []string
	var word strings.Builder
	inWord, quoted := false, false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		switch {
		case quoted && c == '\'':
			quoted = false
		case quoted:
			word.WriteByte(c)
		case c == '\'':
			quoted, inWord = true, true
		case c == '\\' && i+1 < len(rest):
			i++
			word.WriteByte(rest[i])
			inWord = true
		case c == ' ':
			if inWord {
				args = append(args, word.String())
				word.Reset()
				inWord = false
			}
		case strings.IndexByte("\"$`;&|<>()*?[]{}#~!\\\t\n", c) >= 0:
			t.Fatalf("command has an unquoted shell character %q: %q", c, command)
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if quoted {
		t.Fatalf("command leaves a quote open: %q", command)
	}
	if inWord {
		args = append(args, word.String())
	}
	return args
}

// lifecycleApplyArgs runs the Apply line of a preview with REASON replaced.
func lifecycleApplyArgs(t *testing.T, preview, reason string) []string {
	t.Helper()
	_, line, found := strings.Cut(preview, "\nApply: ")
	if !found || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Fatalf("preview does not end with one Apply command: %q", preview)
	}
	args := lifecycleCommandArgs(t, strings.TrimSuffix(line, "\n"))
	for i := range args {
		if args[i] == "--reason" && i+1 < len(args) && args[i+1] == "REASON" {
			args[i+1] = reason
			return args
		}
	}
	t.Fatalf("Apply command has no --reason REASON: %q", line)
	return nil
}

func lifecycleFlag(t *testing.T, args []string, name string) string {
	t.Helper()
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	t.Fatalf("command %q has no %s", args, name)
	return ""
}

func lifecyclePreviewDigest(t *testing.T, deps machineCommandDeps, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), append(append([]string(nil), args...), "--preview", "--json"),
		&out, &errOut, deps); err != nil {
		t.Fatalf("lifecycle JSON preview: %v; stderr=%s", err, errOut.String())
	}
	var preview struct {
		PreviewDigest string `json:"preview_digest"`
	}
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || !validLifecycleRetryDigest(preview.PreviewDigest) {
		t.Fatalf("lifecycle JSON preview digest=%q err=%v", preview.PreviewDigest, err)
	}
	return preview.PreviewDigest
}

// assertLifecycleOneSentence pins the whole apply output: one sentence on
// stdout, nothing on stderr, and none of the request's protocol words.
func assertLifecycleOneSentence(t *testing.T, out, errOut, want string) {
	t.Helper()
	if out != want || errOut != "" {
		t.Fatalf("apply output=%q stderr=%q, want %q and no stderr", out, errOut, want)
	}
	for _, word := range []string{"revision", "etag", "digest", "idempotency", "denominator", "coordinates", "replayed", "no-op", "retry"} {
		if strings.Contains(strings.ToLower(out), word) {
			t.Fatalf("apply output %q contains %q", out, word)
		}
	}
}

func insertMachineLifecycleCLIOpenSession(t *testing.T, st *store.Store, machineID, sessionID string) {
	t.Helper()
	if _, err := st.DB().Exec(`INSERT INTO agent_sessions
		(session_id,machine_id,operator_tailnet_user_id,operator_tailnet_user_login,opened_at)
		VALUES (?,?,?,?,?)`, sessionID, machineID, "cli-user", "cli@example.com", time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
}

func lifecycleCallRecorder(next http.Handler) (http.Handler, func() []string, func()) {
	var mu sync.Mutex
	var calls []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		next.ServeHTTP(w, r)
	})
	got := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), calls...)
	}
	reset := func() {
		mu.Lock()
		calls = nil
		mu.Unlock()
	}
	return handler, got, reset
}

func TestMachineLifecycleCLIHTTPPreviewApplyAndLostAnswerRetry(t *testing.T) {
	f := observedOperatorFixture(t)
	recorder, calls, _ := lifecycleCallRecorder(f.mux)
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(recorder, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	missingDB := filepath.Join(t.TempDir(), "must-not-be-created.sqlite")
	t.Setenv("CLAWCTL_DB", missingDB)
	id := f.machine.id
	lifecyclePath := "/v1/operator/machines/" + id + "/lifecycle"

	var readOut, readErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", id,
	}, &readOut, &readErr, deps); err != nil {
		t.Fatalf("HTTP lifecycle read: %v; stderr=%s", err, readErr.String())
	}
	for _, want := range []string{"HTTP operator API", "cnode-operator", "lifecycle=active", "revision=0", "ETag="} {
		if !strings.Contains(readOut.String(), want) {
			t.Fatalf("HTTP lifecycle read missing %q: %q", want, readOut.String())
		}
	}
	if strings.Contains(readOut.String(), "expected=") {
		t.Fatalf("HTTP lifecycle read exposed legacy expected: %q", readOut.String())
	}
	if readErr.Len() != 0 {
		t.Fatalf("HTTP lifecycle read wrote stderr: %q", readErr.String())
	}
	insertMachineLifecycleCLIOpenSession(t, f.store, id, "cli-preview-open")

	var previewOut, previewErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", id, "--set", "retired", "--preview",
	}, &previewOut, &previewErr, deps); err != nil {
		t.Fatalf("HTTP lifecycle preview: %v; stderr=%s", err, previewErr.String())
	}
	wantPreview := "Device cnode-operator (" + id + ")\n" +
		"It leaves the device total.\n" +
		"Its agent can no longer sign in.\n" +
		"Its history is kept.\n" +
		"Its open terminal session ends.\n" +
		"Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set retired --reason REASON --confirm-name 'cnode-operator' --hub-url '" + base + "'\n"
	if previewOut.String() != wantPreview || previewErr.Len() != 0 {
		t.Fatalf("HTTP lifecycle preview=%q stderr=%q, want %q", previewOut.String(), previewErr.String(), wantPreview)
	}
	machine, err := f.store.GetMachine(id)
	if err != nil || machine.RetiredAt != nil || machine.LifecycleRevision != 0 {
		t.Fatalf("preview changed lifecycle: machine=%+v err=%v", machine, err)
	}
	digest := lifecyclePreviewDigest(t, deps, "lifecycle", "--hub-url", base, "--machine", id, "--set", "retired")

	// The printed Apply command runs as shown; the Hub decides, and its answer is lost.
	lose.Store(true)
	var applyOut, applyErr bytes.Buffer
	err = runMachineCommandWithDeps(t.Context(), lifecycleApplyArgs(t, previewOut.String(), "planned CLI retirement"),
		&applyOut, &applyErr, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	key := lifecycleFlag(t, retryArgs, "--idempotency-key")
	wantErr := "Retire unconfirmed. operator client: read response: unexpected EOF\n" +
		"Retry: clawctl-hub machine lifecycle --machine '" + id + "' --set retired --reason 'planned CLI retirement'" +
		" --confirm-name 'cnode-operator' --idempotency-key '" + key + "' --expected-revision 0 --preview-digest " + digest +
		" --hub-url '" + base + "'"
	if err.Error() != wantErr || !strings.HasPrefix(key, "cli-machine-lifecycle-") {
		t.Fatalf("unanswered apply error=%q, want %q", err, wantErr)
	}
	if applyOut.Len() != 0 || applyErr.Len() != 0 {
		t.Fatalf("unanswered apply printed out=%q stderr=%q", applyOut.String(), applyErr.String())
	}
	machine, err = f.store.GetMachine(id)
	if err != nil || machine.RetiredAt == nil || machine.LifecycleRevision != 1 {
		t.Fatalf("Hub did not decide the unanswered apply: machine=%+v err=%v", machine, err)
	}

	// The printed retry asks again with the same key and states the outcome.
	var retryOut, retryErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &retryOut, &retryErr, deps); err != nil {
		t.Fatalf("HTTP lifecycle retry: %v; stderr=%s", err, retryErr.String())
	}
	assertLifecycleOneSentence(t, retryOut.String(), retryErr.String(), "Retired cnode-operator ("+id+").\n")

	machine, err = f.store.GetMachine(id)
	if err != nil || machine.RetiredAt == nil || machine.LifecycleRevision != 1 {
		t.Fatalf("HTTP apply/retry projection=%+v err=%v", machine, err)
	}
	var ledgerRows int
	if err := f.store.DB().QueryRow(
		`SELECT COUNT(*) FROM operator_idempotency WHERE idempotency_key=?`, key,
	).Scan(&ledgerRows); err != nil || ledgerRows != 1 {
		t.Fatalf("HTTP apply/retry ledger rows=%d err=%v", ledgerRows, err)
	}
	entries, err := f.store.Audit(id, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("HTTP apply/retry audit=%+v err=%v", entries, err)
	}
	for _, entry := range entries {
		if entry.Action != store.AuditMachineLifecycle || !entry.OK || entry.IdempotencyKey != key ||
			entry.UserAgent != operatorclient.UserAgent || entry.SourceKind != "operator-api" {
			t.Fatalf("HTTP lifecycle CLI audit provenance=%+v", entry)
		}
	}

	wantCalls := []string{
		"GET " + lifecyclePath,
		"GET " + lifecyclePath,
		"POST " + lifecyclePath + "-preview",
		"GET " + lifecyclePath,
		"POST " + lifecyclePath + "-preview",
		"GET " + lifecyclePath,
		"POST " + lifecyclePath + "-preview",
		"PUT " + lifecyclePath,
		"PUT " + lifecyclePath,
		// The retry compares the recorded outcome with the current state.
		"GET " + lifecyclePath,
	}
	if got := calls(); strings.Join(got, "\n") != strings.Join(wantCalls, "\n") {
		t.Fatalf("HTTP lifecycle CLI calls=%v, want %v", got, wantCalls)
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HTTP lifecycle CLI touched fallback DB: %v", err)
	}
}

func TestMachineLifecycleCLIPreviewStatesEachEffect(t *testing.T) {
	type target struct{ id, name string }
	ticketDevice := func(t *testing.T, f *jobsFixture, retire bool) target {
		id, _, err := f.store.CreateEnrollTokenFor("sample-host-2", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if retire {
			if err := f.store.RetireMachine(id, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}
		return target{id, "sample-host-2"}
	}
	retired := func(t *testing.T, f *jobsFixture) target {
		if err := f.store.RetireMachine(f.machine.id, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		return target{f.machine.id, "cnode-operator"}
	}
	apply := func(id, desired, name, base string) string {
		return "Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set " + desired +
			" --reason REASON --confirm-name '" + name + "' --hub-url '" + base + "'\n"
	}
	tests := []struct {
		name    string
		desired store.MachineLifecycleState
		prepare func(*testing.T, *jobsFixture) target
		want    func(id, base string) string
	}{
		{
			name: "retire", desired: store.MachineLifecycleRetired,
			want: func(id, base string) string {
				return "Device cnode-operator (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
					"Its history is kept.\n" + apply(id, "retired", "cnode-operator", base)
			},
		},
		{
			name: "restore", desired: store.MachineLifecycleActive,
			prepare: func(t *testing.T, f *jobsFixture) target {
				got := retired(t, f)
				insertMachineLifecycleCLIOpenSession(t, f.store, got.id, "cli-restore-open")
				return got
			},
			want: func(id, base string) string {
				return "Device cnode-operator (" + id + ")\nIt returns to the device total.\nIts agent can sign in again.\n" +
					"Its history is kept.\n" + "Current findings return as new Attention items after five minutes.\n" + apply(id, "active", "cnode-operator", base)
			},
		},
		{
			name: "retire with Attention items", desired: store.MachineLifecycleRetired,
			prepare: func(t *testing.T, f *jobsFixture) target {
				until := time.Now().UTC().Add(time.Hour)
				insertLifecycleCLIAttentionItem(t, f.store, f.machine.id, "open", "", until)
				insertLifecycleCLIAttentionItem(t, f.store, f.machine.id, "deferred", "deferred", until)
				insertLifecycleCLIAttentionItem(t, f.store, f.machine.id, "acknowledged", "acknowledged", until)
				return target{f.machine.id, "cnode-operator"}
			},
			want: func(id, base string) string {
				return "Device cnode-operator (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
					"Its history is kept.\nCloses 3 Attention items (1 needing action, 2 acknowledged or deferred).\n" +
					apply(id, "retired", "cnode-operator", base)
			},
		},
		{
			name: "retire with a pending ticket", desired: store.MachineLifecycleRetired,
			prepare: func(t *testing.T, f *jobsFixture) target { return ticketDevice(t, f, false) },
			want: func(id, base string) string {
				return "Device sample-host-2 (" + id + ")\nIt leaves the device total.\nIts history is kept.\n" +
					"Its pending enrollment ticket cannot be used while it is retired.\n" + apply(id, "retired", "sample-host-2", base)
			},
		},
		{
			name: "restore with a pending ticket", desired: store.MachineLifecycleActive,
			prepare: func(t *testing.T, f *jobsFixture) target { return ticketDevice(t, f, true) },
			want: func(id, base string) string {
				return "Device sample-host-2 (" + id + ")\nIt returns to the device total.\nIts history is kept.\n" +
					"Its pending enrollment ticket can be used again.\n" + "Current findings return as new Attention items after five minutes.\n" +
					apply(id, "active", "sample-host-2", base)
			},
		},
		{
			name: "already retired", desired: store.MachineLifecycleRetired, prepare: retired,
			want: func(_, _ string) string { return "No change: cnode-operator is already retired.\n" },
		},
		{
			name: "already in service", desired: store.MachineLifecycleActive,
			want: func(_, _ string) string { return "No change: cnode-operator is already in service.\n" },
		},
		{
			name: "running job", desired: store.MachineLifecycleRetired,
			prepare: func(t *testing.T, f *jobsFixture) target {
				f.newJob(t, "sha256:a")
				return target{f.machine.id, "cnode-operator"}
			},
			want: func(id, _ string) string {
				return "Device cnode-operator (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
					"Its history is kept.\nThis device has jobs that are still running. Retire it after they end.\n"
			},
		},
		{
			name: "queued device action", desired: store.MachineLifecycleRetired,
			prepare: func(t *testing.T, f *jobsFixture) target {
				f.newJobWithSpec(t, "sha256:a", store.OperatorDiagnosticNoopSpec)
				return target{f.machine.id, "cnode-operator"}
			},
			want: func(id, base string) string {
				return "Device cnode-operator (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
					"Its history is kept.\nWithdraws 1 queued job that has not started.\n" + apply(id, "retired", "cnode-operator", base)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := observedOperatorFixture(t)
			got := target{f.machine.id, "cnode-operator"}
			if test.prepare != nil {
				got = test.prepare(t, &f)
			}
			before, err := f.store.GetMachine(got.id)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(f.mux)
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			var out, errOut bytes.Buffer
			if err := runMachineCommandWithDeps(t.Context(), []string{
				"lifecycle", "--hub-url", base, "--machine", got.id, "--set", string(test.desired), "--preview",
			}, &out, &errOut, deps); err != nil {
				t.Fatalf("lifecycle preview: %v; stderr=%s", err, errOut.String())
			}
			if want := test.want(got.id, base); out.String() != want || errOut.Len() != 0 {
				t.Fatalf("lifecycle preview=%q stderr=%q, want %q", out.String(), errOut.String(), want)
			}
			after, err := f.store.GetMachine(got.id)
			if err != nil || after.LifecycleRevision != before.LifecycleRevision || (after.RetiredAt == nil) != (before.RetiredAt == nil) {
				t.Fatalf("preview changed lifecycle: before=%+v after=%+v err=%v", before, after, err)
			}
		})
	}
}

func TestMachineLifecycleCLIApplyPrintsOneSentence(t *testing.T) {
	tests := []struct {
		name        string
		desired     store.MachineLifecycleState
		retireFirst bool
		want        string
		retired     bool
		revision    int64
	}{
		{name: "retire with an open terminal session", desired: store.MachineLifecycleRetired,
			want: "Retired cnode-operator (%s).\n", retired: true, revision: 1},
		{name: "restore", desired: store.MachineLifecycleActive, retireFirst: true,
			want: "Restored cnode-operator (%s).\n", retired: false, revision: 2},
		{name: "already retired", desired: store.MachineLifecycleRetired, retireFirst: true,
			want: "No change: cnode-operator is already retired.\n", retired: true, revision: 1},
		{name: "already in service", desired: store.MachineLifecycleActive,
			want: "No change: cnode-operator is already in service.\n", retired: false, revision: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := observedOperatorFixture(t)
			if test.retireFirst {
				if err := f.store.RetireMachine(f.machine.id, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			insertMachineLifecycleCLIOpenSession(t, f.store, f.machine.id, "cli-apply-open")
			server := httptest.NewServer(f.mux)
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			var out, errOut bytes.Buffer
			if err := runMachineCommandWithDeps(t.Context(), []string{
				"lifecycle", "--hub-url", base, "--machine", f.machine.id,
				"--set", string(test.desired), "--confirm-name", "cnode-operator", "--reason", "one sentence",
			}, &out, &errOut, deps); err != nil {
				t.Fatalf("lifecycle apply: %v; stderr=%s", err, errOut.String())
			}
			want := strings.ReplaceAll(test.want, "%s", f.machine.id)
			assertLifecycleOneSentence(t, out.String(), errOut.String(), want)
			machine, err := f.store.GetMachine(f.machine.id)
			if err != nil || (machine.RetiredAt != nil) != test.retired || machine.LifecycleRevision != test.revision {
				t.Fatalf("lifecycle apply projection=%+v err=%v", machine, err)
			}
		})
	}
}

func TestMachineLifecycleCLIRefusalsSayNothingChanged(t *testing.T) {
	const mismatch = "operator API HTTP 400 CONFIRMATION_MISMATCH: confirm_display_name must match the current display name exactly."
	tests := []struct {
		name        string
		desired     store.MachineLifecycleState
		retireFirst bool
		confirm     string
		answer      func(http.ResponseWriter)
		want        string
	}{
		{name: "wrong name", desired: store.MachineLifecycleRetired, confirm: "wrong-name",
			want: "Retire refused. Nothing changed. " + mismatch},
		{name: "wrong name on restore", desired: store.MachineLifecycleActive, retireFirst: true, confirm: "wrong-name",
			want: "Restore refused. Nothing changed. " + mismatch},
		{name: "busy Hub", desired: store.MachineLifecycleRetired, confirm: "cnode-operator",
			answer: func(w http.ResponseWriter) {
				writeErr(w, http.StatusServiceUnavailable, model.ErrHubBusy, "the hub is busy; retry shortly")
			},
			want: "Retire refused. Nothing changed. operator API HTTP 503 HUB_BUSY: the hub is busy; retry shortly"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := observedOperatorFixture(t)
			if test.retireFirst {
				if err := f.store.RetireMachine(f.machine.id, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			before, err := f.store.GetMachine(f.machine.id)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut && test.answer != nil {
					test.answer(w)
					return
				}
				f.mux.ServeHTTP(w, r)
			}))
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			var out, errOut bytes.Buffer
			err = runMachineCommandWithDeps(t.Context(), []string{
				"lifecycle", "--hub-url", base, "--machine", f.machine.id,
				"--set", string(test.desired), "--confirm-name", test.confirm, "--reason", "refusal wording",
			}, &out, &errOut, deps)
			if err == nil || err.Error() != test.want {
				t.Fatalf("lifecycle refusal=%v, want %q", err, test.want)
			}
			var apiErr *operatorclient.APIError
			if !errors.As(err, &apiErr) || apiErr.Replayed {
				t.Fatalf("lifecycle refusal lost its API error: %T %v", err, err)
			}
			if out.Len() != 0 || errOut.Len() != 0 {
				t.Fatalf("lifecycle refusal printed out=%q stderr=%q", out.String(), errOut.String())
			}
			after, err := f.store.GetMachine(f.machine.id)
			if err != nil || after.LifecycleRevision != before.LifecycleRevision || (after.RetiredAt == nil) != (before.RetiredAt == nil) {
				t.Fatalf("lifecycle refusal changed machine: before=%+v after=%+v err=%v", before, after, err)
			}
		})
	}
}

func TestMachineLifecycleCLILostRestoreAnswerPrintsItsRetry(t *testing.T) {
	f := observedOperatorFixture(t)
	if err := f.store.RetireMachine(f.machine.id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(f.mux, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	id := f.machine.id
	digest := lifecyclePreviewDigest(t, deps, "lifecycle", "--hub-url", base, "--machine", id, "--set", "active")

	lose.Store(true)
	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", id,
		"--set", "active", "--confirm-name", "cnode-operator", "--reason", "back in service",
	}, &out, &errOut, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	key := lifecycleFlag(t, retryArgs, "--idempotency-key")
	want := "Restore unconfirmed. operator client: read response: unexpected EOF\n" +
		"Retry: clawctl-hub machine lifecycle --machine '" + id + "' --set active --reason 'back in service'" +
		" --confirm-name 'cnode-operator' --idempotency-key '" + key + "' --expected-revision 1 --preview-digest " + digest +
		" --hub-url '" + base + "'"
	if err.Error() != want || out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("unanswered restore error=%q out=%q stderr=%q, want %q", err, out.String(), errOut.String(), want)
	}
	var retryOut, retryErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &retryOut, &retryErr, deps); err != nil {
		t.Fatalf("restore retry: %v; stderr=%s", err, retryErr.String())
	}
	assertLifecycleOneSentence(t, retryOut.String(), retryErr.String(), "Restored cnode-operator ("+id+").\n")
	machine, err := f.store.GetMachine(id)
	if err != nil || machine.RetiredAt != nil || machine.LifecycleRevision != 2 {
		t.Fatalf("restore retry projection=%+v err=%v", machine, err)
	}
}

func TestMachineLifecycleCLIDiscoversHTTPByDefaultAndNeverTouchesDB(t *testing.T) {
	f := observedOperatorFixture(t)
	server := httptest.NewServer(f.mux)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	discoveryCalls := 0
	deps.discoverHubURL = func() (string, error) {
		discoveryCalls++
		return base, nil
	}
	deps.verifyHubStopped = func(context.Context, string) error {
		t.Fatal("default HTTP lifecycle mode checked local Hub state")
		return nil
	}
	deps.openDirectDB = func(string) (*store.Store, error) {
		t.Fatal("default HTTP lifecycle mode opened direct DB")
		return nil, nil
	}
	missingDB := filepath.Join(t.TempDir(), "must-not-be-created.sqlite")
	t.Setenv("CLAWCTL_DB", missingDB)

	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--machine", f.machine.id,
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("discovered lifecycle read: %v; stderr=%s", err, errOut.String())
	}
	if discoveryCalls != 1 || !strings.Contains(out.String(), "HTTP operator API") {
		t.Fatalf("default lifecycle discovery calls=%d output=%q", discoveryCalls, out.String())
	}
	// The Apply line of a discovered Hub names no transport, so it discovers again.
	var preview bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--machine", f.machine.id, "--set", "retired", "--preview",
	}, &preview, &errOut, deps); err != nil {
		t.Fatalf("discovered lifecycle preview: %v; stderr=%s", err, errOut.String())
	}
	wantApply := "\nApply: clawctl-hub machine lifecycle --machine '" + f.machine.id +
		"' --set retired --reason REASON --confirm-name 'cnode-operator'\n"
	if discoveryCalls != 2 || !strings.HasSuffix(preview.String(), wantApply) {
		t.Fatalf("discovered lifecycle preview calls=%d output=%q, want suffix %q", discoveryCalls, preview.String(), wantApply)
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("default HTTP lifecycle mode touched DB: %v", err)
	}
}

func TestMachineLifecycleCLIFailuresNeverFallBackToDB(t *testing.T) {
	t.Run("discovery", func(t *testing.T) {
		missingDB := filepath.Join(t.TempDir(), "must-not-be-created.sqlite")
		t.Setenv("CLAWCTL_DB", missingDB)
		deps := machineCommandDeps{
			discoverHubURL: func() (string, error) { return "", errors.New("discovery unavailable") },
			newOperatorClient: func(string) (*operatorclient.Client, error) {
				t.Fatal("failed discovery constructed HTTP client")
				return nil, nil
			},
			verifyHubStopped: func(context.Context, string) error {
				t.Fatal("failed discovery fell through to direct DB")
				return nil
			},
			openDirectDB: func(string) (*store.Store, error) {
				t.Fatal("failed discovery opened direct DB")
				return nil, nil
			},
		}
		var out, errOut bytes.Buffer
		err := runMachineCommandWithDeps(t.Context(), []string{
			"lifecycle", "--machine", "machine-id",
		}, &out, &errOut, deps)
		if err == nil || !strings.Contains(err.Error(), "discovery unavailable") {
			t.Fatalf("lifecycle discovery error=%v", err)
		}
		if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("lifecycle discovery failure created DB: %v", err)
		}
	})

	t.Run("HTTP response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"MAINTENANCE","message":"try later"}`))
		}))
		defer server.Close()
		base, deps := machineHTTPTestDeps(t, server)
		deps.verifyHubStopped = func(context.Context, string) error {
			t.Fatal("HTTP response failure fell through to direct DB")
			return nil
		}
		deps.openDirectDB = func(string) (*store.Store, error) {
			t.Fatal("HTTP response failure opened direct DB")
			return nil, nil
		}
		missingDB := filepath.Join(t.TempDir(), "must-not-be-created.sqlite")
		t.Setenv("CLAWCTL_DB", missingDB)
		var out, errOut bytes.Buffer
		err := runMachineCommandWithDeps(t.Context(), []string{
			"lifecycle", "--hub-url", base, "--machine", "machine-id",
		}, &out, &errOut, deps)
		var apiErr *operatorclient.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable ||
			apiErr.Code != "MAINTENANCE" {
			t.Fatalf("lifecycle HTTP failure=%T %v API=%+v", err, err, apiErr)
		}
		if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("lifecycle HTTP failure touched DB: %v", err)
		}
	})
}

func TestMachineLifecycleCLIStopsAtPreviewBlocker(t *testing.T) {
	f := observedOperatorFixture(t)
	f.newJob(t, "sha256:a")
	recorder, calls, _ := lifecycleCallRecorder(f.mux)
	server := httptest.NewServer(recorder)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)

	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", f.machine.id,
		"--set", "retired", "--confirm-name", "cnode-operator", "--reason", "blocked CLI retire",
	}, &out, &errOut, deps)
	const want = "Retire refused. Nothing changed. This device has jobs that are still running. Retire it after they end."
	if err == nil || err.Error() != want {
		t.Fatalf("lifecycle blocker error=%v, want %q", err, want)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("blocked lifecycle printed out=%q stderr=%q", out.String(), errOut.String())
	}
	machine, getErr := f.store.GetMachine(f.machine.id)
	if getErr != nil || machine.RetiredAt != nil || machine.LifecycleRevision != 0 {
		t.Fatalf("blocked lifecycle changed machine=%+v err=%v", machine, getErr)
	}
	var ledgerRows, auditRows int
	if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM operator_idempotency`).Scan(&ledgerRows); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM audit_log`).Scan(&auditRows); err != nil {
		t.Fatal(err)
	}
	if ledgerRows != 0 || auditRows != 0 {
		t.Fatalf("CLI sent blocked apply: idempotency=%d audit=%d", ledgerRows, auditRows)
	}
	wantPath := "/v1/operator/machines/" + f.machine.id + "/lifecycle"
	wantCalls := []string{"GET " + wantPath, "POST " + wantPath + "-preview"}
	if got := calls(); strings.Join(got, "\n") != strings.Join(wantCalls, "\n") {
		t.Fatalf("blocked lifecycle calls=%v, want %v", got, wantCalls)
	}
}

func TestMachineLifecycleCLIRetryStatesTheOriginalOutcome(t *testing.T) {
	f := observedOperatorFixture(t)
	recorder, calls, resetCalls := lifecycleCallRecorder(f.mux)
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(recorder, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	lose.Store(true)
	var firstOut, firstErr bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", f.machine.id,
		"--set", "retired", "--confirm-name", "cnode-operator", "--reason", "historical replay test",
	}, &firstOut, &firstErr, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	machine, err := f.store.GetMachine(f.machine.id)
	if err != nil || machine.RetiredAt == nil || machine.LifecycleRevision != 1 {
		t.Fatalf("initial lifecycle retire projection=%+v err=%v", machine, err)
	}
	if err := f.store.UnretireMachine(f.machine.id, machine.RetiredAt.Add(time.Second)); err != nil {
		t.Fatalf("establish later authoritative restore: %v", err)
	}

	resetCalls()
	var replayOut, replayErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &replayOut, &replayErr, deps); err != nil {
		t.Fatalf("historical lifecycle replay: %v; stderr=%s", err, replayErr.String())
	}
	assertLifecycleOneSentence(t, replayOut.String(), replayErr.String(),
		"This request retired cnode-operator ("+f.machine.id+") earlier; it is in service now.\n"+
			"Retire again: clawctl-hub machine lifecycle --machine '"+f.machine.id+"' --set retired"+
			" --reason 'historical replay test' --confirm-name 'cnode-operator' --hub-url '"+base+"'\n")
	path := "/v1/operator/machines/" + f.machine.id + "/lifecycle"
	if got := calls(); strings.Join(got, "\n") != "PUT "+path+"\nGET "+path {
		t.Fatalf("historical replay calls=%v, want the PUT and a read of the current state", got)
	}
	machine, err = f.store.GetMachine(f.machine.id)
	if err != nil || machine.RetiredAt != nil || machine.LifecycleRevision != 2 {
		t.Fatalf("historical replay re-applied old desired state: machine=%+v err=%v", machine, err)
	}
}

// A Hub failure other than busy may follow an applied change, so it prints
// the command that asks again with the same request key, and that command
// states the outcome.
func TestMachineLifecycleCLIHubErrorPrintsItsRetry(t *testing.T) {
	f := observedOperatorFixture(t)
	var fail atomic.Bool
	fail.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && fail.CompareAndSwap(true, false) {
			f.mux.ServeHTTP(httptest.NewRecorder(), r)
			writeErr(w, http.StatusInternalServerError, "INTERNAL", "The Hub could not complete this operation. Check the Hub log.")
			return
		}
		f.mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", f.machine.id,
		"--set", "retired", "--confirm-name", "cnode-operator", "--reason", "Hub error retry",
	}, &out, &errOut, deps)
	const failed = "Retire unconfirmed. operator API HTTP 500 INTERNAL: The Hub could not complete this operation. Check the Hub log.\n"
	if err == nil || !strings.HasPrefix(err.Error(), failed) || out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("lifecycle after a Hub error=%v out=%q stderr=%q", err, out.String(), errOut.String())
	}
	var apiErr *operatorclient.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("lifecycle after a Hub error lost its API error: %T %v", err, err)
	}
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &out, &errOut, deps); err != nil {
		t.Fatalf("retry after a Hub error: %v; stderr=%s", err, errOut.String())
	}
	assertLifecycleOneSentence(t, out.String(), errOut.String(), "Retired cnode-operator ("+f.machine.id+").\n")
	machine, err := f.store.GetMachine(f.machine.id)
	if err != nil || machine.RetiredAt == nil || machine.LifecycleRevision != 1 {
		t.Fatalf("retry after a Hub error applied the change again: machine=%+v err=%v", machine, err)
	}
}

// A retried request that found the device already retired says so, and when
// the device has been restored since, says what it is now and how to retire
// it again.
func TestMachineLifecycleCLIRetryOfANoChangeSaysTheDeviceMovedSince(t *testing.T) {
	f := observedOperatorFixture(t)
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(f.mux, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	id := f.machine.id
	if err := f.store.RetireMachine(id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	lose.Store(true)
	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", id,
		"--set", "retired", "--confirm-name", "cnode-operator", "--reason", "already retired",
	}, &out, &errOut, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	if err := f.store.UnretireMachine(id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errOut.Reset()
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &out, &errOut, deps); err != nil {
		t.Fatalf("retry of a no-change request: %v; stderr=%s", err, errOut.String())
	}
	again := "clawctl-hub machine lifecycle --machine '" + id + "' --set retired" +
		" --reason 'already retired' --confirm-name 'cnode-operator' --hub-url '" + base + "'"
	assertLifecycleOneSentence(t, out.String(), errOut.String(),
		"This request found cnode-operator ("+id+") already retired; it is in service now.\n"+
			"Retire again: "+again+"\n")
	if machine, err := f.store.GetMachine(id); err != nil || machine.RetiredAt != nil {
		t.Fatalf("retry of a no-change request changed the device: machine=%+v err=%v", machine, err)
	}

	out.Reset()
	errOut.Reset()
	if err := runMachineCommandWithDeps(t.Context(), lifecycleCommandArgs(t, again), &out, &errOut, deps); err != nil {
		t.Fatalf("retire again: %v; stderr=%s", err, errOut.String())
	}
	assertLifecycleOneSentence(t, out.String(), errOut.String(), "Retired cnode-operator ("+id+").\n")
}

func TestMachineLifecycleCLIRetireAgainConfirmsTheNameTheDeviceHasNow(t *testing.T) {
	f := observedOperatorFixture(t)
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(f.mux, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	id := f.machine.id
	lose.Store(true)
	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", "cnode-operator",
		"--set", "retired", "--confirm-name", "cnode-operator", "--reason", "renamed in between",
	}, &out, &errOut, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	lose.Store(false)
	if err := f.store.UnretireMachine(id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"rename", "--hub-url", base, "--machine", id, "--set", "cnode-renamed",
		"--reason", "new label", "--confirm-name", "cnode-operator",
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("rename: %v; stderr=%s", err, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &out, &errOut, deps); err != nil {
		t.Fatalf("retry after a rename: %v; stderr=%s", err, errOut.String())
	}
	again := "clawctl-hub machine lifecycle --machine '" + id + "' --set retired" +
		" --reason 'renamed in between' --confirm-name 'cnode-renamed' --hub-url '" + base + "'"
	assertLifecycleOneSentence(t, out.String(), errOut.String(),
		"This request retired cnode-operator ("+id+") earlier; it is in service now.\n"+
			"Retire again: "+again+"\n")

	out.Reset()
	errOut.Reset()
	if err := runMachineCommandWithDeps(t.Context(), lifecycleCommandArgs(t, again), &out, &errOut, deps); err != nil {
		t.Fatalf("retire again: %v; stderr=%s", err, errOut.String())
	}
	assertLifecycleOneSentence(t, out.String(), errOut.String(), "Retired cnode-renamed ("+id+").\n")
	if machine, err := f.store.GetMachine(id); err != nil || machine.RetiredAt == nil {
		t.Fatalf("retire again left the device in service: machine=%+v err=%v", machine, err)
	}
}

func TestMachineLifecycleCLIJSONReplayIncludesAuthoritativeCurrent(t *testing.T) {
	f := observedOperatorFixture(t)
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(f.mux, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	id := f.machine.id
	digest := lifecyclePreviewDigest(t, deps, "lifecycle", "--hub-url", base, "--machine", id, "--set", "retired")
	lose.Store(true)
	var firstOut, firstErr bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", id, "--json",
		"--set", "retired", "--confirm-name", "cnode-operator", "--reason", "JSON historical replay",
	}, &firstOut, &firstErr, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	key := lifecycleFlag(t, retryArgs, "--idempotency-key")
	want := "Retire unconfirmed. operator client: read response: unexpected EOF\n" +
		"Retry: clawctl-hub machine lifecycle --machine '" + id + "' --set retired --reason 'JSON historical replay'" +
		" --confirm-name 'cnode-operator' --idempotency-key '" + key + "' --expected-revision 0 --preview-digest " + digest +
		" --json --hub-url '" + base + "'"
	if err.Error() != want || firstOut.Len() != 0 || firstErr.Len() != 0 {
		t.Fatalf("unanswered JSON apply error=%q out=%q stderr=%q, want %q", err, firstOut.String(), firstErr.String(), want)
	}
	machine, err := f.store.GetMachine(id)
	if err != nil || machine.RetiredAt == nil {
		t.Fatalf("initial JSON replay projection=%+v err=%v", machine, err)
	}
	if err := f.store.UnretireMachine(id, machine.RetiredAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &out, &errOut, deps); err != nil {
		t.Fatalf("JSON historical replay: %v; stderr=%s", err, errOut.String())
	}
	var result struct {
		State                store.MachineLifecycleState `json:"state"`
		LifecycleRevision    int64                       `json:"lifecycle_revision"`
		Replayed             bool                        `json:"replayed"`
		AuthoritativeCurrent *struct {
			State             store.MachineLifecycleState `json:"state"`
			LifecycleRevision int64                       `json:"lifecycle_revision"`
		} `json:"authoritative_current"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("decode lifecycle JSON replay: %v; output=%s", err, out.String())
	}
	if result.State != store.MachineLifecycleRetired || result.LifecycleRevision != 1 || !result.Replayed ||
		result.AuthoritativeCurrent == nil || result.AuthoritativeCurrent.State != store.MachineLifecycleActive ||
		result.AuthoritativeCurrent.LifecycleRevision != 2 {
		t.Fatalf("JSON replay confused receipt with current projection: %+v output=%s", result, out.String())
	}
}

func TestMachineLifecycleCLIReplayedRejectionReadsAuthoritativeCurrent(t *testing.T) {
	f := observedOperatorFixture(t)
	recorder, calls, resetCalls := lifecycleCallRecorder(f.mux)
	var lose atomic.Bool
	server := httptest.NewServer(lifecycleLoseAnswer(recorder, &lose))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	baseArgs := []string{
		"lifecycle", "--hub-url", base, "--machine", f.machine.id,
		"--set", "retired", "--confirm-name", "wrong-name", "--reason", "replayed rejection",
	}
	const mismatch = "operator API HTTP 400 CONFIRMATION_MISMATCH: confirm_display_name must match the current display name exactly."
	var firstOut, firstErr bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), baseArgs, &firstOut, &firstErr, deps)
	var firstAPI *operatorclient.APIError
	if !errors.As(err, &firstAPI) || firstAPI.Code != store.OperatorCodeConfirmationMismatch || firstAPI.Replayed ||
		err.Error() != "Retire refused. Nothing changed. "+mismatch {
		t.Fatalf("fresh lifecycle rejection=%T %v API=%+v", err, err, firstAPI)
	}
	if firstOut.Len() != 0 || firstErr.Len() != 0 {
		t.Fatalf("fresh rejection printed out=%q stderr=%q", firstOut.String(), firstErr.String())
	}

	// The same rejection decided again, with its answer lost, prints its retry.
	lose.Store(true)
	err = runMachineCommandWithDeps(t.Context(), baseArgs, &firstOut, &firstErr, deps)
	retryArgs := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err))
	if err := f.store.RetireMachine(f.machine.id, time.Now().UTC()); err != nil {
		t.Fatalf("establish later lifecycle state: %v", err)
	}

	resetCalls()
	var replayOut, replayErr bytes.Buffer
	err = runMachineCommandWithDeps(t.Context(), retryArgs, &replayOut, &replayErr, deps)
	var replayAPI *operatorclient.APIError
	if !errors.As(err, &replayAPI) || replayAPI.Code != store.OperatorCodeConfirmationMismatch || !replayAPI.Replayed ||
		err.Error() != "Retire refused"+replayedRejectionNote+". Nothing changed. "+mismatch {
		t.Fatalf("replayed lifecycle rejection=%T %v API=%+v", err, err, replayAPI)
	}
	if replayOut.Len() != 0 || !strings.Contains(replayErr.String(), "HTTP operator API authoritative current:") ||
		!strings.Contains(replayErr.String(), "lifecycle=retired") || !strings.Contains(replayErr.String(), "revision=1") {
		t.Fatalf("replayed rejection omitted current state: out=%q stderr=%q", replayOut.String(), replayErr.String())
	}
	path := "/v1/operator/machines/" + f.machine.id + "/lifecycle"
	wantCalls := []string{"PUT " + path, "GET " + path}
	if got := calls(); strings.Join(got, "\n") != strings.Join(wantCalls, "\n") {
		t.Fatalf("replayed rejection calls=%v, want %v", got, wantCalls)
	}
	machine, getErr := f.store.GetMachine(f.machine.id)
	if getErr != nil || machine.RetiredAt == nil || machine.LifecycleRevision != 1 {
		t.Fatalf("replayed rejection reevaluated old verdict: machine=%+v err=%v", machine, getErr)
	}
}

func TestMachineLifecycleCLIInputValidationStopsBeforeTransport(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing machine", args: []string{"lifecycle"}, want: "--machine is required"},
		{name: "bad desired state", args: []string{"lifecycle", "--machine", "id", "--set", "deleted"}, want: "active or retired"},
		{name: "read with reason", args: []string{"lifecycle", "--machine", "id", "--reason", "why"}, want: "read-only mode does not accept --reason"},
		{name: "read with preview", args: []string{"lifecycle", "--machine", "id", "--preview"}, want: "read-only mode does not accept --preview"},
		{name: "apply missing confirmation", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--reason", "why"}, want: "--confirm-name is required"},
		{name: "apply missing reason", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--confirm-name", "name"}, want: "--reason is required"},
		{name: "preview with confirmation", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--preview", "--confirm-name", "x"}, want: "--preview does not accept"},
		{name: "preview with reason", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--preview", "--reason", "y"}, want: "--preview does not accept"},
		{name: "retry key only", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--idempotency-key", "key"}, want: "retry must provide"},
		{name: "retry digest only", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--preview-digest", "sha256:x"}, want: "retry must provide"},
		{name: "preview with retry coordinates", args: []string{"lifecycle", "--machine", "id", "--set", "retired", "--preview", "--idempotency-key", "key", "--expected-revision", "0", "--preview-digest", "sha256:x"}, want: "--preview does not accept"},
		{name: "mixed transport", args: []string{"lifecycle", "--hub-url", "https://hub.example.com", "--db", "/tmp/hub.db", "--machine", "id"}, want: "cannot both be specified"},
		{name: "empty explicit URL", args: []string{"lifecycle", "--hub-url=", "--machine", "id"}, want: "cannot be empty"},
		{name: "empty explicit DB", args: []string{"lifecycle", "--db=", "--machine", "id"}, want: "cannot be empty"},
		{name: "positional", args: []string{"lifecycle", "--machine", "id", "extra"}, want: "positional arguments"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			deps := machineCommandDeps{
				discoverHubURL: func() (string, error) {
					t.Fatal("invalid lifecycle arguments reached discovery")
					return "", nil
				},
				newOperatorClient: func(string) (*operatorclient.Client, error) {
					t.Fatal("invalid lifecycle arguments constructed HTTP client")
					return nil, nil
				},
				validateDirectPath: func(string) error {
					t.Fatal("invalid lifecycle arguments reached direct DB")
					return nil
				},
			}
			var out, errOut bytes.Buffer
			err := runMachineCommandWithDeps(t.Context(), test.args, &out, &errOut, deps)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid lifecycle args=%q err=%v, want %q", test.args, err, test.want)
			}
			if out.Len() != 0 {
				t.Fatalf("invalid lifecycle args printed success: %q", out.String())
			}
		})
	}
}

func TestMachineLifecycleCLIRejectsInvalidRetryCoordinatesBeforeDiscoveryOrDBFence(t *testing.T) {
	validDigest := "sha256:" + strings.Repeat("a", 64)
	retryArgs := func(key, revision, digest string) []string {
		return []string{
			"lifecycle", "--machine", "machine-id", "--set", "retired",
			"--confirm-name", "machine", "--reason", "input validation",
			"--idempotency-key=" + key, "--expected-revision=" + revision, "--preview-digest=" + digest,
		}
	}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "negative revision before discovery", args: []string{
			"lifecycle", "--machine", "machine-id", "--set", "retired",
			"--confirm-name", "machine", "--reason", "input validation", "--expected-revision=-1",
		}, want: "expected-revision"},
		{name: "negative revision before direct fence", args: []string{
			"lifecycle", "--db", "/must/not/be/inspected.sqlite", "--machine", "machine-id", "--set", "retired",
			"--confirm-name", "machine", "--reason", "input validation", "--expected-revision=-1",
		}, want: "expected-revision"},
		{name: "empty key", args: retryArgs("", "0", validDigest), want: "cannot be empty"},
		{name: "empty digest", args: retryArgs("retry-key", "0", ""), want: "cannot be empty"},
		{name: "oversized key", args: retryArgs(strings.Repeat("k", 201), "0", validDigest), want: "200"},
		{name: "oversized digest", args: retryArgs("retry-key", "0", "sha256:"+strings.Repeat("a", 65)), want: "sha256"},
		{name: "malformed digest", args: retryArgs("retry-key", "0", "sha256:not-hex"), want: "sha256"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			deps := machineCommandDeps{
				discoverHubURL: func() (string, error) {
					t.Fatal("invalid lifecycle retry coordinates reached discovery")
					return "", nil
				},
				newOperatorClient: func(string) (*operatorclient.Client, error) {
					t.Fatal("invalid lifecycle retry coordinates constructed client")
					return nil, nil
				},
				validateDirectPath: func(string) error {
					t.Fatal("invalid lifecycle retry coordinates reached direct DB fence")
					return nil
				},
			}
			var out, errOut bytes.Buffer
			err := runMachineCommandWithDeps(t.Context(), test.args, &out, &errOut, deps)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid retry args=%q err=%v, want %q", test.args, err, test.want)
			}
			if out.Len() != 0 || errOut.Len() != 0 {
				t.Fatalf("invalid retry coordinates wrote output: out=%q stderr=%q", out.String(), errOut.String())
			}
		})
	}
}

func TestMachineLifecycleCLIHelpNamesSafeModesAndRetryContract(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runMachineCommand(t.Context(), []string{"lifecycle", "--help"}, &out, &errOut)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("lifecycle help error=%v", err)
	}
	for _, want := range []string{
		"--hub-url", "operator.json", "--db", "transport: HTTP", "active|retired",
		"--preview", "--reason", "--confirm-name", "--idempotency-key", "--expected-revision", "--preview-digest",
	} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("lifecycle help missing %q: %s", want, errOut.String())
		}
	}
}

func TestMachineLifecycleCLIExplicitDirectDBIsFencedAndAudited(t *testing.T) {
	dbPath, machineID := directDBFixture(t)
	seed, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	insertMachineLifecycleCLIOpenSession(t, seed, machineID, "direct-cli-open")
	insertLifecycleCLIAttentionItem(t, seed, machineID, "direct-open", "", time.Time{})
	desiredID, revision, err := seed.CreateDesiredState("machine", machineID, model.DeviceSyncResourceKind,
		model.DeviceSyncResourceID, model.DeviceSyncSpecJSON, "operator:test")
	if err != nil {
		t.Fatal(err)
	}
	queuedJob, err := seed.CreateJob(machineID, desiredID, revision, store.NewJob{ArtifactDigest: "sha256:direct-sync"})
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("explicit lifecycle --db invoked HTTP discovery")
		return "", nil
	}
	stoppedVerified := false
	deps.verifyHubStopped = func(_ context.Context, gotPath string) error {
		if gotPath != dbPath {
			t.Fatalf("lifecycle stopped proof DB=%q want=%q", gotPath, dbPath)
		}
		for name, acquire := range map[string]func(string) (*ledgerlock.Handle, error){
			"upgrade": ledgerlock.AcquireUpgrade,
			"writer":  ledgerlock.AcquireWriter,
		} {
			guard, err := acquire(dbPath)
			if guard != nil {
				_ = guard.Close()
			}
			if !errors.Is(err, ledgerlock.ErrContended) {
				t.Fatalf("lifecycle %s lock not held during stopped proof: %v", name, err)
			}
		}
		stoppedVerified = true
		return nil
	}
	deps.openDirectDB = func(path string) (*store.Store, error) {
		if !stoppedVerified {
			t.Fatal("lifecycle Store.Open ran before stopped proof")
		}
		if guard, err := ledgerlock.AcquireWriter(path); !errors.Is(err, ledgerlock.ErrContended) {
			if guard != nil {
				_ = guard.Close()
			}
			t.Fatalf("lifecycle writer lock not held at Store.Open: %v", err)
		}
		return openExisting(path)
	}

	var previewOut, previewErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--db", dbPath, "--machine", machineID, "--set", "retired", "--preview",
	}, &previewOut, &previewErr, deps); err != nil {
		t.Fatalf("direct lifecycle preview: %v; stderr=%s", err, previewErr.String())
	}
	wantPreview := "Device direct-machine (" + machineID + ")\n" +
		"It leaves the device total.\n" +
		"Its history is kept.\n" +
		"Its pending enrollment ticket cannot be used while it is retired.\n" +
		"Its open terminal session ends.\n" +
		"Closes 1 Attention item (1 needing action, 0 acknowledged or deferred).\n" +
		"Withdraws 1 queued job that has not started.\n" +
		"Apply: clawctl-hub machine lifecycle --machine '" + machineID + "' --set retired --reason REASON --confirm-name 'direct-machine' --db '" + dbPath + "'\n"
	if previewOut.String() != wantPreview || previewErr.Len() != 0 {
		t.Fatalf("direct lifecycle preview=%q stderr=%q, want %q", previewOut.String(), previewErr.String(), wantPreview)
	}
	digest := lifecyclePreviewDigest(t, deps, "lifecycle", "--db", dbPath, "--machine", machineID, "--set", "retired")

	directArgs := lifecycleApplyArgs(t, previewOut.String(), "direct lifecycle test")
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), directArgs, &out, &errOut, deps); err != nil {
		t.Fatalf("direct lifecycle: %v; stderr=%s", err, errOut.String())
	}
	assertLifecycleOneSentence(t, out.String(), errOut.String(), "Retired direct-machine ("+machineID+").\n")
	interim, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	interimMachine, err := interim.GetMachine(machineID)
	if err != nil || interimMachine.RetiredAt == nil || interimMachine.LifecycleRevision != 1 {
		_ = interim.Close()
		t.Fatalf("direct lifecycle pre-restore projection=%+v err=%v", interimMachine, err)
	}
	applied, err := interim.Audit(machineID, 10)
	if err != nil || len(applied) != 1 || !strings.HasPrefix(applied[0].IdempotencyKey, "cli-machine-lifecycle-") {
		_ = interim.Close()
		t.Fatalf("direct lifecycle apply audit=%+v err=%v", applied, err)
	}
	var jobState string
	if err := interim.DB().QueryRow(`SELECT state FROM jobs WHERE job_id=?`, queuedJob).Scan(&jobState); err != nil ||
		jobState != "rejected" {
		_ = interim.Close()
		t.Fatalf("direct lifecycle left the queued sync job %q err=%v, want rejected", jobState, err)
	}
	key := applied[0].IdempotencyKey
	if err := interim.UnretireMachine(machineID, interimMachine.RetiredAt.Add(time.Second)); err != nil {
		_ = interim.Close()
		t.Fatalf("direct lifecycle later restore: %v", err)
	}
	if err := interim.Close(); err != nil {
		t.Fatal(err)
	}
	var replayOut, replayErr bytes.Buffer
	retryArgs := append(append([]string(nil), directArgs...),
		"--idempotency-key", key, "--expected-revision", "0", "--preview-digest", digest)
	if err := runMachineCommandWithDeps(t.Context(), retryArgs, &replayOut, &replayErr, deps); err != nil {
		t.Fatalf("direct lifecycle replay: %v; stderr=%s", err, replayErr.String())
	}
	assertLifecycleOneSentence(t, replayOut.String(), replayErr.String(),
		"This request retired direct-machine ("+machineID+") earlier; it is in service now.\n"+
			"Retire again: clawctl-hub machine lifecycle --machine '"+machineID+"' --set retired"+
			" --reason 'direct lifecycle test' --confirm-name 'direct-machine' --db '"+dbPath+"'\n")
	for name, acquire := range map[string]func(string) (*ledgerlock.Handle, error){
		"upgrade": ledgerlock.AcquireUpgrade,
		"writer":  ledgerlock.AcquireWriter,
	} {
		guard, err := acquire(dbPath)
		if err != nil {
			t.Fatalf("direct lifecycle leaked %s lock: %v", name, err)
		}
		_ = guard.Close()
	}

	st, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	machine, err := st.GetMachine(machineID)
	if err != nil || machine.RetiredAt != nil || machine.LifecycleRevision != 2 {
		t.Fatalf("direct lifecycle projection=%+v err=%v", machine, err)
	}
	entries, err := st.Audit(machineID, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("direct lifecycle audit=%+v err=%v", entries, err)
	}
	for _, entry := range entries {
		if entry.Action != store.AuditMachineLifecycle || !entry.OK ||
			entry.SourceAddr != "local-cli" || entry.SourceKind != "direct-db-cli" ||
			entry.UserAgent != "clawctl-hub machine lifecycle" || entry.WhoUnavailable == "" ||
			entry.Reason != "direct lifecycle test" || entry.RequestDigest == "" || entry.IdempotencyKey != key {
			t.Fatalf("direct lifecycle audit fields=%+v", entry)
		}
	}
}

func TestMachineLifecycleCLIDirectRefusalSaysNothingChanged(t *testing.T) {
	dbPath, machineID := directDBFixture(t)
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("explicit lifecycle --db invoked HTTP discovery")
		return "", nil
	}
	deps.verifyHubStopped = func(context.Context, string) error { return nil }
	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--db", dbPath, "--machine", machineID, "--set", "retired",
		"--confirm-name", "wrong-name", "--reason", "direct refusal",
	}, &out, &errOut, deps)
	const want = "Retire refused. Nothing changed. confirm_display_name must match the current display name exactly."
	var rejection *store.OperatorRequestError
	if err == nil || err.Error() != want || !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeConfirmationMismatch {
		t.Fatalf("direct lifecycle refusal=%v, want %q", err, want)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("direct lifecycle refusal printed out=%q stderr=%q", out.String(), errOut.String())
	}
	st, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	machine, err := st.GetMachine(machineID)
	if err != nil || machine.RetiredAt != nil || machine.LifecycleRevision != 0 {
		t.Fatalf("direct lifecycle refusal changed machine=%+v err=%v", machine, err)
	}
}

func TestLegacyRetireAliasDelegatesOnlyToRetiredLifecycle(t *testing.T) {
	argv := []string{"--machine", "machine-id", "--confirm-name", "machine", "--reason", "planned"}
	translated, err := retireAliasArgs(argv)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{"lifecycle", "--set", "retired"}, argv...)
	if strings.Join(translated, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("legacy retire translation=%q, want %q", translated, want)
	}
	for _, spelling := range [][]string{{"--set", "active"}, {"--set=active"}, {"-set", "active"}, {"-set=active"}} {
		if got, err := retireAliasArgs(spelling); err == nil || got != nil {
			t.Fatalf("legacy retire accepted desired-state override %q: translated=%q err=%v", spelling, got, err)
		}
	}

	source := readRepoFile(t, "main.go")
	start := strings.Index(source, "func cmdRetire(argv []string)")
	if start < 0 {
		t.Fatal("main.go is missing cmdRetire")
	}
	end := strings.Index(source[start:], "// cmdPrune")
	if end < 0 {
		t.Fatal("main.go is missing bounded cmdRetire implementation")
	}
	body := source[start : start+end]
	for _, want := range []string{
		`[]string{"lifecycle", "--set", "retired"}`,
		"runMachineCommand(context.Background()",
		`arg == "--set"`,
		`strings.HasPrefix(arg, "--set=")`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("legacy retire alias lost safe delegation anchor %q:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{"mustOpen(", ".RetireMachine(", ".UnretireMachine(", "store.Open("} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("legacy retire alias regained direct mutation %q:\n%s", forbidden, body)
		}
	}
}

func TestLegacyRetireAliasRejectsOverrideAndOldPositionalBeforeDB(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "desired state override", args: []string{"retire", "--set=active", "--machine", "id", "--confirm-name", "name", "--reason", "why"}, want: "retire alias does not accept --set"},
		{name: "single dash desired state override", args: []string{"retire", "-set=active", "--machine", "id", "--confirm-name", "name", "--reason", "why"}, want: "retire alias does not accept --set"},
		{name: "single dash split desired state override", args: []string{"retire", "-set", "active", "--machine", "id", "--confirm-name", "name", "--reason", "why"}, want: "retire alias does not accept --set"},
		{name: "old positional", args: []string{"retire", "machine-id"}, want: "positional arguments"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
			rawArgs, err := json.Marshal(test.args)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnknownCommandProcessHelper$")
			cmd.Env = dispatchHelperEnv(dbPath, string(rawArgs))
			output, runErr := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("legacy retire alias did not fail promptly: %v\n%s", ctx.Err(), output)
			}
			var exitErr *exec.ExitError
			if !errors.As(runErr, &exitErr) || exitErr.ExitCode() == 0 {
				t.Fatalf("legacy retire args=%q exit=%v, want nonzero\n%s", test.args, runErr, output)
			}
			if !strings.Contains(string(output), test.want) {
				t.Fatalf("legacy retire args=%q missing %q:\n%s", test.args, test.want, output)
			}
			for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("legacy retire rejection touched DB %s: %v", path, err)
				}
			}
		})
	}
}

func TestWriteLifecyclePreviewStatesCountsAndQuotes(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	retire := func() lifecycleReview {
		return lifecycleReview{
			MachineID: id, DisplayName: "sample-host-1",
			Current: store.MachineLifecycleActive, Desired: store.MachineLifecycleRetired,
			DenominatorDelta: -1, HistoryPreserved: true, AuthBefore: true,
			Pending: 3, PendingExpired: 1, RedemptionBefore: true, OpenSessions: 2,
		}
	}
	restore := func() lifecycleReview {
		return lifecycleReview{
			MachineID: id, DisplayName: "sample-host-1",
			Current: store.MachineLifecycleRetired, Desired: store.MachineLifecycleActive,
			DenominatorDelta: 1, HistoryPreserved: true, AuthAfter: true,
			Pending: 3, PendingExpired: 2, RedemptionAfter: true, OpenSessions: 2,
		}
	}
	tests := []struct {
		name, flag, value string
		review            func() lifecycleReview
		want              string
	}{
		{
			name: "counts and a database path", flag: "--db", value: "/srv/sample/hub.sqlite", review: retire,
			want: "Device sample-host-1 (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
				"Its history is kept.\nIts 2 pending enrollment tickets cannot be used while it is retired.\n" +
				"Its 2 open terminal sessions end.\n" +
				"Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set retired --reason REASON --confirm-name 'sample-host-1' --db '/srv/sample/hub.sqlite'\n",
		},
		{
			name: "restore on a discovered Hub", review: restore,
			want: "Device sample-host-1 (" + id + ")\nIt returns to the device total.\nIts agent can sign in again.\n" +
				"Its history is kept.\nIts pending enrollment ticket can be used again.\n" + "Current findings return as new Attention items after five minutes.\n" +
				"Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set active --reason REASON --confirm-name 'sample-host-1'\n",
		},
		{
			name: "history not kept", review: func() lifecycleReview {
				r := restore()
				r.HistoryPreserved, r.AuthAfter, r.RedemptionAfter = false, false, false
				return r
			},
			want: "Device sample-host-1 (" + id + ")\nIt returns to the device total.\n" + "Current findings return as new Attention items after five minutes.\n" +
				"Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set active --reason REASON --confirm-name 'sample-host-1'\n",
		},
		{
			name: "one Attention item", review: func() lifecycleReview {
				r := retire()
				r.Pending, r.PendingExpired, r.RedemptionBefore, r.OpenSessions = 0, 0, false, 0
				r.AttentionClosed, r.AttentionQuiet = 1, 1
				return r
			},
			want: "Device sample-host-1 (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
				"Its history is kept.\nCloses 1 Attention item (0 needing action, 1 acknowledged or deferred).\n" +
				"Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set retired --reason REASON --confirm-name 'sample-host-1'\n",
		},
		{
			name: "unknown blocker", review: func() lifecycleReview {
				r := retire()
				r.Pending, r.PendingExpired, r.RedemptionBefore, r.OpenSessions = 0, 0, false, 0
				r.Blockers = []string{"sample_blocker"}
				return r
			},
			want: "Device sample-host-1 (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
				"Its history is kept.\nBlocked: sample_blocker.\n",
		},
		{
			name: "quote in the name", flag: "--hub-url", value: "https://hub.example.com", review: func() lifecycleReview {
				r := retire()
				r.DisplayName, r.Pending, r.PendingExpired, r.RedemptionBefore, r.OpenSessions = "it's sample", 1, 0, true, 1
				return r
			},
			want: "Device it's sample (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\n" +
				"Its history is kept.\nIts pending enrollment ticket cannot be used while it is retired.\n" +
				"Its open terminal session ends.\n" +
				"Apply: clawctl-hub machine lifecycle --machine '" + id + "' --set retired --reason REASON --confirm-name 'it'\\''s sample' --hub-url 'https://hub.example.com'\n",
		},
		{
			name: "name that cannot be pasted", review: func() lifecycleReview {
				r := retire()
				r.DisplayName, r.Pending, r.PendingExpired, r.RedemptionBefore, r.OpenSessions = "sample\x1b[2Jhost​", 0, 0, false, 0
				return r
			},
			want: "Device sample [2Jhost (" + id + ")\nIt leaves the device total.\nIts agent can no longer sign in.\nIts history is kept.\n",
		},
		{
			name: "no change", review: func() lifecycleReview {
				r := retire()
				r.Current = store.MachineLifecycleRetired
				return r
			},
			want: "No change: sample-host-1 is already retired.\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeLifecyclePreview(&out, test.review(), test.flag, test.value); err != nil {
				t.Fatal(err)
			}
			if out.String() != test.want {
				t.Fatalf("preview=%q, want %q", out.String(), test.want)
			}
		})
	}
}

func TestLifecycleUnansweredRetryRepeatsTheRequest(t *testing.T) {
	lost := errors.New("operator client: read response: unexpected EOF")
	digest := "sha256:" + strings.Repeat("a", 64)
	inputs := func() machineLifecycleInputs {
		return machineLifecycleInputs{
			Machine: "0123456789abcdef0123456789abcdef", DesiredState: store.MachineLifecycleRetired,
			Reason: "it's planned", ConfirmName: "sample-host-1", JSON: true,
			TransportFlag: "--hub-url", TransportValue: "https://hub.example.com",
		}
	}
	err := lifecycleUnanswered(inputs(), 4, digest, "cli-machine-lifecycle-sample", lost)
	want := "Retire unconfirmed. operator client: read response: unexpected EOF\n" +
		"Retry: clawctl-hub machine lifecycle --machine '0123456789abcdef0123456789abcdef' --set retired" +
		" --reason 'it'\\''s planned' --confirm-name 'sample-host-1' --idempotency-key 'cli-machine-lifecycle-sample'" +
		" --expected-revision 4 --preview-digest " + digest + " --json --hub-url 'https://hub.example.com'"
	if err.Error() != want || !errors.Is(err, lost) {
		t.Fatalf("unanswered apply=%q, want %q", err, want)
	}
	if got := lifecycleCommandArgs(t, lifecycleRetryCommand(t, err)); lifecycleFlag(t, got, "--reason") != "it's planned" {
		t.Fatalf("retry command does not carry the reason: %q", got)
	}
	// A value that cannot be pasted safely leaves the outcome without a command.
	unsafe := inputs()
	unsafe.ConfirmName = "sample​host"
	if err := lifecycleUnanswered(unsafe, 4, digest, "cli-machine-lifecycle-sample", lost); err.Error() !=
		"Retire unconfirmed. operator client: read response: unexpected EOF" {
		t.Fatalf("unanswered apply with an unsafe name=%q", err)
	}
}

// A retried request states its recorded outcome. When the device has changed
// since, it says what the device is now and gives the command that applies
// the requested state again; a value that cannot be pasted safely leaves the
// sentence without a command.
func TestWriteLifecycleReplayStatesTheCurrentState(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	retired, active := store.MachineLifecycleRetired, store.MachineLifecycleActive
	inputs := func(desired store.MachineLifecycleState) machineLifecycleInputs {
		return machineLifecycleInputs{Machine: "sample-host-1", DesiredState: desired, Reason: "it's planned",
			ConfirmName: "sample-host-1", TransportFlag: "--hub-url", TransportValue: "https://hub.example.com"}
	}
	command := func(set, name string) string {
		return "clawctl-hub machine lifecycle --machine '" + id + "' --set " + set +
			" --reason 'it'\\''s planned' --confirm-name '" + name + "' --hub-url 'https://hub.example.com'\n"
	}
	for _, tc := range []struct {
		recorded, current store.MachineLifecycleState
		changed           bool
		currentName       string
		want              string
	}{
		{retired, retired, true, "sample-host-2", "Retired sample-host-1 (" + id + ").\n"},
		{active, active, false, "sample-host-1", "No change: sample-host-1 is already in service.\n"},
		{retired, active, true, "sample-host-1", "This request retired sample-host-1 (" + id + ") earlier; it is in service now.\nRetire again: " + command("retired", "sample-host-1")},
		{active, retired, true, "sample-host-2", "This request restored sample-host-1 (" + id + ") earlier; it is retired now.\nRestore again: " + command("active", "sample-host-2")},
		{retired, active, false, "sample-host-2", "This request found sample-host-1 (" + id + ") already retired; it is in service now.\nRetire again: " + command("retired", "sample-host-2")},
		{active, retired, false, "sample-host-1", "This request found sample-host-1 (" + id + ") already in service; it is retired now.\nRestore again: " + command("active", "sample-host-1")},
	} {
		var out bytes.Buffer
		if err := writeLifecycleReplay(&out, inputs(tc.recorded), id, "sample-host-1", tc.recorded, tc.changed, tc.current, tc.currentName); err != nil {
			t.Fatal(err)
		}
		if out.String() != tc.want {
			t.Errorf("replay recorded=%s changed=%v current=%s %s:\n got %q\nwant %q", tc.recorded, tc.changed, tc.current, tc.currentName, out.String(), tc.want)
		}
	}
	var out bytes.Buffer
	if err := writeLifecycleReplay(&out, inputs(retired), id, "sample-host-1", retired, true, active, "sample\u200bhost"); err != nil {
		t.Fatal(err)
	}
	if want := "This request retired sample-host-1 (" + id + ") earlier; it is in service now.\n"; out.String() != want {
		t.Fatalf("replay with an unsafe name=%q, want %q", out.String(), want)
	}
}

func insertLifecycleCLIAttentionItem(t *testing.T, st *store.Store, machineID, key, decision string, until time.Time) {
	t.Helper()
	at := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,2,?)`, machineID, key, key, at, at); err != nil {
		t.Fatal(err)
	}
	if decision == "" {
		return
	}
	if _, err := st.DB().Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
 VALUES(?,?,?,'review','sample-operator',?,?,2)`, machineID, key, decision, at, until.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
}
