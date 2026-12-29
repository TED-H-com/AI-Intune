package main

// The full response schemas in docs/openapi/operator-v1.json are generated
// from Go types, so a type can drift from what a handler writes (a custom
// MarshalJSON, an omitempty, a nil slice). This test asks the real handlers:
// a store-backed Hub with an enrolled machine, a check-in, an observation, a
// job and a deployment answers each full-schema read through the operator
// mux, and every body is validated against the document. Properties the
// document does not list fail the test, so "full" stays a promise.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func TestOperatorOpenAPIFullSchemasMatchHubResponses(t *testing.T) {
	doc := readOperatorOpenAPIDocument(t)
	f := observedOperatorFixture(t)
	// The console serves the join list. Include a live installer in its schema check.
	ui, err := web.New(f.store, "")
	if err != nil {
		t.Fatal(err)
	}
	svc := operator.New(f.store)
	ui.SetOperatorService(svc)
	ui.Routes(f.mux)
	if _, err := svc.StartJoin(operator.JoinStart{Hostname: "sample-host-1", OS: "linux", Arch: "amd64", User: "sample-agent"}, "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{SentAt: now, AgentStartedAt: now}, now); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordObservation(f.machine.id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{NodeVersion: "24.15.0"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetMachineChannel(f.machine.id, "canary"); err != nil {
		t.Fatal(err)
	}
	record := writeJobTestArtifact(t, f.artifactsDir, "2026.9.8", "openapi-conformance")
	record.EnginesNode = ">=24.15.0 <25"
	if err := writeArtifactSidecar(f.artifactsDir, record); err != nil {
		t.Fatal(err)
	}
	deployment := createDeploymentReadCLITestDeployment(t, f.store, f.machine.id, f.artifactsDir, record, "openapi-conformance")
	jobID := f.newJob(t, "sha256:"+strings.Repeat("a", 64))
	// A registry row that never reported and whose ticket expired is a stale
	// candidate, so the stale review has an item to describe.
	if _, err := f.store.DB().Exec(`INSERT INTO machine_registry(machine_id,display_name,created_at) VALUES(?,?,?)`,
		"stale-openapi", "stale-openapi", now.Add(-25*time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB().Exec(`INSERT INTO enrollment_tokens(token_hash,display_name,used_by,created_at,expires_at) VALUES(?,?,?,?,?)`,
		"stale-openapi", "stale-openapi", "stale-openapi", now.Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}

	if err := f.store.RecordAudit(store.AuditEntry{Action: store.AuditFindingReopen, MachineID: f.machine.id, Subject: "credential.health / sample-provider", OK: true}); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ pattern, path string }{
		{"GET /v1/operator/audit-events", "/v1/operator/audit-events"},
		{"GET /v1/operator/ai-roles", "/v1/operator/ai-roles"},
		{"GET /v1/operator/ai-policy", "/v1/operator/ai-policy"},
		{"GET /v1/operator/ai-file-restores", "/v1/operator/ai-file-restores?machine=" + f.machine.id},
		{"GET /v1/operator/usage", "/v1/operator/usage?machine=" + f.machine.id},
		{"GET /v1/operator/machines", "/v1/operator/machines"},
		{"GET /v1/operator/machines/{id}", "/v1/operator/machines/" + f.machine.id},
		{"GET /v1/operator/machines/{id}/evidence", "/v1/operator/machines/" + f.machine.id + "/evidence"},
		{"GET /v1/operator/machines/{id}/credential", "/v1/operator/machines/" + f.machine.id + "/credential"},
		{"GET /v1/operator/stale-machines", "/v1/operator/stale-machines"},
		{"GET /v1/operator/joins", "/v1/operator/joins"},
		{"GET /v1/operator/jobs", "/v1/operator/jobs"},
		{"GET /v1/operator/jobs/{id}", "/v1/operator/jobs/" + jobID},
		{"GET /v1/operator/deployments", "/v1/operator/deployments"},
		{"GET /v1/operator/deployments/{id}", "/v1/operator/deployments/" + deployment.DeploymentID},
		{"GET /v1/operator/compliance", "/v1/operator/compliance"},
		{"GET /v1/operator/software-report", "/v1/operator/software-report"},
		{"GET /v1/operator/openclaw-installs", "/v1/operator/openclaw-installs"},
		{"GET /v1/operator/update-rings", "/v1/operator/update-rings"},
		{"GET /v1/operator/update-rings/{ring}", "/v1/operator/update-rings/canary"},
	}
	validator := openAPIValidator{root: doc}
	for _, tc := range cases {
		t.Run(tc.pattern, func(t *testing.T) {
			op := openAPIDocumentOperation(t, doc, tc.pattern)
			if op["x-clawctl-response-schema"] != "full" {
				t.Fatalf("%s is not marked as a full response schema", tc.pattern)
			}
			schema := openAPIDocumentSuccessSchema(t, op, "200")
			rec := openAPIViewRequest(f.mux, tc.path)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d: %s", tc.path, rec.Code, rec.Body.String())
			}
			value := decodeOpenAPIJSON(t, rec.Body.Bytes())
			if problems := validator.validate("$", schema, value, true); len(problems) != 0 {
				t.Fatalf("GET %s does not match the document:\n%s", tc.path, strings.Join(problems, "\n"))
			}
		})
	}

	// A refusal from the same Hub matches the shared error envelope.
	rec := openAPIViewRequest(f.mux, "/v1/operator/machines/no-such-machine")
	if rec.Code < 400 {
		t.Fatalf("unknown machine = %d", rec.Code)
	}
	envelope := doc["components"].(map[string]any)["schemas"].(map[string]any)["ErrorEnvelope"].(map[string]any)
	if problems := validator.validate("$", envelope, decodeOpenAPIJSON(t, rec.Body.Bytes()), true); len(problems) != 0 {
		t.Fatalf("error body does not match ErrorEnvelope:\n%s", strings.Join(problems, "\n"))
	}
}

// The validator has to fail on the drift it exists to catch, or a green run
// proves nothing.
func TestOpenAPIValidatorRejectsDrift(t *testing.T) {
	doc := map[string]any{"components": map[string]any{"schemas": map[string]any{
		"Item": map[string]any{
			"type":     "object",
			"required": []any{"id", "at"},
			"properties": map[string]any{
				"id":    map[string]any{"type": "integer"},
				"at":    map[string]any{"type": "string", "format": "date-time"},
				"tags":  map[string]any{"type": []any{"array", "null"}, "items": map[string]any{"type": "string"}},
				"state": map[string]any{"type": "string", "enum": []any{"ok", "failed"}},
				"next":  map[string]any{"anyOf": []any{map[string]any{"$ref": "#/components/schemas/Item"}, map[string]any{"type": "null"}}},
				"extra": map[string]any{"type": "object", "additionalProperties": true},
			},
		},
	}}}
	ref := map[string]any{"$ref": "#/components/schemas/Item"}
	v := openAPIValidator{root: doc}
	good := `{"id":1,"at":"2026-12-12T08:00:00Z","tags":null,"state":"ok","next":{"id":2,"at":"2026-12-12T08:00:00.5+08:00"},"extra":{"anything":1}}`
	if problems := v.validate("$", ref, decodeOpenAPIJSON(t, []byte(good)), true); len(problems) != 0 {
		t.Fatalf("valid body rejected: %v", problems)
	}
	for name, body := range map[string]string{
		"unknown property":   `{"id":1,"at":"2026-12-12T08:00:00Z","surprise":true}`,
		"missing required":   `{"id":1}`,
		"wrong type":         `{"id":"1","at":"2026-12-12T08:00:00Z"}`,
		"fraction":           `{"id":1.5,"at":"2026-12-12T08:00:00Z"}`,
		"bad date-time":      `{"id":1,"at":"yesterday"}`,
		"null not allowed":   `{"id":1,"at":null}`,
		"enum":               `{"id":1,"at":"2026-12-12T08:00:00Z","state":"maybe"}`,
		"nested via ref":     `{"id":1,"at":"2026-12-12T08:00:00Z","next":{"id":2}}`,
		"array item":         `{"id":1,"at":"2026-12-12T08:00:00Z","tags":[1]}`,
		"unknown in non-ref": `{"id":1,"at":"2026-12-12T08:00:00Z","next":{"id":2,"at":"2026-12-12T08:00:00Z","x":0}}`,
	} {
		if problems := v.validate("$", ref, decodeOpenAPIJSON(t, []byte(body)), true); len(problems) == 0 {
			t.Errorf("%s: validator accepted %s", name, body)
		}
	}
	if problems := v.validate("$", map[string]any{"oneOf": []any{}}, nil, true); len(problems) == 0 {
		t.Error("validator accepted a keyword it does not check")
	}
}

func TestOperatorOpenAPIIsServedByTheHub(t *testing.T) {
	want, err := os.ReadFile(openAPIDocumentPath)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&hub{}).operatorRoutes(mux)
	rec := operatorRequest(t, mux, http.MethodGet, "/v1/operator/openapi.json", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" ||
		rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET openapi.json = %d %v", rec.Code, rec.Header())
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatal("the Hub serves a different OpenAPI document than docs/openapi/operator-v1.json")
	}
	rec = operatorRequest(t, mux, http.MethodGet, "/v1/operator/openapi.json?format=yaml", "", "")
	var refusal struct{ Code, Message string }
	if rec.Code != http.StatusBadRequest || json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Code == "" {
		t.Fatalf("query = %d %s", rec.Code, rec.Body.String())
	}
	policy := operatorRoutePolicies[operatorOpenAPIPattern]
	if policy.Permission != operatorauth.View || policy.Representation != operatorJSON || !policy.ServiceTokenEligible.eligible() {
		t.Fatalf("openapi.json policy = %+v, want a view read open to service tokens", policy)
	}
}

// openAPIViewRequest reads as a Tailscale operator holding only the view
// grant, the least a full-schema read needs.
func openAPIViewRequest(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "100.64.0.7:41234"
	req = operatorauth.WithPrincipal(req, operatorauth.Principal{
		SourceAddr: "100.64.0.7", NodeStableID: "node-stable-1", DeviceName: "operator",
		TailnetUserID: "42", TailnetUserLogin: "ted@example.com",
		AuthMethod: operatorauth.AuthMethodLocalAPI, AuthorizedCapability: testOperatorCapability(operatorauth.View),
		GrantedCapabilities: operatorauth.CapabilityNames{View: testOperatorCapability(operatorauth.View)},
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func readOperatorOpenAPIDocument(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(openAPIDocumentPath)
	if err != nil {
		t.Fatal(err)
	}
	doc, ok := decodeOpenAPIJSON(t, raw).(map[string]any)
	if !ok {
		t.Fatal("the OpenAPI document is not a JSON object")
	}
	return doc
}

func decodeOpenAPIJSON(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		t.Fatalf("decode JSON: %v; body=%s", err, raw)
	}
	return value
}

func openAPIDocumentOperation(t *testing.T, doc map[string]any, pattern string) map[string]any {
	t.Helper()
	method, path, _ := strings.Cut(pattern, " ")
	item, _ := doc["paths"].(map[string]any)[path].(map[string]any)
	op, ok := item[strings.ToLower(method)].(map[string]any)
	if !ok {
		t.Fatalf("the document has no operation for %s", pattern)
	}
	return op
}

func openAPIDocumentSuccessSchema(t *testing.T, op map[string]any, status string) map[string]any {
	t.Helper()
	response, _ := op["responses"].(map[string]any)[status].(map[string]any)
	media, _ := response["content"].(map[string]any)["application/json"].(map[string]any)
	schema, ok := media["schema"].(map[string]any)
	if !ok {
		t.Fatalf("operation %v has no application/json schema for %s", op["operationId"], status)
	}
	return schema
}

// openAPIValidator checks a decoded JSON value (decoded with UseNumber)
// against the JSON Schema subset the generator writes. A keyword it does not
// know is an error, so a richer document cannot pass unchecked.
type openAPIValidator struct {
	root map[string]any
}

var openAPIValidatorKeywords = map[string]bool{
	"$ref": true, "anyOf": true, "type": true, "enum": true, "format": true,
	"properties": true, "required": true, "additionalProperties": true, "items": true,
	"minimum": true, "maximum": true, "minLength": true, "maxLength": true, "pattern": true,
	"description": true, "title": true,
}

// validate returns one line per mismatch. With strict set, an object schema
// that lists properties and says nothing about additionalProperties rejects
// properties it does not list.
func (v openAPIValidator) validate(at string, schema map[string]any, value any, strict bool) []string {
	for keyword := range schema {
		if !openAPIValidatorKeywords[keyword] {
			return []string{fmt.Sprintf("%s: the validator does not check keyword %q", at, keyword)}
		}
	}
	if ref, ok := schema["$ref"].(string); ok {
		target, err := v.resolve(ref)
		if err != nil {
			return []string{fmt.Sprintf("%s: %v", at, err)}
		}
		return v.validate(at, target, value, strict)
	}
	if branches, ok := schema["anyOf"].([]any); ok {
		var first []string
		for _, branch := range branches {
			problems := v.validate(at, branch.(map[string]any), value, strict)
			if len(problems) == 0 {
				return nil
			}
			if first == nil {
				first = problems
			}
		}
		return append([]string{fmt.Sprintf("%s: matches no anyOf branch", at)}, first...)
	}
	if types, ok := schema["type"]; ok && !openAPITypeMatches(types, value) {
		return []string{fmt.Sprintf("%s: %s is not of type %v", at, openAPIJSONType(value), types)}
	}
	var problems []string
	if values, ok := schema["enum"].([]any); ok {
		found := false
		for _, allowed := range values {
			if fmt.Sprint(allowed) == fmt.Sprint(value) {
				found = true
				break
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("%s: %v is not one of %v", at, value, values))
		}
	}
	switch typed := value.(type) {
	case string:
		if schema["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339Nano, typed); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %q is not an RFC 3339 date-time", at, typed))
			}
		}
		if pattern, ok := schema["pattern"].(string); ok && !regexp.MustCompile(pattern).MatchString(typed) {
			problems = append(problems, fmt.Sprintf("%s: %q does not match %s", at, typed, pattern))
		}
		if limit, ok := schema["maxLength"].(json.Number); ok {
			if n, _ := limit.Int64(); int64(len([]rune(typed))) > n {
				problems = append(problems, fmt.Sprintf("%s: longer than %d", at, n))
			}
		}
		if limit, ok := schema["minLength"].(json.Number); ok {
			if n, _ := limit.Int64(); int64(len([]rune(typed))) < n {
				problems = append(problems, fmt.Sprintf("%s: shorter than %d", at, n))
			}
		}
	case json.Number:
		number, _ := typed.Float64()
		if limit, ok := schema["minimum"].(json.Number); ok {
			if n, _ := limit.Float64(); number < n {
				problems = append(problems, fmt.Sprintf("%s: %s is below %s", at, typed, limit))
			}
		}
		if limit, ok := schema["maximum"].(json.Number); ok {
			if n, _ := limit.Float64(); number > n {
				problems = append(problems, fmt.Sprintf("%s: %s is above %s", at, typed, limit))
			}
		}
	case []any:
		if items, ok := schema["items"].(map[string]any); ok {
			for i, item := range typed {
				problems = append(problems, v.validate(fmt.Sprintf("%s[%d]", at, i), items, item, strict)...)
			}
		}
	case map[string]any:
		properties, _ := schema["properties"].(map[string]any)
		if required, ok := schema["required"].([]any); ok {
			for _, name := range required {
				if _, present := typed[name.(string)]; !present {
					problems = append(problems, fmt.Sprintf("%s: required property %q is missing", at, name))
				}
			}
		}
		names := make([]string, 0, len(typed))
		for name := range typed {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			path := at + "." + name
			if property, ok := properties[name].(map[string]any); ok {
				problems = append(problems, v.validate(path, property, typed[name], strict)...)
				continue
			}
			switch extra := schema["additionalProperties"].(type) {
			case bool:
				if !extra {
					problems = append(problems, fmt.Sprintf("%s: property is not allowed", path))
				}
			case map[string]any:
				problems = append(problems, v.validate(path, extra, typed[name], strict)...)
			case nil:
				if strict && properties != nil {
					problems = append(problems, fmt.Sprintf("%s: property is not in the document", path))
				}
			}
		}
	}
	return problems
}

func (v openAPIValidator) resolve(ref string) (map[string]any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("reference %q is not local", ref)
	}
	var node any = v.root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		object, ok := node.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("reference %q does not resolve", ref)
		}
		node = object[strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")]
	}
	schema, ok := node.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("reference %q does not resolve to a schema", ref)
	}
	return schema, nil
}

func openAPITypeMatches(types, value any) bool {
	var names []string
	switch typed := types.(type) {
	case string:
		names = []string{typed}
	case []any:
		for _, name := range typed {
			names = append(names, fmt.Sprint(name))
		}
	}
	actual := openAPIJSONType(value)
	for _, name := range names {
		if name == actual || (name == "number" && actual == "integer") {
			return true
		}
	}
	return false
}

func openAPIJSONType(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	case json.Number:
		// Go writes integers, uint64 beyond int64 included, without a
		// fraction or an exponent.
		if strings.ContainsAny(typed.String(), ".eE") {
			return "number"
		}
		return "integer"
	}
	return fmt.Sprintf("%T", value)
}
