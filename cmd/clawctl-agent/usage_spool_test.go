package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func usageBatchBytes(t *testing.T, seq int64, records []model.UsageWindow) []byte {
	t.Helper()
	raw, err := json.Marshal(model.UsageBatch{
		Schema: "usage-batch/v1", Source: "claude-code-otel", BatchSeq: seq, Records: records,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func usageFileName(u *usageAgent, seq int64) string {
	return filepath.Join(u.dir, "spool", fmt.Sprintf("%020d.json", seq))
}

func seedUsageFile(t *testing.T, u *usageAgent, seq int64, body []byte) {
	t.Helper()
	if err := writePrivateFile(usageFileName(u, seq), body); err != nil {
		t.Fatal(err)
	}
}

func checkUsageFiles(t *testing.T, u *usageAgent, want ...int64) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(u.dir, "spool"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Fatalf("found %d files, want %d", len(entries), len(want))
	}
	for i, seq := range want {
		if entries[i].Name() != fmt.Sprintf("%020d.json", seq) {
			t.Fatalf("file %d = %q, want sequence %d", i, entries[i].Name(), seq)
		}
	}
}

func TestUsageSpool(t *testing.T) {
	u, _ := newUsageTest(t, config{})
	now := usageNow.Add(150 * time.Second)
	u.retryAt = now.Add(time.Hour)
	// Insert in reverse order, with a zero record among the nonzero ones.
	var want []model.UsageWindow
	for i := range 501 {
		name, session := "claude-haiku-5", i+1000
		if i >= 250 {
			name, session = "other", i
		}
		want = append(want, model.UsageWindow{
			WindowStart: "2026-12-29T07:00:00Z", Model: name,
			SessionRef: fmt.Sprintf("hmac:%032x", session), CacheRead: int64(i + 1),
		})
	}
	for i := len(want) - 1; i >= 0; i-- {
		r := want[i]
		u.metrics.windows[usageWindowKey{usageNow, r.Model, r.SessionRef}] = &r
	}
	u.metrics.windows[usageWindowKey{usageNow, "other", ""}] = &model.UsageWindow{
		WindowStart: "2026-12-29T07:00:00Z", Model: "other",
	}
	u.step(t.Context(), now.Add(-time.Nanosecond))
	checkUsageFiles(t, u)
	if len(u.metrics.windows) != 502 {
		t.Fatal("windows closed before 150 seconds")
	}
	u.step(t.Context(), now)
	first := now.UnixMilli()
	checkUsageFiles(t, u, first, first+1)
	if len(u.metrics.windows) != 0 {
		t.Fatal("closed windows still held")
	}
	requirePrivateBytes(t, usageFileName(u, first), usageBatchBytes(t, first, want[:500]))
	requirePrivateBytes(t, usageFileName(u, first+1), usageBatchBytes(t, first+1, want[500:]))
	requirePrivateBytes(t, filepath.Join(u.dir, "state.json"),
		fmt.Appendf(nil, `{"schema":"usage-agent-state/v1","last_batch_seq":%d}`, first+1))

	// With no queued files left, only state.json can prevent reuse.
	u.post = func(context.Context, json.RawMessage) (int, error) { return 200, nil }
	u.step(t.Context(), u.retryAt)
	checkUsageFiles(t, u)
	restart, _ := newUsageTest(t, config{})
	restart.dir = u.dir
	restart.retryAt = now.Add(time.Hour)
	restart.metrics.restore(want[:1])
	restart.step(t.Context(), now)
	checkUsageFiles(t, restart, first+2)
	requirePrivateBytes(t, usageFileName(restart, first+2), usageBatchBytes(t, first+2, want[:1]))
}

func TestUsageSpoolRecovery(t *testing.T) {
	u, _ := newUsageTest(t, config{})
	u.retryAt = usageNow.Add(24 * time.Hour)
	now := usageNow.Add(3 * time.Minute)
	seq := now.UnixMilli() + 20
	r := model.UsageWindow{WindowStart: "2026-12-29T07:00:00Z", Model: "other", Output: 2}
	if err := writePrivateFile(filepath.Join(u.dir, "state.json"), []byte("{")); err != nil {
		t.Fatal(err)
	}
	seedUsageFile(t, u, 1, []byte("{"))
	seedUsageFile(t, u, 2, usageBatchBytes(t, 2, nil))
	raw := usageBatchBytes(t, 3, []model.UsageWindow{r})
	seedUsageFile(t, u, 3, append([]byte(`{"unexpected":true,`), raw[1:]...))
	seedUsageFile(t, u, seq, usageBatchBytes(t, seq, []model.UsageWindow{r}))
	u.metrics.restore([]model.UsageWindow{r})
	u.step(t.Context(), now)
	checkUsageFiles(t, u, seq, seq+1)
	requirePrivateBytes(t, usageFileName(u, seq+1), usageBatchBytes(t, seq+1, []model.UsageWindow{r}))

	logs := usageLogs(t)
	r.Model = "invalid-marker"
	u.metrics.restore([]model.UsageWindow{r})
	u.step(t.Context(), now)
	u.step(t.Context(), now)
	checkUsageFiles(t, u, seq, seq+1)
	if logs.String() != fmt.Sprintf("AI usage: invalid batch %d: WINDOW_INVALID\n", seq+2) {
		t.Fatal("invalid batch must log just its code once")
	}
}

func TestUsageSpoolAge(t *testing.T) {
	u, _ := newUsageTest(t, config{})
	u.retryAt = usageNow.Add(time.Hour)
	fresh := model.UsageWindow{WindowStart: "2026-12-29T06:00:00Z", Model: "other", Output: 2}
	old := model.UsageWindow{WindowStart: "2026-12-22T07:00:00Z", Model: "other", Output: 1}
	seedUsageFile(t, u, 1, usageBatchBytes(t, 1, []model.UsageWindow{fresh}))
	seedUsageFile(t, u, 2, usageBatchBytes(t, 2, []model.UsageWindow{fresh, old}))
	u.step(t.Context(), usageNow)
	checkUsageFiles(t, u, 1, 2)
	u.step(t.Context(), usageNow.Add(time.Nanosecond))
	checkUsageFiles(t, u, 1)
}

func TestUsageSpoolSize(t *testing.T) {
	u, _ := newUsageTest(t, config{})
	u.retryAt = usageNow.Add(time.Hour)
	records := []model.UsageWindow{{WindowStart: "2026-12-29T06:00:00Z", Model: "other", Output: 1}}
	// Forty valid files of exactly 256 KiB fill the 10 MiB spool.
	var want []int64
	for seq := int64(1); seq <= 40; seq++ {
		raw := usageBatchBytes(t, seq, records)
		raw = append(raw, bytes.Repeat([]byte(" "), (256<<10)-len(raw))...)
		seedUsageFile(t, u, seq, raw)
		want = append(want, seq)
	}
	u.step(t.Context(), usageNow)
	checkUsageFiles(t, u, want...)
	u.metrics.restore(records)
	u.step(t.Context(), usageNow)
	checkUsageFiles(t, u, append(want[1:], usageNow.UnixMilli())...)
}

func TestUsageKey(t *testing.T) {
	u, policy := newUsageTest(t, config{})
	if err := writePrivateFile(u.keyPath, make([]byte, 31)); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{9}, 32)
	u.rand = bytes.NewReader(key)
	policy.usage.Store(true)
	u.step(t.Context(), usageNow)
	requirePrivateBytes(t, u.keyPath, key)
	policy.usage.Store(false)
	u.step(t.Context(), usageNow)
	policy.usage.Store(true)
	u.step(t.Context(), usageNow)
	if u.State() != "listening" {
		t.Fatal("key was not reused")
	}
	requirePrivateBytes(t, u.keyPath, key)
}
