package main

// TestOperatorOpenAPIDocumentMatchesRouter reads docs/openapi/operator-v1.json
// as plain JSON, independent of the generator, and holds it to the router: an
// operator route without an operation fails, an operation without a route
// fails, and every operation must name its error body and its security.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"
)

type openAPIParityOperation struct {
	OperationID string `json:"operationId"`
	Parameters  []struct {
		Ref  string `json:"$ref"`
		Name string `json:"name"`
		In   string `json:"in"`
	} `json:"parameters"`
	RequestBody json.RawMessage            `json:"requestBody"`
	Responses   map[string]json.RawMessage `json:"responses"`
	Security    []map[string][]string      `json:"security"`
	Permission  string                     `json:"x-clawctl-permission"`
}

type openAPIParityMedia struct {
	Schema struct {
		Ref string `json:"$ref"`
	} `json:"schema"`
}

type openAPIParityResponse struct {
	Ref     string                        `json:"$ref"`
	Content map[string]openAPIParityMedia `json:"content"`
}

type openAPIParityDocument struct {
	OpenAPI    string                                       `json:"openapi"`
	Paths      map[string]map[string]openAPIParityOperation `json:"paths"`
	Components struct {
		Schemas         map[string]json.RawMessage       `json:"schemas"`
		Responses       map[string]openAPIParityResponse `json:"responses"`
		Parameters      map[string]json.RawMessage       `json:"parameters"`
		Headers         map[string]json.RawMessage       `json:"headers"`
		SecuritySchemes map[string]json.RawMessage       `json:"securitySchemes"`
	} `json:"components"`
}

func TestOperatorOpenAPIDocumentMatchesRouter(t *testing.T) {
	raw, err := os.ReadFile(openAPIDocumentPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc openAPIParityDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("docs/openapi/operator-v1.json is not JSON: %v", err)
	}
	if doc.OpenAPI != "3.1.0" {
		t.Fatalf("openapi = %q, want 3.1.0", doc.OpenAPI)
	}

	// The operator routes are every pattern operatorRoutes registers plus every
	// JSON route of the console mux. validateOperatorRoutePolicies keeps
	// operatorRoutePolicies equal to the registered set at startup.
	expected := map[string]operatorRoutePolicy{}
	for _, pattern := range (&hub{}).operatorRoutes(http.NewServeMux()) {
		policy, ok := operatorRoutePolicies[pattern]
		if !ok {
			t.Fatalf("%s is registered without a route policy", pattern)
		}
		expected[pattern] = policy
	}
	for pattern, policy := range operatorRoutePolicies {
		if policy.Representation == operatorJSON {
			expected[pattern] = policy
		}
	}

	documented := map[string]openAPIParityOperation{}
	for path, item := range doc.Paths {
		for method, op := range item {
			documented[strings.ToUpper(method)+" "+path] = op
		}
	}
	var problems []string
	for pattern := range expected {
		if _, ok := documented[pattern]; !ok {
			problems = append(problems, fmt.Sprintf("%s is registered but has no operation; add a row to operatorOpenAPIOperations and regenerate", pattern))
		}
	}
	ids := map[string]string{}
	pathParam := regexp.MustCompile(`\{([^}]+)\}`)
	for pattern, op := range documented {
		policy, ok := expected[pattern]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s is documented but the router does not register it", pattern))
			continue
		}
		method, path, _ := strings.Cut(pattern, " ")
		if op.OperationID == "" {
			problems = append(problems, pattern+": operationId is empty")
		} else if previous, dup := ids[op.OperationID]; dup {
			problems = append(problems, fmt.Sprintf("%s: operationId %s is also used by %s", pattern, op.OperationID, previous))
		}
		ids[op.OperationID] = pattern
		if op.Permission != policy.Permission.String() {
			problems = append(problems, fmt.Sprintf("%s: x-clawctl-permission %q, route policy %q", pattern, op.Permission, policy.Permission))
		}

		// Path parameters match the pattern exactly.
		want := map[string]bool{}
		for _, m := range pathParam.FindAllStringSubmatch(path, -1) {
			want[m[1]] = true
		}
		got := map[string]bool{}
		for _, p := range op.Parameters {
			if p.In == "path" {
				got[p.Name] = true
			}
		}
		if fmt.Sprint(sortedOpenAPIKeys(want)) != fmt.Sprint(sortedOpenAPIKeys(got)) {
			problems = append(problems, fmt.Sprintf("%s: path parameters %v, pattern has %v", pattern, sortedOpenAPIKeys(got), sortedOpenAPIKeys(want)))
		}
		if method != "GET" && len(op.RequestBody) == 0 {
			problems = append(problems, pattern+": a write needs a requestBody")
		}

		// Security: at least one requirement, each naming a defined scheme;
		// serviceToken appears exactly when the route accepts service tokens.
		if len(op.Security) == 0 {
			problems = append(problems, pattern+": no security requirement")
		}
		schemes := map[string]bool{}
		for _, requirement := range op.Security {
			if len(requirement) == 0 {
				problems = append(problems, pattern+": an empty security requirement would mean no authentication")
			}
			for name := range requirement {
				schemes[name] = true
				if _, ok := doc.Components.SecuritySchemes[name]; !ok {
					problems = append(problems, fmt.Sprintf("%s: security scheme %s is not defined", pattern, name))
				}
			}
		}
		if schemes["serviceToken"] != policy.ServiceTokenEligible.eligible() {
			problems = append(problems, fmt.Sprintf("%s: serviceToken listed=%t, route accepts service tokens=%t", pattern, schemes["serviceToken"], policy.ServiceTokenEligible.eligible()))
		}
		if schemes["localSession"] == (policy.ServiceTokenEligible == serviceEligibleSelf) {
			problems = append(problems, fmt.Sprintf("%s: localSession listed=%t, but only the service-token self routes refuse sessions", pattern, schemes["localSession"]))
		}

		// Errors: JSON routes name the shared envelope; the one plain-text
		// route names a plain-text error.
		var success int
		for status := range op.Responses {
			if strings.HasPrefix(status, "2") {
				success++
			}
		}
		if success == 0 {
			problems = append(problems, pattern+": no success response")
		}
		media := openAPIParityErrorMedia(doc, op)
		if policy.Representation == operatorPlain {
			if _, ok := media["text/plain"]; !ok || len(media) != 1 {
				problems = append(problems, pattern+": the plain-text route must describe its plain-text error body")
			}
			continue
		}
		if media["application/json"].Schema.Ref != "#/components/schemas/ErrorEnvelope" {
			problems = append(problems, pattern+": the default response must carry the ErrorEnvelope schema as application/json")
		}
	}

	// The envelope is the code/message pair writeErr sends.
	var envelope struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(doc.Components.Schemas["ErrorEnvelope"], &envelope); err != nil {
		problems = append(problems, "ErrorEnvelope: "+err.Error())
	}
	if fmt.Sprint(envelope.Required) != "[code message]" || len(envelope.Properties) != 2 {
		problems = append(problems, fmt.Sprintf("ErrorEnvelope must require exactly code and message, got required=%v properties=%d", envelope.Required, len(envelope.Properties)))
	}

	// Every local reference resolves, and every description is English.
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	problems = append(problems, openAPIDanglingRefs(tree, tree)...)
	for _, r := range string(raw) {
		if unicode.Is(unicode.Han, r) {
			problems = append(problems, "the document contains Han characters; descriptions are English")
			break
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("docs/openapi/operator-v1.json disagrees with the router:\n  %s", strings.Join(problems, "\n  "))
	}
	if len(documented) != len(expected) {
		t.Fatalf("documented %d operations, router has %d", len(documented), len(expected))
	}
}

func openAPIParityErrorMedia(doc openAPIParityDocument, op openAPIParityOperation) map[string]openAPIParityMedia {
	var response openAPIParityResponse
	if err := json.Unmarshal(op.Responses["default"], &response); err != nil {
		return nil
	}
	if name, ok := strings.CutPrefix(response.Ref, "#/components/responses/"); ok {
		response = doc.Components.Responses[name]
	}
	return response.Content
}

func openAPIDanglingRefs(root, node any) []string {
	var problems []string
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			if !openAPIRefResolves(root, ref) {
				problems = append(problems, "dangling $ref "+ref)
			}
		}
		for _, child := range v {
			problems = append(problems, openAPIDanglingRefs(root, child)...)
		}
	case []any:
		for _, child := range v {
			problems = append(problems, openAPIDanglingRefs(root, child)...)
		}
	}
	return problems
}

func openAPIRefResolves(root any, ref string) bool {
	pointer, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return false
	}
	node := root
	for _, part := range strings.Split(pointer, "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		m, ok := node.(map[string]any)
		if !ok {
			return false
		}
		if node, ok = m[part]; !ok {
			return false
		}
	}
	return true
}

func sortedOpenAPIKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
