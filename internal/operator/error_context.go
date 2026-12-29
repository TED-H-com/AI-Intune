package operator

import (
	"encoding/json"
	"maps"
	"slices"
)

const (
	ErrorContextDepth      = 6
	ErrorContextEntries    = 64
	ErrorContextBytes      = 8192
	ErrorContextValueBytes = 1024
)

type contextBudget struct {
	entries   int
	truncated bool
}

// Keep valid JSON even when the encoded size (including escaping) reaches the cap.
// Stable key order makes the retained subset reproducible across reads.
func projectErrorContext(value map[string]any) (json.RawMessage, bool) {
	if value == nil {
		return json.RawMessage("{}"), false
	}
	b := contextBudget{entries: ErrorContextEntries}
	raw := b.encode(value, 0, ErrorContextBytes)
	return raw, b.truncated
}

func (b *contextBudget) text(value string) string {
	text, cut, _ := scrubBoundedText(value, ErrorContextValueBytes)
	b.truncated = b.truncated || cut
	return text
}

func (b *contextBudget) encode(value any, depth, budget int) []byte {
	if depth >= ErrorContextDepth || budget < 2 {
		b.truncated = true
		return nil
	}
	// Reserve two bytes for the enclosing object or array and one comma
	// between consecutive entries. Keys are charged at their JSON size.
	remaining := budget - 2
	add := func(keyBytes int, item any) json.RawMessage {
		if b.entries == 0 {
			b.truncated = true
			return nil
		}
		b.entries--
		part := b.encode(item, depth+1, remaining-keyBytes)
		remaining -= keyBytes + len(part) + 1
		return part
	}
	switch x := value.(type) {
	case map[string]any:
		fields := make(map[string]json.RawMessage)
		for _, k := range slices.Sorted(maps.Keys(x)) {
			key := b.text(k)
			if _, exists := fields[key]; exists {
				b.truncated = true
				continue
			}
			raw, _ := json.Marshal(key)
			part := add(len(raw)+1, x[k])
			if part == nil {
				break
			}
			fields[key] = part
		}
		// Scrubbing can change key order. Marshal in projected key order so
		// the same context passes client validation after decoding.
		value = fields
	case []any:
		items := []json.RawMessage{}
		for _, v := range x {
			part := add(0, v)
			if part == nil {
				break
			}
			items = append(items, part)
		}
		value = items
	case string:
		value = b.text(x)
	}
	out, err := json.Marshal(value)
	if err != nil || len(out) > budget {
		b.truncated = true
		return nil
	}
	return out
}

// ValidErrorContext checks the same bounds before a client prints the JSON.
func ValidErrorContext(raw json.RawMessage) bool {
	var value map[string]any
	if len(raw) > ErrorContextBytes || json.Unmarshal(raw, &value) != nil || value == nil {
		return false
	}
	safe, cut := projectErrorContext(value)
	return !cut && string(safe) == string(raw)
}
