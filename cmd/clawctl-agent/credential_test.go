package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// Test credentials are fixed labels, not secrets. Failures still name the
// step rather than print them, as production code must.
const (
	testOldCredential = "test-credential-old"
	testNewCredential = "test-credential-new"
)

func resetProcessCredentials(t *testing.T) {
	t.Helper()
	processCredentials.mu.Lock()
	processCredentials.replaced = nil
	processCredentials.mu.Unlock()
	t.Cleanup(func() {
		processCredentials.mu.Lock()
		processCredentials.replaced = nil
		processCredentials.mu.Unlock()
	})
}

func writeCredentialTestConfig(t *testing.T, hubURL string) config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clawctl", "agent.json")
	t.Setenv("CLAWCTL_CONFIG", path)
	digest, err := assignedSettingsDigest(120, 600)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{HubURL: hubURL, MachineID: "machine-1", AgentToken: testOldCredential,
		EnrollmentSchemaVersion: model.SchemaVersion, CheckinIntervalSeconds: 120,
		ObservationIntervalSeconds: 600, EnrollmentSettingsDigest: digest}
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func credentialOnDisk(t *testing.T) string {
	t.Helper()
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return cfg.AgentToken
}

func TestAgentBearerFollowsEveryRotationInThisProcess(t *testing.T) {
	resetProcessCredentials(t)
	if agentBearer("a") != "a" || agentBearer("") != "" {
		t.Fatal("an unrotated credential changed")
	}
	replaceCredential("a", "b")
	replaceCredential("b", "c")
	if agentBearer("a") != "c" || agentBearer("b") != "c" || agentBearer("c") != "c" {
		t.Fatal("a credential captured before two rotations does not map to the newest one")
	}
}

// The real exchange against a Hub stand-in: the exchange is sent with the
// current credential, agent.json is rewritten, and the confirmation and
// every later request carry the new one.
func TestRotateAgentCredentialWritesThenSwitches(t *testing.T) {
	resetProcessCredentials(t)
	var exchanged, confirmed bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/v1/agent/credential":
			if bearer != testOldCredential || r.Method != http.MethodPost {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req model.AgentCredentialRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SchemaVersion != model.SchemaVersion {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			exchanged = true
			_ = json.NewEncoder(w).Encode(model.AgentCredentialResponse{SchemaVersion: model.SchemaVersion,
				MachineID: "machine-1", AgentToken: testNewCredential})
		case "/v1/agent/readiness":
			if bearer != testNewCredential {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			confirmed = true
			_ = json.NewEncoder(w).Encode(model.AgentReadinessResponse{MachineID: "machine-1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hub.Close()
	cfg := writeCredentialTestConfig(t, hub.URL)

	if err := rotateAgentCredential(context.Background(), cfg, defaultCredentialRotationDeps()); err != nil {
		t.Fatalf("rotation: %v", err)
	}
	if !exchanged || !confirmed {
		t.Fatalf("exchanged=%v confirmed=%v", exchanged, confirmed)
	}
	if credentialOnDisk(t) != testNewCredential {
		t.Fatal("agent.json does not hold the new credential")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(configPath())
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("agent.json mode=%v err=%v", info.Mode().Perm(), err)
		}
	}
	if agentBearer(cfg.AgentToken) != testNewCredential {
		t.Fatal("requests built with the starting credential do not switch")
	}
	// A stale config copy (adoptSettings keeps one) cannot write the old
	// credential back.
	if err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if credentialOnDisk(t) != testNewCredential {
		t.Fatal("a stale config copy wrote the replaced credential back")
	}
}

func rotationDepsFor(t *testing.T, exchange func() (model.AgentCredentialResponse, error)) (credentialRotationDeps, *bool) {
	t.Helper()
	confirmed := false
	deps := defaultCredentialRotationDeps()
	deps.exchange = func(context.Context, string, string) (model.AgentCredentialResponse, error) { return exchange() }
	deps.confirm = func(context.Context, string, string) error { confirmed = true; return nil }
	return deps, &confirmed
}

func TestRotateAgentCredentialKeepsTheCurrentCredentialOnEveryFailure(t *testing.T) {
	good := model.AgentCredentialResponse{SchemaVersion: model.SchemaVersion, MachineID: "machine-1", AgentToken: testNewCredential}
	cases := []struct {
		name     string
		exchange func() (model.AgentCredentialResponse, error)
		save     func(config) error
		wantErr  bool
	}{
		{"not requested", func() (model.AgentCredentialResponse, error) {
			return model.AgentCredentialResponse{}, &hubHTTPError{StatusCode: http.StatusConflict,
				APIError: model.APIError{Code: model.ErrCredentialRotationNotRequested}}
		}, nil, false},
		{"exchange lost", func() (model.AgentCredentialResponse, error) {
			return model.AgentCredentialResponse{}, errors.New("connection reset")
		}, nil, true},
		{"another machine", func() (model.AgentCredentialResponse, error) {
			r := good
			r.MachineID = "machine-2"
			return r, nil
		}, nil, true},
		{"same credential", func() (model.AgentCredentialResponse, error) {
			r := good
			r.AgentToken = testOldCredential
			return r, nil
		}, nil, true},
		{"malformed credential", func() (model.AgentCredentialResponse, error) {
			r := good
			r.AgentToken = "has space"
			return r, nil
		}, nil, true},
		{"write fails", func() (model.AgentCredentialResponse, error) { return good, nil },
			func(config) error { return errors.New("disk full") }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetProcessCredentials(t)
			cfg := writeCredentialTestConfig(t, "http://hub.invalid")
			deps, confirmed := rotationDepsFor(t, tc.exchange)
			if tc.save != nil {
				deps.save = tc.save
			}
			err := rotateAgentCredential(context.Background(), cfg, deps)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), testNewCredential) {
				t.Fatal("the error names the new credential")
			}
			if *confirmed || agentBearer(cfg.AgentToken) != testOldCredential || credentialOnDisk(t) != testOldCredential {
				t.Fatal("the Agent left its current credential after a failed rotation")
			}
		})
	}
}

// The Hub accepted the exchange but the confirmation failed: the credential
// is already saved, so the Agent keeps it and the next request completes the
// switch.
func TestRotateAgentCredentialKeepsTheSavedCredentialWhenConfirmationFails(t *testing.T) {
	resetProcessCredentials(t)
	cfg := writeCredentialTestConfig(t, "http://hub.invalid")
	deps, _ := rotationDepsFor(t, func() (model.AgentCredentialResponse, error) {
		return model.AgentCredentialResponse{SchemaVersion: model.SchemaVersion, MachineID: "machine-1", AgentToken: testNewCredential}, nil
	})
	deps.confirm = func(context.Context, string, string) error { return errors.New("hub unreachable") }
	if err := rotateAgentCredential(context.Background(), cfg, deps); err != nil {
		t.Fatalf("rotation: %v", err)
	}
	if agentBearer(cfg.AgentToken) != testNewCredential || credentialOnDisk(t) != testNewCredential {
		t.Fatal("the saved credential is not the one in use")
	}
}

// unwritableConfigDir makes the directory that holds agent.json read-only,
// so the temp file that saveConfig renames over agent.json cannot be
// created. It skips where the mode does not bind (root, Windows).
func unwritableConfigDir(t *testing.T) {
	t.Helper()
	dir := filepath.Dir(configPath())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	probe := filepath.Join(dir, ".write-probe")
	if f, err := os.Create(probe); err == nil {
		_ = f.Close()
		_ = os.Remove(probe)
		t.Skip("a read-only directory is still writable here (root or Windows); run this test as an ordinary user")
	}
}

// When agent.json cannot be written, the Agent asks the Hub for nothing,
// keeps its saved credential, logs one line per attempt, and spaces the
// attempts out with a growing, bounded delay instead of retrying at every
// check-in.
func TestUnwritableConfigBacksOffWithoutExchanging(t *testing.T) {
	resetProcessCredentials(t)
	var exchanges int
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/agent/credential" {
			exchanges++
			_ = json.NewEncoder(w).Encode(model.AgentCredentialResponse{SchemaVersion: model.SchemaVersion,
				MachineID: "machine-1", AgentToken: testNewCredential})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hub.Close()
	cfg := writeCredentialTestConfig(t, hub.URL)
	unwritableConfigDir(t)
	var logs strings.Builder
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	var backoff credentialRotationBackoff
	start := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	checkin := 2 * time.Minute
	attempts := 0
	var waits []time.Duration
	last := start
	for at := start; at.Before(start.Add(6 * time.Hour)); at = at.Add(checkin) {
		lines := strings.Count(logs.String(), "\n")
		backoff.rotateWhenDue(context.Background(), cfg, at, defaultCredentialRotationDeps())
		if strings.Count(logs.String(), "\n") > lines {
			if attempts > 0 {
				waits = append(waits, at.Sub(last))
			}
			attempts++
			last = at
		}
	}
	if exchanges != 0 {
		t.Fatalf("the Agent asked the Hub for %d credentials it could not save", exchanges)
	}
	if credentialOnDisk(t) != testOldCredential || agentBearer(cfg.AgentToken) != testOldCredential {
		t.Fatal("the Agent left its saved credential")
	}
	if strings.Contains(logs.String(), testNewCredential) || strings.Contains(logs.String(), testOldCredential) {
		t.Fatal("a log line names a credential")
	}
	if !strings.Contains(logs.String(), "permission denied") {
		t.Fatalf("the log does not say why agent.json could not be written:\n%s", logs.String())
	}
	// 6 hours of 2-minute check-ins: 180 check-ins. Attempts at 0, 5, 15, 35,
	// 75, 135 minutes, then hourly: 10 in all.
	if attempts < 8 || attempts > 11 {
		t.Fatalf("attempts=%d over 6 hours, want about 10; waits %v\n%s", attempts, waits, logs.String())
	}
	for i := 1; i < len(waits); i++ {
		if waits[i] < waits[i-1] {
			t.Fatalf("the delay shrank: %v", waits)
		}
	}
	if waits[0] < credentialRotationRetryFirst || waits[len(waits)-1] > credentialRotationRetryMax+checkin {
		t.Fatalf("delays %v are outside %v to %v", waits, credentialRotationRetryFirst, credentialRotationRetryMax)
	}

	// Once agent.json can be written again, the next due attempt rotates.
	if err := os.Chmod(filepath.Dir(configPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	backoff.rotateWhenDue(context.Background(), cfg, last.Add(credentialRotationRetryMax), defaultCredentialRotationDeps())
	if exchanges != 1 || credentialOnDisk(t) != testNewCredential || agentBearer(cfg.AgentToken) != testNewCredential {
		t.Fatalf("after the fix: exchanges=%d, and the new credential is not saved and in use", exchanges)
	}
	if backoff != (credentialRotationBackoff{}) {
		t.Fatal("a completed rotation did not clear the backoff")
	}
}

// The write can also fail after the exchange (the disk filled between the
// check and the write). The Agent drops the new credential, keeps the saved
// one, and backs off the same way.
func TestWriteFailureAfterExchangeBacksOff(t *testing.T) {
	resetProcessCredentials(t)
	cfg := writeCredentialTestConfig(t, "http://hub.invalid")
	exchanges := 0
	deps, confirmed := rotationDepsFor(t, func() (model.AgentCredentialResponse, error) {
		exchanges++
		return model.AgentCredentialResponse{SchemaVersion: model.SchemaVersion, MachineID: "machine-1", AgentToken: testNewCredential}, nil
	})
	saves := 0
	deps.save = func(c config) error {
		saves++
		if c.AgentToken == testNewCredential {
			return errors.New("no space left on device")
		}
		return saveConfig(c)
	}
	var logs strings.Builder
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	var backoff credentialRotationBackoff
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	backoff.rotateWhenDue(context.Background(), cfg, at, deps)
	backoff.rotateWhenDue(context.Background(), cfg, at.Add(2*time.Minute), deps)
	if exchanges != 1 || *confirmed {
		t.Fatalf("exchanges=%d confirmed=%v, want one exchange inside the first delay", exchanges, *confirmed)
	}
	if credentialOnDisk(t) != testOldCredential || agentBearer(cfg.AgentToken) != testOldCredential {
		t.Fatal("the Agent took up a credential it could not save")
	}
	if n := strings.Count(logs.String(), "no space left on device"); n != 1 {
		t.Fatalf("logged the write failure %d times, want once:\n%s", n, logs.String())
	}
	backoff.rotateWhenDue(context.Background(), cfg, at.Add(credentialRotationRetryFirst), deps)
	if exchanges != 2 || strings.Count(logs.String(), "no space left on device") != 2 {
		t.Fatalf("exchanges=%d after the first delay, want 2", exchanges)
	}
}
