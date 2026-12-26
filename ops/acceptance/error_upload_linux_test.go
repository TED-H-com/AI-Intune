//go:build acceptance

package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
)

// Run with CLAWCTL_ACCEPTANCE_AGENT pointing to a Linux Agent binary.
// Allow one minute for coalescing and one more for the next upload.
func TestAgentDefaultErrorUpload(t *testing.T) {
	agent := os.Getenv("CLAWCTL_ACCEPTANCE_AGENT")
	if agent == "" || os.Geteuid() == 0 {
		t.Fatal("Run as an ordinary account with CLAWCTL_ACCEPTANCE_AGENT set to the Agent binary.")
	}
	const machine = "sample-host-1"
	home := t.TempDir()
	logPath := filepath.Join(home, ".local/share/clawctl/logs/errors.jsonl")
	openFailure := make(chan error, 1)
	var rejected atomic.Bool
	uploaded := make(chan errlog.Record, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/checkins", func(w http.ResponseWriter, r *http.Request) {
		if !rejected.Swap(true) {
			if _, err := os.Stat(logPath); err != nil {
				openFailure <- err
			}
			http.Error(w, "sample rejection", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte("{}"))
	})
	mux.HandleFunc("POST /v1/observations:batch", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/v1/machines/"+machine+"/errors", func(w http.ResponseWriter, r *http.Request) {
		var batch []errlog.Record
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, record := range batch {
			if record.Code == "agent.hub_call.failed" && record.MachineID == machine && record.Valid() {
				select {
				case uploaded <- record:
				default:
				}
			}
		}
	})
	hub := httptest.NewServer(mux)
	defer hub.Close()
	settings := settingpolicy.Defaults()
	config, err := json.Marshal(map[string]any{
		"hub_url": hub.URL, "machine_id": machine, "agent_token": randomText(24),
		"enrollment_schema_version": model.SchemaVersion, "enrollment_settings_digest": settingpolicy.MustDigest(settings),
		"checkin_interval_seconds": settings.CheckinIntervalSeconds, "observation_interval_seconds": settings.ObservationIntervalSeconds,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".config", "clawctl")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(filepath.Join(dir, "agent.json"), config); err != nil {
		t.Fatal(err)
	}
	daemon, err := start("agent", []string{agent, "--console"}, []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + home}, filepath.Join(home, "agent.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.stop()
	select {
	case err := <-openFailure:
		t.Fatal(err)
	case <-daemon.done:
		t.Fatal(daemon.exited())
	case <-time.After(150 * time.Second):
		t.Fatal("no Agent error upload within 150 seconds")
	case got := <-uploaded:
		if !rejected.Load() {
			t.Fatal("no check-in was rejected")
		}
		file, err := os.Open(logPath)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		lines := bufio.NewScanner(file)
		for lines.Scan() {
			var row errlog.Record
			if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
				t.Fatal(err)
			}
			if row.Code == got.Code && row.Fingerprint == got.Fingerprint && row.TS.Equal(got.TS) && row.Msg == got.Msg && row.Count == got.Count {
				return
			}
		}
		t.Fatalf("uploaded record missing from default log, read error %v", lines.Err())
	}
}
