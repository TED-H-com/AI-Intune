package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const (
	usageStateSchema = "usage-agent-state/v1"
	usageSpoolLimit  = 10 << 20
)

type usageState struct {
	Schema string `json:"schema"`
	Last   int64  `json:"last_batch_seq"`
}

// Keep only the metadata needed to prune queued files during upload pauses.
type usageSpool struct {
	loaded bool
	last   int64
	files  []usageFile // ascending sequence
}

type usageFile struct {
	seq    int64
	size   int
	oldest time.Time
}

func (u *usageAgent) batchPath(seq int64) string {
	return filepath.Join(u.dir, "spool", fmt.Sprintf("%020d.json", seq))
}

func (u *usageAgent) loadSpool() error {
	var state usageState
	raw, err := readPrivateRegularFile(filepath.Join(u.dir, "state.json"), 4096)
	if err == nil && aipolicy.DecodeStrict(raw, &state) == nil && state.Schema == usageStateSchema {
		u.spool.last = max(0, state.Last)
	}

	// ReadDir sorts the fixed-width sequence names oldest first.
	entries, err := os.ReadDir(filepath.Join(u.dir, "spool"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || len(name) != 25 || name[20:] != ".json" {
			continue
		}
		seq, err := strconv.ParseInt(name[:20], 10, 64)
		if err != nil || seq < 0 || name != fmt.Sprintf("%020d.json", seq) {
			continue
		}
		u.spool.last = max(u.spool.last, seq)
		path := u.batchPath(seq)
		raw, err := readPrivateRegularFile(path, model.UsageBatchMaxBytes)
		var b model.UsageBatch
		if err != nil || aipolicy.DecodeStrict(raw, &b) != nil || b.CheckShape() != nil || b.BatchSeq != seq {
			_ = os.Remove(path)
			continue
		}
		oldest := b.Records[0].WindowStart
		for _, r := range b.Records[1:] {
			oldest = min(oldest, r.WindowStart)
		}
		at, _ := time.Parse(time.RFC3339, oldest)
		u.spool.files = append(u.spool.files, usageFile{seq, len(raw), at})
	}
	u.spool.loaded = true
	return nil
}

func (u *usageAgent) pruneSpool(now time.Time) {
	var size int
	kept := u.spool.files[:0]
	for _, f := range u.spool.files {
		if f.oldest.Before(now.Add(-usageRetention)) {
			_ = os.Remove(u.batchPath(f.seq))
			continue
		}
		size += f.size
		kept = append(kept, f)
	}
	for size > usageSpoolLimit {
		_ = os.Remove(u.batchPath(kept[0].seq))
		size -= kept[0].size
		kept = kept[1:]
	}
	u.spool.files = kept
}

func (m *usageMetrics) closed(now time.Time) []model.UsageWindow {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireSeries(now)
	var records []model.UsageWindow
	for k, w := range m.windows {
		if now.Sub(k.start) < 150*time.Second {
			continue
		}
		delete(m.windows, k)
		if w.InputUncached != 0 || w.Output != 0 || w.CacheRead != 0 || w.CacheWrite != 0 {
			records = append(records, *w)
		}
	}
	return records
}

// On a local write failure, merge unsaved counts with any late arrivals.
// No disk operation holds the receiver lock.
func (m *usageMetrics) restore(records []model.UsageWindow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range records {
		start, _ := time.Parse(time.RFC3339, r.WindowStart)
		k := usageWindowKey{start, r.Model, r.SessionRef}
		if w := m.windows[k]; w != nil {
			w.InputUncached = min(model.UsageCountMax, w.InputUncached+r.InputUncached)
			w.Output = min(model.UsageCountMax, w.Output+r.Output)
			w.CacheRead = min(model.UsageCountMax, w.CacheRead+r.CacheRead)
			w.CacheWrite = min(model.UsageCountMax, w.CacheWrite+r.CacheWrite)
		} else if len(m.windows) < m.windowCap {
			m.windows[k] = &r
		}
	}
}

func (u *usageAgent) closeWindows(now time.Time) {
	if !u.spool.loaded && u.loadSpool() != nil {
		return
	}
	records := u.metrics.closed(now)
	slices.SortFunc(records, func(a, b model.UsageWindow) int {
		return cmp.Or(cmp.Compare(a.WindowStart, b.WindowStart), cmp.Compare(a.Model, b.Model), cmp.Compare(a.SessionRef, b.SessionRef))
	})
	for len(records) > 0 {
		n := min(len(records), model.UsageBatchMaxRecords)
		if err := u.writeBatch(records[:n], now); err != nil {
			u.metrics.restore(records)
			break
		}
		records = records[n:]
	}
	u.pruneSpool(now)
}

func (u *usageAgent) writeBatch(records []model.UsageWindow, now time.Time) error {
	b := model.UsageBatch{
		Schema: model.UsageBatchSchema, Source: model.UsageSourceClaudeCode,
		BatchSeq: max(u.spool.last+1, now.UnixMilli()), Records: records,
	}
	err := b.CheckShape()
	if err == nil {
		err = b.CheckRecords(now)
	}
	if err != nil {
		log.Printf("AI usage: invalid batch %d: %s", b.BatchSeq, err.(*model.UsageBatchError).Code)
		return nil
	}

	// Reserve the sequence durably before the upload file can appear.
	state, err := json.Marshal(usageState{usageStateSchema, b.BatchSeq})
	if err != nil {
		return err
	}
	if err := writePrivateFile(filepath.Join(u.dir, "state.json"), state); err != nil {
		return err
	}
	u.spool.last = b.BatchSeq
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err := writePrivateFile(u.batchPath(b.BatchSeq), raw); err != nil {
		return err
	}
	at, _ := time.Parse(time.RFC3339, records[0].WindowStart)
	u.spool.files = append(u.spool.files, usageFile{b.BatchSeq, len(raw), at})
	return nil
}
