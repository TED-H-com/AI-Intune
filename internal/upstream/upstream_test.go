package upstream

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoPinsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", filepath.FromSlash(PinsFile))
}

// The pin file in the repository is what Dependabot edits and what the
// upstream workflow installs. It must stay readable after every bump.
func TestRepositoryPinsNameEveryWatchedCLIAtAnExactRelease(t *testing.T) {
	pins, err := ReadPins(repoPinsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]string{}
	for _, pin := range pins {
		tools[pin.PackageID] = pin.Tool
	}
	want := map[string]string{"claude-code": "claude", "codex": "codex", "grok": "grok"}
	if len(tools) != len(want) {
		t.Fatalf("pins = %+v, want one each for %v", pins, want)
	}
	for id, tool := range want {
		if tools[id] != tool {
			t.Fatalf("package %s probes %q, want %q", id, tools[id], tool)
		}
	}
}

// npm ci refuses a lockfile that disagrees with package.json, but only when
// the workflow runs. Catch a hand edit of one file without the other here.
func TestRepositoryLockfileMatchesThePins(t *testing.T) {
	pins, err := ReadPins(repoPinsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(repoPinsPath(t)), "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Packages map[string]struct {
			Version      string            `json:"version"`
			Resolved     string            `json:"resolved"`
			Integrity    string            `json:"integrity"`
			Dependencies map[string]string `json:"dependencies"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	root := lock.Packages[""]
	for _, pin := range pins {
		if got := root.Dependencies[pin.NPMPackage]; got != pin.Version {
			t.Fatalf("lockfile root asks for %s %q, package.json pins %q", pin.NPMPackage, got, pin.Version)
		}
		entry, ok := lock.Packages["node_modules/"+pin.NPMPackage]
		if !ok || entry.Version != pin.Version {
			t.Fatalf("lockfile resolves %s to %q, package.json pins %q", pin.NPMPackage, entry.Version, pin.Version)
		}
	}
	for path, entry := range lock.Packages {
		if path == "" {
			continue
		}
		if !strings.HasPrefix(entry.Resolved, "https://registry.npmjs.org/") || !strings.HasPrefix(entry.Integrity, "sha512-") {
			t.Fatalf("%s resolves from %q with integrity %q; want the public npm registry and a sha512 digest",
				path, entry.Resolved, entry.Integrity)
		}
	}
}

func TestParsePinsRefusesWhatWouldWeakenTheCheck(t *testing.T) {
	const good = `{"private": true, "dependencies": {
		"@anthropic-ai/claude-code": "2.1.348", "@openai/codex": "0.178.0", "@xai-official/grok": "1.0.112"}}`
	if _, err := ParsePins([]byte(good)); err != nil {
		t.Fatalf("good pins refused: %v", err)
	}
	cases := map[string]struct{ doc, want string }{
		"range": {strings.Replace(good, `"0.178.0"`, `"^0.178.0"`, 1),
			`pins @openai/codex at "^0.178.0"`},
		"prerelease": {strings.Replace(good, `"1.0.112"`, `"1.0.113-beta.1"`, 1),
			`pins @xai-official/grok at "1.0.113-beta.1"`},
		"missing": {strings.Replace(good, `"@openai/codex": "0.178.0", `, ``, 1),
			`does not pin @openai/codex`},
		"unwatched": {strings.Replace(good, `"@openai/codex": "0.178.0"`, `"@openai/codex": "0.178.0", "left-pad": "1.3.0"`, 1),
			`not watched: left-pad`},
		"public":  {strings.Replace(good, `"private": true`, `"private": false`, 1), `"private": true`},
		"scripts": {strings.Replace(good, `"private": true`, `"private": true, "scripts": {"postinstall": "x"}`, 1), `must not have scripts`},
		"dev": {strings.Replace(good, `"private": true`, `"private": true, "devDependencies": {"left-pad": "1.3.0"}`, 1),
			`dependencies only`},
		"not json": {`{`, `not valid JSON`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParsePins([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}
