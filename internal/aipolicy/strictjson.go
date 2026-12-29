package aipolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"unicode/utf8"
)

var (
	documentKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	errJSON     = errors.New("invalid JSON document")
)

// DecodeStrict decodes one JSON document whose keys all match the document
// key pattern, rejecting unknown fields, duplicate keys and trailing data.
func DecodeStrict(b []byte, v any) error { return decodeStrict(b, v) }

func decodeStrict(b []byte, v any) error {
	if !validJSON(b, true) {
		return errJSON
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil {
		return errJSON
	}
	return nil
}

// Check keys before decoding into maps or structs can discard duplicates.
// Settings files share this check but allow arbitrary keys.
func validJSON(b []byte, restrictKeys bool) bool {
	if !utf8.Valid(b) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if !walkJSON(dec, restrictKeys) || dec.More() {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

func walkJSON(dec *json.Decoder, restrictKeys bool) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for dec.More() {
			k, err := dec.Token()
			key, ok := k.(string)
			if err != nil || !ok || seen[key] || (restrictKeys && !documentKey.MatchString(key)) {
				return false
			}
			seen[key] = true
			if !walkJSON(dec, restrictKeys) {
				return false
			}
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		for dec.More() {
			if !walkJSON(dec, restrictKeys) {
				return false
			}
		}
		end, err := dec.Token()
		return err == nil && end == json.Delim(']')
	default:
		return true
	}
}
