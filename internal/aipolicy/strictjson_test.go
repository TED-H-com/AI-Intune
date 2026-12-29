package aipolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestImportsAreStandardLibraryOnly(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal("cannot read package directory")
	}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("cannot parse imports in %s", name)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(path, "/")
			if err != nil || strings.Contains(first, ".") || strings.HasPrefix(path, "github.com/") {
				t.Errorf("non-standard import in %s", name)
			}
		}
	}
}

func requireError(t *testing.T, err error, code Code, path string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("expected code %s at %s", code, path)
	}
	if CodeOf(err) != code || e.Path != path {
		t.Fatalf("got %s at %s, want %s at %s", e.Code, e.Path, code, path)
	}
}

func jsonBytes(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal("cannot encode fixture")
	}
	return b
}

func TestPolicyError(t *testing.T) {
	e := &Error{Code: CodeRoleInvalid}
	if e.Error() != "role_invalid" || CodeOf(errors.New("other")) != "" || CodeOf(nil) != "" {
		t.Fatal("unexpected error classification")
	}
	e.Path = "duties[3]"
	if e.Error() != "role_invalid: duties[3]" || CodeOf(fmt.Errorf("outer: %w", e)) != CodeRoleInvalid {
		t.Fatal("unexpected wrapped document error")
	}
}

func TestDecodeStrict(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"duplicate", `{"role":"a","role":"b"}`},
		{"nested duplicate", `{"guidance":{"allowed":[],"allowed":[]}}`},
		{"array duplicate", `{"requirements":{"mcp":{"deny":[{"id":"a","\u0069d":"a"}]}}}`},
		{"uppercase", `{"Role":"a"}`},
		{"kelvin", "{\"\u212a\":1}"},
		{"unknown field", `{"unknown":1}`},
		{"trailing value", `{} {}`},
		{"trailing garbage", `{} xx`},
		{"trailing delimiter", `{}]`},
		{"invalid UTF-8", "{\"role\":\"\xff\"}"},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Role
			if decodeStrict([]byte(tc.input), &r) == nil {
				t.Fatal("strict decoder accepted invalid document")
			}
		})
	}
	for _, key := range []string{"", "Role", "\u212a", "1a", "a-b", strings.Repeat("a", 65)} {
		var obj map[string]any
		if decodeStrict(jsonBytes(t, map[string]int{key: 1}), &obj) == nil {
			t.Fatal("accepted invalid decoded object key")
		}
	}
	var r Role
	if decodeStrict([]byte(" \n{\"role\":\"test\"}\t \n"), &r) != nil || r.Role != "test" {
		t.Fatal("whitespace around document must be accepted")
	}
}
