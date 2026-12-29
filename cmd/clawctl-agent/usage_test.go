package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func newUsageTest(t *testing.T, cfg config) (*usageAgent, *aiPolicyAgent) {
	t.Helper()
	root := t.TempDir()
	policy := &aiPolicyAgent{dir: filepath.Join(root, "ai-policy"), usageChanged: make(chan struct{}, 1)}
	u := newUsageAgent(cfg, policy)
	u.addr = "127.0.0.1:0"
	u.keyPath = filepath.Join(root, "config", "usage", "hmac.key")
	u.dir = filepath.Join(root, "cache", "usage")
	u.now = func() time.Time { return usageNow }
	if cfg.HubURL == "" {
		u.post = func(context.Context, json.RawMessage) (int, error) {
			t.Fatal("unexpected upload")
			return 0, nil
		}
	}
	t.Cleanup(u.stopReceiver)
	return u, policy
}

func usageLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	out, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	t.Cleanup(func() {
		log.SetOutput(out)
		log.SetFlags(flags)
		log.SetPrefix(prefix)
	})
	var b bytes.Buffer
	log.SetFlags(0)
	log.SetPrefix("")
	log.SetOutput(&b)
	return &b
}

func TestUsageHTTP(t *testing.T) {
	logs := usageLogs(t)
	u, _ := newUsageTest(t, config{})
	handler := u.handler(make([]byte, 32))
	const (
		path   = "/v1/metrics"
		media  = "application/json"
		marker = "private-request-marker"
	)
	body := string(usageExport(usageSum("1", usagePoint(usageNow, "input", marker, marker, `"asInt":1`))))
	for _, tc := range []struct {
		method, path, media, encoding, body string
		status                              int
	}{
		{"GET", path + "/", "", "", body, 404},
		{"PUT", path, "", "", body, 405},
		{"POST", path, "text/plain", "", body, 415},
		{"POST", path, media, "gzip", body, 415},
		{"POST", path, media, "", strings.Repeat(" ", (1<<20)-1) + "{}", 413},
		{"POST", path, media, "", "[]", 400},
		{"POST", path, media, "", "null", 400},
		{"POST", path, media, "", "{} {}", 400},
		{"POST", path, media, "", "\v{}", 400},
		{"POST", path, media, "", "{", 400},
		{"POST", path, media, "", strings.Repeat(" ", (1<<20)-2) + "{}", 200},
		{"POST", path, media + "; charset=utf-8", "identity", body, 200},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.media)
		if tc.encoding != "" {
			req.Header.Set("Content-Encoding", tc.encoding)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		wantBody := ""
		if tc.status == 200 {
			wantBody = "{}"
			if rec.Header().Get("Content-Type") != media {
				t.Error("missing JSON response type")
			}
		}
		if tc.status == 405 && rec.Header().Get("Allow") != "POST" {
			t.Error("missing Allow: POST")
		}
		if rec.Code != tc.status || rec.Body.String() != wantBody {
			t.Errorf("got %d and %d body bytes, want %d and %d", rec.Code, rec.Body.Len(), tc.status, len(wantBody))
		}
	}
	if logs.Len() != 0 || len(u.metrics.windows) != 1 {
		t.Fatal("unexpected receiver log or missing window")
	}
}

type usageHeldBody struct {
	reading chan struct{}
	release chan struct{}
}

func (b usageHeldBody) Read(p []byte) (int, error) {
	close(b.reading)
	<-b.release
	return copy(p, "{}"), io.EOF
}

func TestUsageHTTPConcurrency(t *testing.T) {
	u, _ := newUsageTest(t, config{})
	handler := u.handler(make([]byte, 32))
	release := make(chan struct{})
	var held []chan int
	defer func() {
		close(release)
		for _, done := range held {
			if status := <-done; status != 200 {
				t.Errorf("held request returned %d", status)
			}
		}
	}()
	for range 2 {
		b := usageHeldBody{make(chan struct{}), release}
		req := httptest.NewRequest("POST", "/v1/metrics", b)
		req.Header.Set("Content-Type", "application/json")
		done := make(chan int, 1)
		go func() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			done <- rec.Code
		}()
		select {
		case <-b.reading:
			held = append(held, done)
		case status := <-done:
			t.Fatalf("premature rejection: %d", status)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/metrics", nil))
	if rec.Code != 503 || rec.Body.Len() != 0 {
		t.Fatalf("third request got %d with %d body bytes", rec.Code, rec.Body.Len())
	}
}

func TestUsageLifecycle(t *testing.T) {
	logs := usageLogs(t)
	u, policy := newUsageTest(t, config{})
	var addr string
	u.listen = func(network, address string) (net.Listener, error) {
		if network != "tcp" || address != "127.0.0.1:0" {
			t.Fatal("unexpected listen address")
		}
		ln, err := net.Listen(network, address)
		if err == nil {
			addr = ln.Addr().String()
		}
		return ln, err
	}
	check := func(want string) {
		t.Helper()
		var obs model.ObservationBatch
		addAIObservations(&obs, policy, u, usageNow)
		raw, err := json.Marshal(obs)
		if err != nil || u.State() != want || !bytes.Contains(raw, []byte(`"usage_receiver":"`+want+`"`)) {
			t.Fatalf("receiver %q observation %q, want %q", u.State(), obs.UsageReceiver, want)
		}
	}
	check("off")
	u.step(t.Context(), usageNow)
	if addr != "" || logs.Len() != 0 {
		t.Fatal("receiver started without a role")
	}
	policy.usage.Store(true)
	u.step(t.Context(), usageNow)
	u.step(t.Context(), usageNow)
	check("listening")
	s := u.server
	if s.ReadHeaderTimeout != 5*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 30*time.Second ||
		s.IdleTimeout != time.Minute || s.MaxHeaderBytes != 16<<10 || s.ErrorLog.Writer() != io.Discard {
		t.Fatal("unexpected HTTP limits or error log")
	}
	const marker = "private-loopback-marker"
	raw := usageExport(usageSum("1", usagePoint(usageNow, "output", marker, marker, `"asInt":8`)))
	client := &http.Client{Transport: &http.Transport{}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	resp, err := client.Post("http://"+addr+"/v1/metrics", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || string(body) != "{}" {
		t.Fatal("loopback request failed")
	}
	policy.usage.Store(false)
	u.step(t.Context(), usageNow)
	u.step(t.Context(), usageNow)
	check("off")
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("listener still accepting connections")
	}
	var sent model.UsageBatch
	u.post = func(_ context.Context, raw json.RawMessage) (int, error) {
		return 201, json.Unmarshal(raw, &sent)
	}
	u.step(t.Context(), usageNow.Add(150*time.Second))
	if len(sent.Records) != 1 || sent.Records[0].Output != 8 || sent.Records[0].Model != "other" {
		t.Fatal("window lost after stopping the receiver")
	}

	attempts := 0
	u.listen = func(string, string) (net.Listener, error) {
		attempts++
		return nil, errors.New(marker)
	}
	policy.usage.Store(true)
	restart := usageNow.Add(3 * time.Minute)
	u.step(t.Context(), restart)
	check("unavailable")
	u.step(t.Context(), restart.Add(5*time.Minute-time.Nanosecond))
	if attempts != 1 {
		t.Fatal("early bind retry")
	}
	u.step(t.Context(), restart.Add(5*time.Minute))
	if attempts != 2 {
		t.Fatal("missing bind retry")
	}
	policy.usage.Store(false)
	u.step(t.Context(), restart.Add(6*time.Minute))
	check("off")
	want := "AI usage: receiving Claude Code metrics on " + addr + "\nAI usage: receiver stopped\nAI usage: cannot listen on 127.0.0.1:0\n"
	if logs.String() != want {
		t.Fatal("unexpected receiver log content or repeated transition")
	}
}
