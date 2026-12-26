package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/TED-H-com/AI-Intune/docs/openapi"
)

// apiReferencePath is the console page that lists the operator API, and
// apiDocumentPath is the OpenAPI document the page is built from. The Hub
// serves that document at the same path from the same embedded bytes.
const (
	apiReferencePath = "/tenant/api"
	apiDocumentPath  = "/v1/operator/openapi.json"
)

// apiReferenceView is the operator API as the console shows it: every
// operation in the embedded OpenAPI document, grouped by its tag.
type apiReferenceView struct {
	// BaseURL is the Hub's public address with /v1/operator/ appended, or
	// empty when the Hub has no public address configured.
	BaseURL      string
	DocumentPath string
	Version      string
	Operations   int
	Writes       int
	TokenOpen    int
	Groups       []apiReferenceGroup
}

type apiReferenceGroup struct {
	Tag        string
	Anchor     string
	Operations []apiReferenceOperation
}

// apiReferenceOperation is one row. Permission and ServiceToken are catalog
// ids, so the page states them in its own language; Summary stays in English,
// as the OpenAPI document writes it.
type apiReferenceOperation struct {
	Method       string
	Path         string
	Summary      string
	Permission   string
	ServiceToken string
}

var apiPermissionText = map[string]string{
	"view":    "shell.permission.view",
	"operate": "shell.permission.operate",
	"admin":   "shell.permission.admin",
}

var apiServiceTokenText = map[string]string{
	"allowed":                   "api_reference.token.allowed",
	"not-allowed":               "api_reference.token.not_allowed",
	"operator-admin-scope":      "api_reference.token.operator_admin",
	"read-only-catalog-scripts": "api_reference.token.read_only_scripts",
	"own-token-only":            "api_reference.token.own_token",
	"script-evidence-only":      "api_reference.token.script_evidence",
}

var apiMethodOrder = map[string]int{"get": 0, "post": 1, "put": 2, "patch": 3, "delete": 4}

// loadAPIReference parses the embedded document once. The document is checked
// against the Hub's routes by a test in cmd/clawctl-hub, so a parse failure or
// an unknown permission here means this build is broken, not that a request
// was bad.
var loadAPIReference = sync.OnceValues(func() (apiReferenceView, error) {
	return buildAPIReference(openapi.OperatorV1)
})

func buildAPIReference(document []byte) (apiReferenceView, error) {
	var doc struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		Tags []struct {
			Name string `json:"name"`
		} `json:"tags"`
		Paths map[string]map[string]struct {
			Summary      string   `json:"summary"`
			Tags         []string `json:"tags"`
			Permission   string   `json:"x-clawctl-permission"`
			ServiceToken string   `json:"x-clawctl-service-token"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(document, &doc); err != nil {
		return apiReferenceView{}, fmt.Errorf("operator OpenAPI document: %w", err)
	}
	view := apiReferenceView{DocumentPath: apiDocumentPath, Version: doc.Info.Version}
	groups := map[string]*apiReferenceGroup{}
	var order []string
	for _, tag := range doc.Tags {
		if _, ok := groups[tag.Name]; !ok {
			groups[tag.Name] = &apiReferenceGroup{Tag: tag.Name, Anchor: "api-" + tag.Name}
			order = append(order, tag.Name)
		}
	}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if _, ok := apiMethodOrder[method]; !ok {
				return apiReferenceView{}, fmt.Errorf("operator OpenAPI document: %s %s: unknown method", method, path)
			}
			permission, ok := apiPermissionText[op.Permission]
			if !ok {
				return apiReferenceView{}, fmt.Errorf("operator OpenAPI document: %s %s: unknown permission %q", method, path, op.Permission)
			}
			token, ok := apiServiceTokenText[op.ServiceToken]
			if !ok {
				return apiReferenceView{}, fmt.Errorf("operator OpenAPI document: %s %s: unknown service token rule %q", method, path, op.ServiceToken)
			}
			if len(op.Tags) == 0 || strings.TrimSpace(op.Summary) == "" {
				return apiReferenceView{}, fmt.Errorf("operator OpenAPI document: %s %s: no tag or summary", method, path)
			}
			group, ok := groups[op.Tags[0]]
			if !ok {
				group = &apiReferenceGroup{Tag: op.Tags[0], Anchor: "api-" + op.Tags[0]}
				groups[op.Tags[0]] = group
				order = append(order, op.Tags[0])
			}
			group.Operations = append(group.Operations, apiReferenceOperation{
				Method: strings.ToUpper(method), Path: path, Summary: op.Summary,
				Permission: permission, ServiceToken: token,
			})
			view.Operations++
			if method != "get" {
				view.Writes++
			}
			if op.ServiceToken != "not-allowed" {
				view.TokenOpen++
			}
		}
	}
	for _, tag := range order {
		group := groups[tag]
		if len(group.Operations) == 0 {
			continue
		}
		sort.Slice(group.Operations, func(i, j int) bool {
			a, b := group.Operations[i], group.Operations[j]
			if a.Path != b.Path {
				return a.Path < b.Path
			}
			return apiMethodOrder[strings.ToLower(a.Method)] < apiMethodOrder[strings.ToLower(b.Method)]
		})
		view.Groups = append(view.Groups, *group)
	}
	if view.Operations == 0 {
		return apiReferenceView{}, fmt.Errorf("operator OpenAPI document lists no operations")
	}
	return view, nil
}

// apiReference is the console page that lists the operator API, so an
// operator can find the document and see what a script may call without
// leaving the console.
func (s *Server) apiReference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL != nil && (r.URL.ForceQuery || r.URL.RawQuery != "") {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("api_reference.refusal.query"))
		return
	}
	reference, err := loadAPIReference()
	if err != nil {
		s.fail(w, r, "read the operator API reference", err)
		return
	}
	if s.hubBase != "" {
		reference.BaseURL = s.hubBase + "/v1/operator/"
	}
	s.render(w, r, "api_reference.html", page{
		TitleText: localized("api_reference.page"), Nav: "tenant-api",
		APIReference: &reference,
	})
}
