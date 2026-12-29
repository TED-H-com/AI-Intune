package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const usageRetention = 7 * 24 * time.Hour

type otlpExport struct {
	Resources []struct {
		Resource struct {
			Attributes otlpAttributes `json:"attributes"`
		} `json:"resource"`
		Scopes []struct {
			Metrics []struct {
				Name string `json:"name"`
				Sum  *struct {
					Temporality json.RawMessage `json:"aggregationTemporality"`
					Points      []otlpPoint     `json:"dataPoints"`
				} `json:"sum"`
			} `json:"metrics"`
		} `json:"scopeMetrics"`
	} `json:"resourceMetrics"`
}

type otlpAttributes []struct {
	Key   string `json:"key"`
	Value struct {
		String *string `json:"stringValue"`
	} `json:"value"`
}

func (attrs otlpAttributes) get(key, fallback string) string {
	for _, a := range attrs {
		if a.Key == key && a.Value.String != nil {
			return *a.Value.String
		}
	}
	return fallback
}

type otlpPoint struct {
	Attributes otlpAttributes  `json:"attributes"`
	Start      json.RawMessage `json:"startTimeUnixNano"`
	Time       json.RawMessage `json:"timeUnixNano"`
	Int        json.RawMessage `json:"asInt"`
	Double     json.RawMessage `json:"asDouble"`
}

func otlpInteger(raw json.RawMessage) (uint64, bool) {
	var s string
	if len(raw) > 0 && raw[0] == '"' {
		if json.Unmarshal(raw, &s) != nil {
			return 0, false
		}
	} else {
		s = string(raw)
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

func (p otlpPoint) count() (uint64, bool) {
	if p.Int != nil {
		return otlpInteger(p.Int)
	}
	if len(p.Double) == 0 || p.Double[0] == '"' {
		return 0, false
	}
	n, err := strconv.ParseFloat(string(p.Double), 64)
	if err != nil || n < 0 {
		return 0, false
	}
	if n >= math.MaxUint64 {
		return math.MaxUint64, true
	}
	return uint64(n), true
}

var usageUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func usageSessionRef(key []byte, id string) string {
	if len(id) != 36 {
		return ""
	}
	id = strings.ToLower(id)
	if !usageUUID.MatchString(id) {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	return "hmac:" + hex.EncodeToString(mac.Sum(nil)[:16])
}

type usageWindowKey struct {
	start          time.Time
	model, session string
}

type usageSeriesKey struct {
	start                uint64
	model, session, kind string
}

type usageCounter struct {
	value uint64
	seen  time.Time
}

type usageMetrics struct {
	mu        sync.Mutex
	windows   map[usageWindowKey]*model.UsageWindow
	series    map[usageSeriesKey]usageCounter
	windowCap int
	seriesCap int
}

func newUsageMetrics() usageMetrics {
	return usageMetrics{
		windows:   make(map[usageWindowKey]*model.UsageWindow),
		series:    make(map[usageSeriesKey]usageCounter),
		windowCap: 10000,
		seriesCap: 10000,
	}
}

// receive accepts one object. The decoder skips fields of the wrong type,
// so unrelated metrics and bad points cannot reject a valid export.
func (m *usageMetrics) receive(body, key []byte, now time.Time) bool {
	body = bytes.TrimLeft(body, " \t\r\n")
	if len(body) == 0 || body[0] != '{' {
		return false
	}
	var export otlpExport
	var mismatch *json.UnmarshalTypeError
	if err := json.Unmarshal(body, &export); err != nil && !errors.As(err, &mismatch) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// A series may have expired since the last step, freeing a slot.
	m.expireSeries(now)
	for _, resource := range export.Resources {
		attrs := resource.Resource.Attributes
		if attrs.get("service.name", "") != "claude-code" {
			continue
		}
		session := attrs.get("session.id", "")
		for _, scope := range resource.Scopes {
			for _, metric := range scope.Metrics {
				if metric.Name != "claude_code.token.usage" || metric.Sum == nil {
					continue
				}
				temporality := string(metric.Sum.Temporality)
				if temporality != "1" && temporality != "2" {
					continue
				}
				for _, point := range metric.Sum.Points {
					m.add(point, temporality == "2", session, key, now)
				}
			}
		}
	}
	return true
}

func (m *usageMetrics) expireSeries(now time.Time) {
	for k, c := range m.series {
		if now.Sub(c.seen) >= 24*time.Hour {
			delete(m.series, k)
		}
	}
}

func (m *usageMetrics) add(p otlpPoint, cumulative bool, session string, key []byte, now time.Time) {
	kind := p.Attributes.get("type", "")
	switch kind {
	case "input", "output", "cacheRead", "cacheCreation":
	default:
		return
	}
	ns, ok := otlpInteger(p.Time)
	if !ok || ns > math.MaxInt64 {
		return
	}
	minute := time.Unix(0, int64(ns)).UTC().Truncate(time.Minute)
	if minute.Before(now.Add(-usageRetention)) || minute.After(now.Add(5*time.Minute)) {
		return
	}
	value, ok := p.count()
	if !ok {
		return
	}
	var start uint64
	if p.Start != nil {
		if start, ok = otlpInteger(p.Start); !ok {
			return
		}
	}
	k := usageWindowKey{
		start:   minute,
		model:   aipolicy.NormalizeUsageModel(p.Attributes.get("model", "")),
		session: usageSessionRef(key, p.Attributes.get("session.id", session)),
	}
	window := m.windows[k]
	if window == nil && len(m.windows) >= m.windowCap {
		return
	}
	if cumulative {
		// Use the keyed identity here too, so the raw UUID dies with the request.
		series := usageSeriesKey{start, k.model, k.session, kind}
		last, exists := m.series[series]
		if !exists && len(m.series) >= m.seriesCap {
			return
		}
		m.series[series] = usageCounter{value, now}
		if exists && value >= last.value {
			value -= last.value
		}
	}
	if window == nil {
		window = &model.UsageWindow{
			WindowStart: minute.Format(time.RFC3339), Model: k.model, SessionRef: k.session,
		}
		m.windows[k] = window
	}
	delta := int64(model.UsageCountMax)
	if value < model.UsageCountMax {
		delta = int64(value)
	}
	switch kind {
	case "input":
		window.InputUncached = min(model.UsageCountMax, window.InputUncached+delta)
	case "output":
		window.Output = min(model.UsageCountMax, window.Output+delta)
	case "cacheRead":
		window.CacheRead = min(model.UsageCountMax, window.CacheRead+delta)
	case "cacheCreation":
		window.CacheWrite = min(model.UsageCountMax, window.CacheWrite+delta)
	}
}
