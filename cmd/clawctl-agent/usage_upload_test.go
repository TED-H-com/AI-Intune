package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

type usageReply struct {
	seq    int64
	status int
	code   string
}

// Expect one request per reply, including retries of exactly the same bytes.
func usageHub(t *testing.T, replies []usageReply) (*usageAgent, func() int) {
	t.Helper()
	bodies := make(map[int64][]byte)
	for _, reply := range replies {
		bodies[reply.seq] = usageBatchBytes(t, reply.seq, []model.UsageWindow{{
			WindowStart: "2026-12-29T06:00:00Z", Model: "other", Output: reply.seq,
		}})
	}
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.RequestURI() != "/v1/usage/batches" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer usage-test" {
			t.Error("unexpected usage endpoint or headers")
		}
		i := int(calls.Add(1)) - 1
		if i >= len(replies) {
			t.Error("extra upload")
			w.WriteHeader(400)
			return
		}
		reply := replies[i]
		raw, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(raw, bodies[reply.seq]) {
			t.Errorf("request %d does not match file %d", i, reply.seq)
		}
		w.WriteHeader(reply.status)
		fmt.Fprintf(w, `{"code":%q,"message":"private-hub-marker"}`, reply.code)
	}))
	t.Cleanup(hub.Close)
	u, _ := newUsageTest(t, config{HubURL: hub.URL, AgentToken: "usage-test"})
	for seq, body := range bodies {
		seedUsageFile(t, u, seq, body)
	}
	return u, func() int { return int(calls.Load()) }
}

func TestUsageUpload(t *testing.T) {
	logs := usageLogs(t)
	u, calls := usageHub(t, []usageReply{
		{1, 201, ""}, {2, 200, ""}, {3, 400, "BAD_REQUEST"},
		{4, 409, "DIGEST_CONFLICT"}, {5, 413, "BATCH_TOO_LARGE"},
		{6, 400, "SCHEMA_UNSUPPORTED"}, {7, 400, "WINDOW_INVALID"},
		{8, 400, "private-code-marker"}, {9, 201, ""}, {10, 201, ""}, {11, 201, ""},
	})
	u.step(t.Context(), usageNow)
	if calls() != 10 {
		t.Fatalf("got %d requests, want 10", calls())
	}
	checkUsageFiles(t, u, 11)
	u.step(t.Context(), usageNow.Add(15*time.Second))
	if calls() != 11 {
		t.Fatal("last file not sent")
	}
	checkUsageFiles(t, u)
	const want = `AI usage: the Hub refused batch 3: HTTP 400 BAD_REQUEST
AI usage: the Hub refused batch 4: HTTP 409 DIGEST_CONFLICT
AI usage: the Hub refused batch 5: HTTP 413 BATCH_TOO_LARGE
AI usage: the Hub refused batch 6: HTTP 400 SCHEMA_UNSUPPORTED
AI usage: the Hub refused batch 7: HTTP 400 WINDOW_INVALID
AI usage: the Hub refused batch 8: HTTP 400 unknown
`
	if logs.String() != want {
		t.Fatal("unexpected refusal logs or Hub response text")
	}
}

func TestUsageUploadPauses(t *testing.T) {
	logs := usageLogs(t)
	u, calls := usageHub(t, []usageReply{
		{1, 404, ""}, {1, 401, ""}, {1, 403, ""},
		{1, 503, ""}, {1, 503, ""}, {1, 503, ""}, {1, 503, ""},
		{1, 503, ""}, {1, 503, ""}, {1, 503, ""}, {1, 200, ""},
		{2, 503, ""}, {2, 201, ""},
	})
	now := usageNow
	const paused = "AI usage: uploads paused\n"
	const resumed = "AI usage: uploads resumed\n"
	for i, minutes := range []int{60, 10, 10, 1, 2, 4, 8, 16, 30, 30} {
		u.step(t.Context(), now)
		now = now.Add(time.Duration(minutes) * time.Minute)
		u.step(t.Context(), now.Add(-time.Nanosecond))
		if calls() != i+1 || logs.String() != paused {
			t.Fatalf("pause %d: %d requests or unexpected log", i, calls())
		}
		checkUsageFiles(t, u, 1, 2)
	}
	u.step(t.Context(), now)
	checkUsageFiles(t, u, 2)
	u.step(t.Context(), now.Add(time.Minute-time.Nanosecond))
	if calls() != 12 || logs.String() != paused+resumed+paused {
		t.Fatal("success did not resume uploads before the next pause")
	}
	u.step(t.Context(), now.Add(time.Minute))
	if calls() != 13 || logs.String() != paused+resumed+paused+resumed {
		t.Fatal("success did not reset backoff")
	}
	checkUsageFiles(t, u)
}

func TestUsageUploadUnexpected(t *testing.T) {
	logs := usageLogs(t)
	u, _ := newUsageTest(t, config{})
	seedUsageFile(t, u, 1, usageBatchBytes(t, 1, []model.UsageWindow{{
		WindowStart: "2026-12-29T06:00:00Z", Model: "other", Output: 1,
	}}))
	calls := 0
	u.post = func(context.Context, json.RawMessage) (int, error) {
		calls++
		switch calls {
		case 1:
			return 200, errors.New("private-transport-marker")
		case 2:
			return 202, nil
		default:
			return 200, nil
		}
	}
	for _, minutes := range []int{0, 1, 2} {
		u.step(t.Context(), usageNow.Add(time.Duration(minutes)*time.Minute))
		checkUsageFiles(t, u, 1)
	}
	u.step(t.Context(), usageNow.Add(3*time.Minute))
	checkUsageFiles(t, u)
	if calls != 3 || logs.String() != "AI usage: uploads paused\nAI usage: uploads resumed\n" {
		t.Fatal("unexpected transport retry or log")
	}
}
