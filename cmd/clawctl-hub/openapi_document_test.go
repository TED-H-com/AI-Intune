package main

// docs/openapi/operator-v1.json is generated, not edited by hand. The table in
// openapi_operations_test.go names every operator operation together with its
// Go request and response types. This file turns those types into JSON Schema
// and assembles the document. After a route, a request type or a response type
// changes, run
//
//	CLAWCTL_UPDATE_OPENAPI=1 go test ./cmd/clawctl-hub -run TestOperatorOpenAPIDocumentIsGenerated
//
// and commit the rewritten file. openapi_parity_test.go then reads the file
// with encoding/json and checks it against the router.

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/localauth"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var openAPIDocumentPath = filepath.Join("..", "..", "docs", "openapi", "operator-v1.json")

func TestOperatorOpenAPIDocumentIsGenerated(t *testing.T) {
	want, err := renderOperatorOpenAPIDocument()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CLAWCTL_UPDATE_OPENAPI") == "1" {
		if err := os.WriteFile(openAPIDocumentPath, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(openAPIDocumentPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("docs/openapi/operator-v1.json does not match the route table and Go types; run " +
			"CLAWCTL_UPDATE_OPENAPI=1 go test ./cmd/clawctl-hub -run TestOperatorOpenAPIDocumentIsGenerated and commit the file")
	}
}

// openAPISuccess names how an operation reports success.
type openAPISuccess int

const (
	successRead openAPISuccess = iota
	successPreview
	successApply200
	successApply201
	successApply202
	successApply202Always
	successPlain
)

func (s openAPISuccess) apply() bool {
	return s == successApply200 || s == successApply201 || s == successApply202 || s == successApply202Always
}

// openAPIOperation is one row of the operation table.
type openAPIOperation struct {
	Pattern     string
	Summary     string
	Description string
	Tag         string
	Query       []openAPIParam
	// Body is the zero value of the Go type the handler decodes. BodySchema
	// replaces it where no Go type describes the request body.
	Body            any
	BodySchema      map[string]any
	BodyDescription string
	// Response is the zero value of the Go type the handler encodes.
	// ResponseSchema replaces it where no Go type describes the body.
	Response       any
	ResponseSchema map[string]any
	// Full selects a complete schema built from the Go type. Without it the
	// schema lists the stable top-level fields and allows more.
	Full    bool
	Success openAPISuccess
	// IdempotencyOptional marks an apply whose Idempotency-Key is required
	// only on the applying variant of the request.
	IdempotencyOptional bool
	ETag                bool
	Location            bool
	// WebErrors marks console-backed JSON routes whose handler errors are
	// plain text. Boundary refusals on those routes still use the envelope.
	WebErrors bool
}

type openAPIParam struct {
	Name        string
	Description string
	Schema      map[string]any
	Repeat      bool
	Required    bool
}

func queryString(name, description string, maxLength int) openAPIParam {
	schema := map[string]any{"type": "string", "minLength": 1}
	if maxLength > 0 {
		schema["maxLength"] = maxLength
	}
	return openAPIParam{Name: name, Description: description, Schema: schema}
}

func queryInt(name, description string, minimum, maximum int) openAPIParam {
	schema := map[string]any{"type": "integer", "minimum": minimum}
	if maximum > 0 {
		schema["maximum"] = maximum
	}
	return openAPIParam{Name: name, Description: description, Schema: schema}
}

func queryEnum[T ~string](name, description string, values ...T) openAPIParam {
	enum := make([]any, 0, len(values))
	for _, v := range values {
		enum = append(enum, string(v))
	}
	return openAPIParam{Name: name, Description: description, Schema: map[string]any{"type": "string", "enum": enum}}
}

func repeated(p openAPIParam) openAPIParam {
	p.Repeat = true
	return p
}

func queryCursor() openAPIParam {
	return queryString("cursor", "Opaque cursor from next_cursor of the previous page.", 2048)
}

func queryLimit(maximum int) openAPIParam {
	return queryInt("limit", "Largest number of items to return.", 1, maximum)
}

func queryMachineID() openAPIParam {
	return queryString("machine_id", "Only include items for this machine ID.", 256)
}

func renderOperatorOpenAPIDocument() ([]byte, error) {
	doc, err := buildOperatorOpenAPIDocument(operatorOpenAPIOperations())
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

var openAPIPathParamPattern = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

func buildOperatorOpenAPIDocument(ops []openAPIOperation) (map[string]any, error) {
	schemas := newOpenAPISchemas()
	paths := map[string]any{}
	tags := map[string]bool{}
	ids := map[string]string{}
	var problems []string
	// Complete schemas go first, so a summarized response whose Go type also
	// has a complete component refers to that component.
	ordered := make([]openAPIOperation, 0, len(ops))
	for _, full := range []bool{true, false} {
		for _, op := range ops {
			if op.Full == full {
				ordered = append(ordered, op)
			}
		}
	}
	for _, op := range ordered {
		method, path, ok := strings.Cut(op.Pattern, " ")
		if !ok {
			problems = append(problems, op.Pattern+": pattern needs a method and a path")
			continue
		}
		policy, ok := operatorRoutePolicies[op.Pattern]
		if !ok {
			problems = append(problems, op.Pattern+": no entry in operatorRoutePolicies")
			continue
		}
		operation, err := buildOpenAPIOperation(schemas, op, policy)
		if err != nil {
			problems = append(problems, op.Pattern+": "+err.Error())
			continue
		}
		id := operation["operationId"].(string)
		if previous, dup := ids[id]; dup {
			problems = append(problems, fmt.Sprintf("%s: operationId %s already used by %s; reword the summary", op.Pattern, id, previous))
		}
		ids[id] = op.Pattern
		tags[operation["tags"].([]string)[0]] = true
		item, _ := paths[path].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[path] = item
		}
		key := strings.ToLower(method)
		if _, dup := item[key]; dup {
			problems = append(problems, op.Pattern+": listed twice")
		}
		item[key] = operation
	}
	problems = append(problems, schemas.problems...)
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("operator OpenAPI document:\n  %s", strings.Join(problems, "\n  "))
	}
	tagList := make([]string, 0, len(tags))
	for tag := range tags {
		tagList = append(tagList, tag)
	}
	sort.Strings(tagList)
	tagObjects := make([]any, 0, len(tagList))
	for _, tag := range tagList {
		tagObjects = append(tagObjects, map[string]any{"name": tag})
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "clawctl Hub operator API",
			"version":     "v1",
			"description": openAPIInfoDescription,
			"license":     map[string]any{"name": "MIT", "identifier": "MIT"},
		},
		"servers": []any{map[string]any{
			"url":         "/",
			"description": "The Hub that serves this document. Send requests to the address operators already use for the console.",
		}},
		"tags":       tagObjects,
		"paths":      paths,
		"components": openAPIComponents(schemas.components),
	}, nil
}

const openAPIInfoDescription = `Every JSON route under /v1/operator/ on a clawctl Hub, plus the Prometheus scrape at GET /metrics. The router test in cmd/clawctl-hub fails when this document and the registered routes differ.

## Authentication

A Hub runs in one of three authentication modes.

- **tailscale**: the Hub asks the local Tailscale daemon who owns the connecting tailnet address and reads the clawctl capability grants of that identity. The request carries no credential header, so an operation lists no security scheme for this mode.
- **local**: after signing in at /account/signin the browser holds the session cookie described by the localSession scheme. Some writes also need a recent authenticator check.
- **both**: either of the above.

A service token (the serviceToken scheme) is how scripts reach a public Hub. A token has a scope of view, operate or operator-admin, an allowlist of routes and an expiry of at most 90 days. An operation accepts a service token only when its security lists serviceToken; x-clawctl-service-token names the rule that applies.

x-clawctl-permission names the capability the route needs: view, operate or admin.

## Writes

A change is a pair of requests. The preview request changes nothing and returns a preview_digest. The apply request sends that digest and an Idempotency-Key header.

- Without a preview the apply returns 428 PREVIEW_REQUIRED. With a stale preview it returns 412.
- The same Idempotency-Key with a different body returns 409 IDEMPOTENCY_CONFLICT.
- A replay returns the recorded result with Idempotency-Replayed: true. A replayed rejection keeps its original error.
- Request bodies are JSON objects of at most 64 KiB sent with Content-Type: application/json. Unknown fields and repeated fields are rejected with 400 BAD_REQUEST. Only the daily budget and rate thresholds in usage alert settings accept null.
- Browser writes must come from the Hub's own origin; other origins get 403 CROSS_ORIGIN_REQUEST.

## Errors

JSON routes report failures with the ErrorEnvelope schema: a stable code and an English message. The boundary in front of every route can return 421 OPERATOR_AUTHORITY_REQUIRED, 401 OPERATOR_IDENTITY_REQUIRED, 403 HUMAN_PRINCIPAL_REQUIRED, 403 OPERATOR_CAPABILITY_REQUIRED, 403 MFA_STEP_UP_REQUIRED, 403 CROSS_ORIGIN_REQUEST, 503 AUTH_SOURCE_UNAVAILABLE and 503 AUTH_CONFIGURATION_INVALID. Service tokens can also get 401 UNAUTHENTICATED, 403 ROUTE_NOT_ALLOWLISTED, 403 SERVICE_TOKEN_SCOPE_REQUIRED, 403 SERVICE_TOKEN_ACTION_FORBIDDEN and 429 RATE_LIMITED.

## Schemas

x-clawctl-response-schema is full when the success schema lists every field the Hub writes, and top-level when it lists the stable top-level fields only. A top-level schema sets additionalProperties to true and summarizes nested values. New fields can appear in any response, so clients should ignore fields they do not know.`

func buildOpenAPIOperation(schemas *openAPISchemas, op openAPIOperation, policy operatorRoutePolicy) (map[string]any, error) {
	method, path, _ := strings.Cut(op.Pattern, " ")
	if op.Summary == "" {
		return nil, fmt.Errorf("summary is empty")
	}
	tag := op.Tag
	if tag == "" {
		rest := strings.TrimPrefix(path, "/v1/operator/")
		tag, _, _ = strings.Cut(rest, "/")
	}
	operation := map[string]any{
		"operationId":               openAPIOperationID(op.Summary),
		"summary":                   op.Summary,
		"tags":                      []string{tag},
		"x-clawctl-permission":      policy.Permission.String(),
		"x-clawctl-service-token":   openAPIServiceTokenRule(policy.ServiceTokenEligible),
		"x-clawctl-response-schema": "top-level",
		"security":                  openAPISecurity(policy.ServiceTokenEligible),
	}
	if op.Description != "" {
		operation["description"] = op.Description
	}
	var params []any
	for _, match := range openAPIPathParamPattern.FindAllStringSubmatch(path, -1) {
		params = append(params, openAPIPathParameter(match[1]))
	}
	for _, q := range op.Query {
		schema := q.Schema
		if q.Repeat {
			schema = map[string]any{"type": "array", "items": q.Schema, "minItems": 1}
		}
		param := map[string]any{"name": q.Name, "in": "query", "description": q.Description, "schema": schema}
		if q.Required {
			param["required"] = true
		}
		if q.Repeat {
			param["style"] = "form"
			param["explode"] = true
		}
		params = append(params, param)
	}
	if op.Success.apply() {
		if op.IdempotencyOptional {
			params = append(params, map[string]any{"$ref": "#/components/parameters/IdempotencyKeyWhenApplying"})
		} else {
			params = append(params, map[string]any{"$ref": "#/components/parameters/IdempotencyKey"})
		}
	}
	if len(params) > 0 {
		operation["parameters"] = params
	}
	if op.Body != nil || op.BodySchema != nil {
		body := op.BodySchema
		if body == nil {
			body = schemas.request(reflect.TypeOf(op.Body))
			switch op.Body.(type) {
			case store.UsageAlertValues, store.UsageAlertSettingsRequest:
				op.BodyDescription = "Send all six settings. Set daily_budget_tokens or rate_15m_tokens to null to turn that light off."
				required := []string{"day_zone", "daily_budget_tokens", "rate_15m_tokens", "stall_runs", "stall_failures", "stall_hours"}
				if op.Success.apply() {
					required = append(required, "expected_revision", "preview_digest", "reason", "confirm")
				}
				body["required"] = required
				props := body["properties"].(map[string]any)
				for _, name := range []string{"daily_budget_tokens", "rate_15m_tokens"} {
					props[name] = map[string]any{"type": []string{"integer", "null"}, "minimum": 1, "maximum": store.UsageAlertTokenMax}
				}
			case store.AIRoleRequest:
				draft := schemas.request(reflect.TypeFor[aipolicy.Role]())
				fields := draft["properties"].(map[string]any)
				fields["revision"].(map[string]any)["const"] = 0
				fields["schema"].(map[string]any)["const"] = aipolicy.RoleSchema
				draft["required"] = []string{"schema", "role"}
				body["properties"].(map[string]any)["draft"] = draft
				body["required"] = []string{"draft"}
				if op.Success.apply() {
					body["required"] = []string{"draft", "expected_revision", "preview_digest"}
				}
			case store.AIAssignmentRequest:
				fields := body["properties"].(map[string]any)
				fields["scope_type"].(map[string]any)["enum"] = []string{"machine", "channel"}
				fields["mode"].(map[string]any)["enum"] = []string{"role", "none", "inherit"}
				required := []string{"scope_type", "scope_id", "mode"}
				if op.Success.apply() {
					required = append(required, "expected_assignment_revision", "preview_digest")
				}
				body["required"] = required
			}
		}
		description := op.BodyDescription
		if description == "" {
			description = "JSON object of at most 64 KiB. Unknown fields, repeated fields and top-level null values are rejected."
		}
		operation["requestBody"] = map[string]any{
			"required":    true,
			"description": description,
			"content":     map[string]any{"application/json": map[string]any{"schema": body}},
		}
	} else if method != "GET" && method != "DELETE" {
		return nil, fmt.Errorf("%s needs a request body type", method)
	}
	var schema map[string]any
	switch {
	case op.Success == successPlain:
	case op.ResponseSchema != nil:
		schema = op.ResponseSchema
		if op.Full {
			operation["x-clawctl-response-schema"] = "full"
		}
	case op.Response == nil:
		return nil, fmt.Errorf("response type is missing")
	case op.Full:
		schema = schemas.full(reflect.TypeOf(op.Response))
		operation["x-clawctl-response-schema"] = "full"
	default:
		var complete bool
		schema, complete = schemas.topLevel(reflect.TypeOf(op.Response))
		if complete {
			operation["x-clawctl-response-schema"] = "full"
		}
	}
	responses := openAPIResponses(op, schema)
	if _, ok := op.Response.(store.FindingReceipt); ok {
		states := schemas.full(reflect.TypeFor[operator.FindingStateError]())
		badRequest := map[string]any{"anyOf": []any{states, map[string]any{"$ref": "#/components/schemas/ErrorEnvelope"}}}
		responses["400"] = map[string]any{
			"description": "FINDING_NOT_OPEN and FINDING_NOT_QUIET include each selected item's current state in request order. Other request errors include code and message.",
			"content":     map[string]any{"application/json": map[string]any{"schema": badRequest}},
		}
		if op.Success.apply() {
			responses["412"] = map[string]any{
				"description": "PRECONDITION_FAILED. Nothing changed. Review the selected items in request order, list findings and preview again.",
				"content":     map[string]any{"application/json": map[string]any{"schema": states}},
			}
		}
	}
	operation["responses"] = responses
	return operation, nil
}

func openAPIResponses(op openAPIOperation, schema map[string]any) map[string]any {
	content := map[string]any{"application/json": map[string]any{"schema": schema}}
	replayed := map[string]any{"Idempotency-Replayed": map[string]any{"$ref": "#/components/headers/IdempotencyReplayed"}}
	response := func(description string, headers map[string]any) map[string]any {
		out := map[string]any{"description": description, "content": content}
		if op.ETag {
			if headers == nil {
				headers = map[string]any{}
			}
			headers["ETag"] = map[string]any{"$ref": "#/components/headers/ETag"}
		}
		if len(headers) > 0 {
			out["headers"] = headers
		}
		return out
	}
	responses := map[string]any{}
	switch op.Success {
	case successPlain:
		responses["200"] = map[string]any{
			"description": "Prometheus text exposition format.",
			"content":     map[string]any{"text/plain": map[string]any{"schema": map[string]any{"type": "string"}}},
		}
	case successRead:
		responses["200"] = response("The requested data.", nil)
	case successPreview:
		responses["200"] = response("The preview. Nothing changed.", nil)
	case successApply200:
		responses["200"] = response("Applied, or replayed when Idempotency-Replayed is true.", copyOpenAPIMap(replayed))
	case successApply201:
		created := response("Applied.", nil)
		if op.Location {
			headers, _ := created["headers"].(map[string]any)
			if headers == nil {
				headers = map[string]any{}
			}
			headers["Location"] = map[string]any{"$ref": "#/components/headers/Location"}
			created["headers"] = headers
		}
		responses["201"] = created
		responses["200"] = response("Replayed when Idempotency-Replayed is true; otherwise nothing needed to change.", copyOpenAPIMap(replayed))
	case successApply202:
		responses["202"] = response("Accepted. The work continues in the background.", nil)
		responses["200"] = response("Replayed; Idempotency-Replayed is true.", copyOpenAPIMap(replayed))
	case successApply202Always:
		responses["202"] = response("Accepted. A replay returns the same status with Idempotency-Replayed: true.", copyOpenAPIMap(replayed))
	}
	switch {
	case op.Success == successPlain:
		responses["default"] = map[string]any{"$ref": "#/components/responses/PlainError"}
	case op.WebErrors:
		responses["default"] = map[string]any{"$ref": "#/components/responses/ErrorOrText"}
	default:
		responses["default"] = map[string]any{"$ref": "#/components/responses/Error"}
	}
	return responses
}

func copyOpenAPIMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func openAPISecurity(e serviceTokenEligibility) []any {
	switch {
	case e == serviceEligibleSelf:
		return []any{map[string]any{"serviceToken": []any{}}}
	case e.eligible():
		return []any{map[string]any{"localSession": []any{}}, map[string]any{"serviceToken": []any{}}}
	default:
		return []any{map[string]any{"localSession": []any{}}}
	}
}

func openAPIServiceTokenRule(e serviceTokenEligibility) string {
	switch e {
	case serviceEligible:
		return "allowed"
	case serviceEligibleReadScriptsOnly:
		return "read-only-catalog-scripts"
	case serviceEligibleSelf:
		return "own-token-only"
	case serviceEligibleScriptEvidenceOnly:
		return "script-evidence-only"
	case serviceEligibleOperatorAdmin:
		return "operator-admin-scope"
	default:
		return "not-allowed"
	}
}

var openAPIPathParamDescriptions = map[string]map[string]any{
	"role":       {"description": "AI role name.", "schema": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9-]{0,31}$"}},
	"id":         {"description": "Identifier of the resource named by the path.", "schema": map[string]any{"type": "string", "minLength": 1}},
	"machine_id": {"description": "Machine ID.", "schema": map[string]any{"type": "string", "minLength": 1}},
	"sha256":     {"description": "Artifact SHA-256 digest as 64 lowercase hexadecimal characters.", "schema": map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$"}},
	"scope":      {"description": "Ownership scope on the machine.", "schema": map[string]any{"type": "string", "minLength": 1}},
	"operation":  {"description": "Schedule operation.", "schema": map[string]any{"type": "string", "enum": []any{"upsert", "set-enabled"}}},
	"phase":      {"description": "preview changes nothing; apply needs the preview digest and an Idempotency-Key.", "schema": map[string]any{"type": "string", "enum": []any{"preview", "apply"}}},
	"ring":       {"description": "Update ring.", "schema": map[string]any{"type": "string", "enum": []any{"canary", "stable"}}},
}

func openAPIPathParameter(name string) map[string]any {
	param := map[string]any{"name": name, "in": "path", "required": true}
	if known, ok := openAPIPathParamDescriptions[name]; ok {
		for k, v := range known {
			param[k] = v
		}
	} else {
		param["schema"] = map[string]any{"type": "string"}
	}
	return param
}

func openAPIOperationID(summary string) string {
	var b strings.Builder
	for _, word := range strings.FieldsFunc(summary, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		word = strings.ToLower(word)
		if word == "a" || word == "an" || word == "the" {
			continue
		}
		if b.Len() > 0 {
			word = strings.ToUpper(word[:1]) + word[1:]
		}
		b.WriteString(word)
	}
	return b.String()
}

func openAPIComponents(schemas map[string]any) map[string]any {
	schemas["ErrorEnvelope"] = map[string]any{
		"type":        "object",
		"description": "The fields shared by operator API errors. Finding decision errors can also include current item states.",
		"required":    []any{"code", "message"},
		"properties": map[string]any{
			"code":    map[string]any{"type": "string", "description": "Stable machine-readable code, such as PREVIEW_REQUIRED or OPERATOR_CAPABILITY_REQUIRED."},
			"message": map[string]any{"type": "string", "description": "English text for the person reading the log. Match on code, not on message."},
		},
	}
	envelope := map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/ErrorEnvelope"}}
	return map[string]any{
		"schemas": schemas,
		"responses": map[string]any{
			"Error": map[string]any{
				"description": "The request failed. The body is the shared error envelope.",
				"headers":     map[string]any{"Retry-After": map[string]any{"$ref": "#/components/headers/RetryAfter"}},
				"content":     map[string]any{"application/json": envelope},
			},
			"ErrorOrText": map[string]any{
				"description": "The request failed. Boundary refusals use the shared error envelope; failures inside this console-backed route are short plain text.",
				"content": map[string]any{
					"application/json": envelope,
					"text/plain":       map[string]any{"schema": map[string]any{"type": "string"}},
				},
			},
			"PlainError": map[string]any{
				"description": "The request failed. The body is one line of plain text: the error code, a colon and a message.",
				"content":     map[string]any{"text/plain": map[string]any{"schema": map[string]any{"type": "string"}}},
			},
		},
		"parameters": map[string]any{
			"IdempotencyKey": map[string]any{
				"name": "Idempotency-Key", "in": "header", "required": true,
				"description": "Caller-chosen key of at most 200 bytes. Repeating it with the same body replays the recorded result.",
				"schema":      map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
			},
			"IdempotencyKeyWhenApplying": map[string]any{
				"name": "Idempotency-Key", "in": "header", "required": false,
				"description": "Required when the request applies the change; a request that only previews ignores it. At most 200 bytes.",
				"schema":      map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
			},
		},
		"headers": map[string]any{
			"IdempotencyReplayed": map[string]any{
				"description": "true when the response repeats the result recorded for this Idempotency-Key.",
				"schema":      map[string]any{"type": "string", "enum": []any{"true"}},
			},
			"ETag": map[string]any{
				"description": "Revision of the returned resource.",
				"schema":      map[string]any{"type": "string"},
			},
			"Location": map[string]any{
				"description": "Path of the created job.",
				"schema":      map[string]any{"type": "string"},
			},
			"RetryAfter": map[string]any{
				"description": "Seconds to wait before retrying, sent with HUB_BUSY and rate limits.",
				"schema":      map[string]any{"type": "string"},
			},
		},
		"securitySchemes": map[string]any{
			"serviceToken": map[string]any{
				"type":         "http",
				"scheme":       "bearer",
				"bearerFormat": "cst_",
				"description":  "A scoped service token created by an admin under Account, sent as Authorization: Bearer cst_.... It works only on routes in its allowlist whose x-clawctl-service-token allows tokens.",
			},
			"localSession": map[string]any{
				"type": "apiKey",
				"in":   "cookie",
				"name": localauth.CookieName(false),
				"description": "Session cookie of a local-account sign-in. Over HTTPS the cookie is named " +
					localauth.CookieName(true) + ". In tailscale mode the tailnet identity of the connection authorizes the request instead, with no credential in the request.",
			},
		},
	}
}

// openAPISchemas turns Go types into JSON Schema 2020-12 the way
// encoding/json writes them.
type openAPISchemas struct {
	components map[string]any
	names      map[reflect.Type]string
	owners     map[string]reflect.Type
	complete   map[string]bool
	problems   []string
}

func newOpenAPISchemas() *openAPISchemas {
	return &openAPISchemas{components: map[string]any{}, names: map[reflect.Type]string{}, owners: map[string]reflect.Type{}, complete: map[string]bool{}}
}

var (
	openAPIJSONMarshaler = reflect.TypeFor[json.Marshaler]()
	openAPITextMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
	openAPITime          = reflect.TypeFor[time.Time]()
	openAPIRawMessage    = reflect.TypeFor[json.RawMessage]()
)

type openAPIField struct {
	name     string
	typ      reflect.Type
	optional bool
	asString bool
	depth    int
	tagged   bool
}

// openAPIFields lists the JSON object members of struct t, following the
// encoding/json rules for tags, embedding and name conflicts.
func openAPIFields(t reflect.Type) []openAPIField {
	var all []openAPIField
	var walk func(t reflect.Type, depth int, viaPointer bool, seen map[reflect.Type]bool)
	walk = func(t reflect.Type, depth int, viaPointer bool, seen map[reflect.Type]bool) {
		if seen[t] {
			return
		}
		seen[t] = true
		defer delete(seen, t)
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if f.Anonymous {
				ft := f.Type
				pointer := ft.Kind() == reflect.Pointer
				if pointer {
					ft = ft.Elem()
				}
				if !f.IsExported() && ft.Kind() != reflect.Struct {
					continue
				}
				if name == "" && ft.Kind() == reflect.Struct {
					walk(ft, depth+1, viaPointer || pointer, seen)
					continue
				}
			} else if !f.IsExported() {
				continue
			}
			tagged := name != ""
			if name == "" {
				name = f.Name
			}
			options := map[string]bool{}
			for _, o := range strings.Split(opts, ",") {
				options[o] = true
			}
			optional := viaPointer || options["omitzero"]
			if options["omitempty"] {
				switch f.Type.Kind() {
				case reflect.Struct:
				case reflect.Array:
					optional = optional || f.Type.Len() == 0
				default:
					optional = true
				}
			}
			asString := false
			if options["string"] {
				k := f.Type.Kind()
				if k == reflect.Pointer {
					k = f.Type.Elem().Kind()
				}
				switch k {
				case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
					reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64, reflect.String:
					asString = true
				}
			}
			all = append(all, openAPIField{name: name, typ: f.Type, optional: optional, asString: asString, depth: depth, tagged: tagged})
		}
	}
	walk(t, 0, false, map[reflect.Type]bool{})
	byName := map[string][]openAPIField{}
	var order []string
	for _, f := range all {
		if _, ok := byName[f.name]; !ok {
			order = append(order, f.name)
		}
		byName[f.name] = append(byName[f.name], f)
	}
	var out []openAPIField
	for _, name := range order {
		candidates := byName[name]
		minDepth := candidates[0].depth
		for _, c := range candidates {
			if c.depth < minDepth {
				minDepth = c.depth
			}
		}
		var shallow []openAPIField
		for _, c := range candidates {
			if c.depth == minDepth {
				shallow = append(shallow, c)
			}
		}
		if len(shallow) == 1 {
			out = append(out, shallow[0])
			continue
		}
		var tagged []openAPIField
		for _, c := range shallow {
			if c.tagged {
				tagged = append(tagged, c)
			}
		}
		if len(tagged) == 1 {
			out = append(out, tagged[0])
		}
	}
	return out
}

type openAPISchemaMode int

const (
	schemaFull openAPISchemaMode = iota
	schemaLoose
	schemaRequest
)

func (s *openAPISchemas) full(t reflect.Type) map[string]any {
	return s.schema(t, schemaFull)
}

func (s *openAPISchemas) request(t reflect.Type) map[string]any {
	schema := s.schema(t, schemaRequest)
	// The decoder refuses null for top-level members.
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, prop := range props {
			props[name] = withoutOpenAPINull(prop.(map[string]any))
		}
	}
	return schema
}

// topLevel lists the members of a response object with their outer types and
// summarizes everything below them. It reports whether the schema it returns
// is complete, which happens when the type already has a complete component.
func (s *openAPISchemas) topLevel(t reflect.Type) (map[string]any, bool) {
	const description = "Stable top-level fields. Nested values are summarized and can hold more fields than listed."
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if s.custom(t) != nil || t.Kind() != reflect.Struct {
		schema := s.schema(t, schemaLoose)
		schema["description"] = description
		return schema, false
	}
	named := t.Name() != "" && !strings.ContainsAny(t.Name(), "[]")
	if name, ok := s.names[t]; ok && named {
		return map[string]any{"$ref": "#/components/schemas/" + name}, s.complete[name]
	}
	props := map[string]any{}
	var required []any
	for _, f := range openAPIFields(t) {
		props[f.name] = s.fieldSchema(f, schemaLoose)
		if !f.optional {
			required = append(required, f.name)
		}
	}
	schema := map[string]any{"type": "object", "description": description, "properties": props, "additionalProperties": true}
	if len(required) > 0 {
		schema["required"] = required
	}
	if !named {
		return schema, false
	}
	name := s.componentName(t)
	s.components[name] = schema
	return map[string]any{"$ref": "#/components/schemas/" + name}, false
}

func (s *openAPISchemas) fieldSchema(f openAPIField, mode openAPISchemaMode) map[string]any {
	if f.asString {
		if f.typ.Kind() == reflect.Pointer {
			return map[string]any{"type": []any{"string", "null"}}
		}
		return map[string]any{"type": "string"}
	}
	if mode == schemaLoose {
		return s.loose(f.typ)
	}
	return s.schema(f.typ, mode)
}

// custom returns the schema of a type that encodes itself, or nil.
func (s *openAPISchemas) custom(t reflect.Type) map[string]any {
	if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
		return nil
	}
	switch {
	case t == openAPITime:
		return map[string]any{"type": "string", "format": "date-time"}
	case t == openAPIRawMessage:
		return map[string]any{}
	case t.Implements(openAPIJSONMarshaler) || reflect.PointerTo(t).Implements(openAPIJSONMarshaler):
		if _, ok := openAPIStructWire[t]; ok {
			return nil
		}
		s.problem(fmt.Sprintf("%s writes its own JSON; describe it in openAPIStructWire", t))
		return map[string]any{}
	case t.Implements(openAPITextMarshaler) || reflect.PointerTo(t).Implements(openAPITextMarshaler):
		return map[string]any{"type": "string"}
	}
	return nil
}

// openAPIStructWire lists types whose MarshalJSON writes the struct's own
// fields, each with the change its MarshalJSON makes to the default schema.
var openAPIStructWire = map[reflect.Type]func(schema map[string]any){
	// MarshalJSON always writes ownership_states as an object.
	reflect.TypeFor[store.DiskSupervision](): func(schema map[string]any) {
		props := schema["properties"].(map[string]any)
		props["ownership_states"] = withoutOpenAPINull(props["ownership_states"].(map[string]any))
	},
}

func (s *openAPISchemas) problem(message string) {
	for _, p := range s.problems {
		if p == message {
			return
		}
	}
	s.problems = append(s.problems, message)
}

func (s *openAPISchemas) loose(t reflect.Type) map[string]any {
	if schema := s.custom(t); schema != nil {
		return schema
	}
	switch t.Kind() {
	case reflect.Pointer:
		return nullableOpenAPI(s.loose(t.Elem()))
	case reflect.Struct:
		return map[string]any{"type": "object"}
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": []any{"string", "null"}, "contentEncoding": "base64"}
		}
		return map[string]any{"type": []any{"array", "null"}, "items": s.looseItem(t.Elem())}
	case reflect.Array:
		return map[string]any{"type": "array", "items": s.looseItem(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": []any{"object", "null"}}
	}
	return s.schema(t, schemaLoose)
}

func (s *openAPISchemas) looseItem(t reflect.Type) map[string]any {
	if schema := s.custom(t); schema != nil {
		return schema
	}
	switch t.Kind() {
	case reflect.Struct:
		return map[string]any{"type": "object"}
	case reflect.Pointer:
		return nullableOpenAPI(s.looseItem(t.Elem()))
	case reflect.Slice, reflect.Array, reflect.Map:
		return s.loose(t)
	}
	return s.schema(t, schemaLoose)
}

func (s *openAPISchemas) schema(t reflect.Type, mode openAPISchemaMode) map[string]any {
	if schema := s.custom(t); schema != nil {
		return schema
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Interface:
		return map[string]any{}
	case reflect.Pointer:
		return nullableOpenAPI(s.schema(t.Elem(), mode))
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": []any{"string", "null"}, "contentEncoding": "base64"}
		}
		return map[string]any{"type": []any{"array", "null"}, "items": s.schema(t.Elem(), mode)}
	case reflect.Array:
		return map[string]any{"type": "array", "items": s.schema(t.Elem(), mode), "minItems": t.Len(), "maxItems": t.Len()}
	case reflect.Map:
		return map[string]any{"type": []any{"object", "null"}, "additionalProperties": s.schema(t.Elem(), mode)}
	case reflect.Struct:
		if mode == schemaFull && t.Name() != "" {
			return map[string]any{"$ref": "#/components/schemas/" + s.component(t)}
		}
		return s.object(t, mode)
	}
	s.problem(fmt.Sprintf("%s has kind %s, which JSON cannot encode", t, t.Kind()))
	return map[string]any{}
}

func (s *openAPISchemas) object(t reflect.Type, mode openAPISchemaMode) map[string]any {
	props := map[string]any{}
	var required []any
	for _, f := range openAPIFields(t) {
		props[f.name] = s.fieldSchema(f, mode)
		if t == reflect.TypeFor[operator.ErrorLimitRow]() && (f.name == "records" || f.name == "occurrences") {
			props[f.name].(map[string]any)["description"] = "Refused " + f.name + " in the UTC hours that overlap the window."
		}
		if mode == schemaFull && !f.optional {
			required = append(required, f.name)
		}
	}
	schema := map[string]any{"type": "object", "properties": props}
	switch t {
	case reflect.TypeFor[store.UsageStallLight]():
		props["jobs"] = withoutOpenAPINull(props["jobs"].(map[string]any))
	case reflect.TypeFor[store.FindingTarget]():
		schema["description"] = "In a preview, current_decision and active_until show the active decision and deadline now. In an applied receipt they show the state after the request. Reopening omits both fields. Only an applied receipt includes replaced_decision, and only if the request ended an active decision."
	case reflect.TypeFor[operator.FindingStateError]():
		props["items"] = withoutOpenAPINull(props["items"].(map[string]any))
	case reflect.TypeFor[operator.FindingState]():
		props["current_state"].(map[string]any)["enum"] = []string{"needs-action", "acknowledged", "deferred", "cleared", "retired", "unavailable"}
		until := withoutOpenAPINull(props["until"].(map[string]any))
		until["description"] = "Present only for acknowledged and deferred items."
		props["until"] = until
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	if mode == schemaRequest {
		schema["additionalProperties"] = false
	}
	if fix, ok := openAPIStructWire[t]; ok && mode != schemaLoose {
		fix(schema)
	}
	return schema
}

func (s *openAPISchemas) component(t reflect.Type) string {
	if name, ok := s.names[t]; ok {
		return name
	}
	name := s.componentName(t)
	s.complete[name] = true
	s.components[name] = map[string]any{}
	s.components[name] = s.object(t, schemaFull)
	return name
}

// componentName reserves the component name of named type t: its Go name,
// or its package and Go name when another package already uses the name.
func (s *openAPISchemas) componentName(t reflect.Type) string {
	name := t.Name()
	if strings.ContainsAny(name, "[]") {
		s.problem(fmt.Sprintf("%s is generic; give it a component name in openAPISchemas.componentName", t))
		name = regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(name, "_")
	}
	if owner, taken := s.owners[name]; taken && owner != t {
		pkg := filepath.Base(t.PkgPath())
		name = strings.ToUpper(pkg[:1]) + pkg[1:] + name
		if owner, taken := s.owners[name]; taken && owner != t {
			s.problem(fmt.Sprintf("%s and %s share the component name %s", t, owner, name))
		}
	}
	s.names[t] = name
	s.owners[name] = t
	return name
}

func nullableOpenAPI(schema map[string]any) map[string]any {
	if len(schema) == 0 {
		return schema
	}
	if _, ok := schema["$ref"]; ok {
		return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
	}
	switch typ := schema["type"].(type) {
	case string:
		out := copyOpenAPIMap(schema)
		out["type"] = []any{typ, "null"}
		return out
	case []any:
		return schema
	}
	return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
}

func withoutOpenAPINull(schema map[string]any) map[string]any {
	if alternatives, ok := schema["anyOf"].([]any); ok && len(alternatives) == 2 {
		if second, ok := alternatives[1].(map[string]any); ok && second["type"] == "null" {
			return alternatives[0].(map[string]any)
		}
	}
	if types, ok := schema["type"].([]any); ok && len(types) == 2 && types[1] == "null" {
		out := copyOpenAPIMap(schema)
		out["type"] = types[0]
		return out
	}
	return schema
}
