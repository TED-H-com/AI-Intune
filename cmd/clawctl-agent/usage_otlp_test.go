package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

var usageNow = time.Date(2026, 12, 29, 7, 0, 0, 0, time.UTC)

const (
	usageID         = "ACED0123-4567-89AB-CDEF-0123456789AB"
	usageResourceID = "12345678-1234-1234-1234-123456789abc"
)

func usagePoint(at time.Time, kind, name, session, fields string) string {
	attrs := fmt.Sprintf(`{"key":"type","value":{"stringValue":%q}}`, kind)
	if name != "" {
		attrs += fmt.Sprintf(`,{"key":"model","value":{"stringValue":%q}}`, name)
	}
	if session != "" {
		attrs += fmt.Sprintf(`,{"key":"session.id","value":{"stringValue":%q}}`, session)
	}
	return fmt.Sprintf(`{"attributes":[%s],"timeUnixNano":"%d",%s}`, attrs, at.UnixNano(), fields)
}

func usageSum(temporality, points string) string {
	return fmt.Sprintf(`{"name":"claude_code.token.usage","sum":{"aggregationTemporality":%s,"dataPoints":[%s]}}`, temporality, points)
}

func usageExport(metrics string) []byte {
	return fmt.Appendf(nil, `{"resourceMetrics":[{"resource":{"attributes":[
		{"key":"service.name","value":{"stringValue":"claude-code"}}]},
		"scopeMetrics":[{"metrics":[%s]}]}]}`, metrics)
}

func TestUsageParsing(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	ref := func(id string) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(id))
		return "hmac:" + hex.EncodeToString(mac.Sum(nil))[:32]
	}
	at := usageNow.Add(37*time.Second + 123*time.Nanosecond)
	input := usagePoint(at, "input", "us.anthropic.claude-opus-5-5-v1:0", usageID, `"asInt":"11"`)
	output := usagePoint(at, "output", "anthropic.claude-sonnet-5-5", "non-uuid", `"asInt":17`)
	read := usagePoint(at, "cacheRead", "claude-haiku-5-5@20261001", "", `"asDouble":2.9`)
	write := usagePoint(at, "cacheCreation", "gpt-5", "", `"asInt":23`)
	points := input + "," + output + "," + read + "," + write
	for _, fields := range []string{`"asInt":-3`, `"asInt":"-1"`, `"asInt":2.5`, `"asInt":"1e2"`,
		`"asDouble":"NaN"`, `"asDouble":"2"`, `"asDouble":-9`, `"asInt":{}`, `"asDouble":true`,
		`"asInt":9,"startTimeUnixNano":"bad"`} {
		points += "," + usagePoint(at, "output", "", "", fields)
	}
	points += "," + usagePoint(at, "unknown", "", "", `"asInt":1`)
	points += `,{"asInt":12,"attributes":[{"key":"type","value":{"stringValue":"output"}}]}`
	points += fmt.Sprintf(`,{"timeUnixNano":%d,"asInt":5,"attributes":[{"key":"type","value":{"stringValue":"input"}},
		{"key":"model","value":{"intValue":1}}]}`, at.UnixNano())
	fixture := fmt.Appendf(nil, `{"resourceMetrics":[
		{"resource":{"attributes":[
		  {"key":"service.name","value":{"stringValue":"claude-code"}},
		  {"key":"session.id","value":{"stringValue":%q}},
		  {"key":"model","value":{"stringValue":"claude-sonnet-5"}}]},
		 "scopeMetrics":[{"scope":{"name":"test"},"metrics":[
		   %s,
		   {"name":"claude_code.token.usage","gauge":{"dataPoints":[%s]}},
		   {"name":"claude_code.other","sum":{"aggregationTemporality":1,"dataPoints":[%s]}}
		 ]}]},
		{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"other"}}]},
		 "scopeMetrics":[{"metrics":[%s]}]}]}`, usageResourceID, usageSum("1", points), input, input, usageSum("1", input))

	m := newUsageMetrics()
	if !m.receive(fixture, key, usageNow) {
		t.Fatal("rejected export")
	}
	for _, raw := range []string{"0", "3", `"AGGREGATION_TEMPORALITY_DELTA"`, `"1"`, "null", "{}"} {
		if !m.receive(usageExport(usageSum(raw, input)), key, usageNow) {
			t.Fatalf("rejected export for temporality %s", raw)
		}
	}
	const start = "2026-12-29T07:00:00Z"
	want := []model.UsageWindow{
		{WindowStart: start, Model: "claude-opus-5-5", SessionRef: ref("aced0123-4567-89ab-cdef-0123456789ab"), InputUncached: 11},
		{WindowStart: start, Model: "claude-sonnet-5-5", Output: 17},
		{WindowStart: start, Model: "claude-haiku-5-5-20261001", SessionRef: ref(usageResourceID), CacheRead: 2},
		{WindowStart: start, Model: "other", SessionRef: ref(usageResourceID), CacheWrite: 23, InputUncached: 5},
	}
	if len(m.windows) != len(want) || len(m.series) != 0 {
		t.Fatalf("got %d windows and %d series", len(m.windows), len(m.series))
	}
	for _, w := range want {
		got := m.windows[usageWindowKey{usageNow, w.Model, w.SessionRef}]
		if got == nil || *got != w {
			t.Errorf("got %+v, want %+v", got, w)
		}
	}
}

func TestUsageCumulative(t *testing.T) {
	m := newUsageMetrics()
	m.seriesCap = 2
	add := func(at time.Time, start string, value int, want int64) {
		t.Helper()
		point := usagePoint(at, "output", "", "", fmt.Sprintf(`"startTimeUnixNano":%s,"asInt":%d`, start, value))
		if !m.receive(usageExport(usageSum("2", point)), nil, at) {
			t.Fatal("rejected export")
		}
		w := m.windows[usageWindowKey{at, "other", ""}]
		if want < 0 {
			if w != nil {
				t.Fatal("unexpected window")
			}
		} else if w == nil || w.Output != want {
			t.Fatalf("got %+v, want output %d", w, want)
		}
	}
	add(usageNow, `"1"`, 10, 10)
	add(usageNow.Add(time.Minute), "1", 25, 15)
	add(usageNow.Add(2*time.Minute), "1", 5, 5)
	add(usageNow.Add(3*time.Minute), `"bad"`, 40, -1)
	add(usageNow.Add(3*time.Minute), "2", 30, 30)
	add(usageNow.Add(4*time.Minute), "3", 40, -1)
	last := usageNow.Add(5 * time.Minute)
	add(last, "1", 12, 7)
	m.closed(last.Add(24*time.Hour - time.Nanosecond))
	if len(m.series) != 1 {
		t.Fatal("unexpected expiry before 24 hours")
	}
	m.closed(last.Add(24 * time.Hour))
	if len(m.series) != 0 {
		t.Fatal("stale series retained")
	}
	add(last.Add(24*time.Hour), "1", 18, 18)
	// No step runs between these requests. The expired counter must
	// release its slot before the receiver checks the cap.
	m.seriesCap = 1
	add(last.Add(48*time.Hour), "3", 40, 40)
}

func TestUsageWindows(t *testing.T) {
	m := newUsageMetrics()
	if m.windowCap != 10000 || m.seriesCap != 10000 {
		t.Fatal("unexpected aggregation limits")
	}
	now := usageNow.In(time.FixedZone("local", 5*3600+30*60))
	add := func(at time.Time, name string, n int64) {
		t.Helper()
		p := usagePoint(at, "input", name, "", fmt.Sprintf(`"asInt":%d`, n))
		if !m.receive(usageExport(usageSum("1", p)), nil, now) {
			t.Fatal("rejected export")
		}
	}
	add(now.Add(-7*24*time.Hour-time.Minute), "", 1)
	add(now.Add(6*time.Minute), "", 1)
	if len(m.windows) != 0 {
		t.Fatal("kept out-of-range windows")
	}
	add(now.Add(-7*24*time.Hour), "", 1)
	add(now.Add(5*time.Minute), "", 1)
	if len(m.windows) != 2 {
		t.Fatal("dropped boundary windows")
	}
	m.windowCap = 3
	add(now.Add(time.Minute-time.Nanosecond), "", 999999999997)
	add(now, "claude-opus-5", 3)
	add(now, "", 7)
	w := m.windows[usageWindowKey{usageNow, "other", ""}]
	if len(m.windows) != 3 || w == nil || w.WindowStart != "2026-12-29T07:00:00Z" || w.InputUncached != 1_000_000_000_000 {
		t.Fatalf("got %d windows, current %+v", len(m.windows), w)
	}
}
