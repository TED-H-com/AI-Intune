package operatorclient

import (
	"strings"
	"testing"
)

func TestDecodeStrictJSONDocumentRejectsAmbiguousNestedResponses(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}
	type response struct {
		Items []item `json:"items"`
	}

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"duplicate nested field", `{"items":[{"name":"a","name":"b"}]}`, "duplicate object field"},
		{"unknown nested field", `{"items":[{"name":"a","secret":"b"}]}`, "unknown field"},
		{"case alias", `{"Items":[]}`, "unknown field"},
		{"missing field", `{}`, "missing field"},
		{"null required scalar", `{"items":[{"name":null}]}`, "null is not allowed"},
		{"trailing document", `{"items":[]} {"items":[]}`, "trailing JSON"},
		{"non object", `[]`, "must be a JSON object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got response
			err := decodeStrictJSONDocument([]byte(tt.raw), "test", &got)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v, want substring %q", err, tt.want)
			}
		})
	}

	var got response
	if err := decodeStrictJSONDocument([]byte(`{"items":[{"name":"a"}]}`), "test", &got); err != nil {
		t.Fatalf("valid response: %v", err)
	}
	if len(got.Items) != 1 || got.Items[0].Name != "a" {
		t.Fatalf("decoded response=%+v", got)
	}
}

// A Hub newer than the client may add a field to an answer. The strict
// decoder still refuses it, and the error tells the operator that the client
// is probably older than the Hub and how to check both versions. Other
// refusals carry no such hint, because a version mismatch does not explain them.
func TestDecodeStrictJSONDocumentSaysAnUnknownFieldMeansAnOlderClient(t *testing.T) {
	type job struct {
		ID string `json:"id"`
	}
	type response struct {
		Jobs []job `json:"jobs"`
	}

	var got response
	err := decodeStrictJSONDocument([]byte(`{"jobs":[{"id":"j1","digest":"sha256:abc"}]}`), "disk job list", &got)
	if err == nil {
		t.Fatal("a field the client does not know was accepted")
	}
	for _, want := range []string{
		`invalid disk job list response: field "jobs": item 0: unknown field "digest"`,
		"this client is probably older than the Hub",
		"`clawctl-hub version`",
		"/version",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error=%v, want substring %q", err, want)
		}
	}

	_, err = decodeMachineChannelResponse([]byte(`{"machine_id":"m","display_name":"m","previous_channel":"stable","channel":"canary","revision":2,"replayed":false,"batch":1}`))
	if err == nil || !strings.Contains(err.Error(), `unknown success response field "batch"`) ||
		!strings.Contains(err.Error(), "this client is probably older than the Hub") {
		t.Fatalf("machine channel answer with a new field: error=%v", err)
	}

	for _, raw := range []string{`{}`, `{"jobs":[{"id":"a","id":"b"}]}`, `{"jobs":[{"id":null}]}`} {
		err := decodeStrictJSONDocument([]byte(raw), "disk job list", &got)
		if err == nil || strings.Contains(err.Error(), "older than the Hub") {
			t.Fatalf("raw=%s error=%v, want a refusal without the older-client hint", raw, err)
		}
	}
}
