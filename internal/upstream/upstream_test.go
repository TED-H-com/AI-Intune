package upstream

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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

// npm runs a dependency's install script only when package.json allows that
// package by name: npm 12 skips the others, and npm ci --strict-allow-scripts
// refuses to install at all. Claude Code puts its binary in place in its
// install script, so a release installed without it has nothing to check. The
// allowances must match the lockfile both ways: a script nobody allowed stops
// the install, and an allowance for a script that is gone would let a later one
// run without anyone having looked.
func TestRepositoryPinsAllowExactlyTheInstallScriptsInTheLockfile(t *testing.T) {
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
			HasInstallScript bool `json:"hasInstallScript"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	var inLockfile, allowed []string
	for path, entry := range lock.Packages {
		if entry.HasInstallScript {
			inLockfile = append(inLockfile, path)
		}
	}
	for _, pin := range pins {
		if pin.InstallScript {
			allowed = append(allowed, "node_modules/"+pin.NPMPackage)
		}
	}
	sort.Strings(inLockfile)
	sort.Strings(allowed)
	if strings.Join(inLockfile, " ") != strings.Join(allowed, " ") {
		t.Fatalf("install scripts in package-lock.json: %v\nallowed by allowScripts in package.json: %v\nthe two lists must be the same",
			inLockfile, allowed)
	}
}

// The workflow is where the allowances are enforced on the npm the runner has
// today. Without --strict-allow-scripts that npm runs every install script and
// only warns; --ignore-scripts would install Claude Code without its binary.
// The other two flags replace the allowances with the command line's own.
func TestUpstreamWorkflowInstallsUnderTheInstallScriptPolicy(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "upstream.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var installs []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		for _, flag := range []string{"--ignore-scripts", "--dangerously-allow-all-scripts", "--allow-scripts"} {
			if strings.Contains(line, flag+" ") || strings.Contains(line, flag+"=") || strings.HasSuffix(line, flag) {
				t.Fatalf("upstream.yml runs %q; %s would replace the allowances in %s", line, flag, PinsFile)
			}
		}
		if strings.HasPrefix(line, "npm ") && !strings.HasPrefix(line, "npm --version") {
			installs = append(installs, line)
		}
	}
	if len(installs) != 1 || !strings.HasPrefix(installs[0], "npm ci ") {
		t.Fatalf("upstream.yml runs npm as %q, want one npm ci", installs)
	}
	if !strings.Contains(installs[0]+" ", " --strict-allow-scripts ") {
		t.Fatalf("upstream.yml runs %q, want it to pass --strict-allow-scripts", installs[0])
	}
}

// The watch tests are as current as the workflow's last run. Each package of
// this module that a watch test imports holds a rule the test checks, so a
// change there must start the workflow on the pull request and on main. The
// probe reads a version through its own package and the packages that package
// imports; the Agent accepts one in its executors.
func TestUpstreamWorkflowRunsWhenAWatchedRuleChanges(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "upstream.yml"))
	if err != nil {
		t.Fatal(err)
	}
	triggers := workflowPathFilters(string(raw))
	const module = "github.com/TED-H-com/AI-Intune/"
	watchTests := []string{"cmd/clawctl-agent/upstream_release_test.go", "internal/probe/upstream_release_test.go"}
	want := []string{".github/workflows/upstream.yml", "ops/upstream/**"}
	for _, file := range watchTests {
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(file)), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		imports := 0
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if dir, ok := strings.CutPrefix(path, module); ok {
				want = append(want, dir+"/**")
				imports++
			}
		}
		if imports == 0 {
			t.Fatalf("%s imports no package of this module", file)
		}
	}
	want = append(want, "internal/probe/**", "cmd/clawctl-agent/*_executor.go")
	probeFiles, err := filepath.Glob(filepath.Join(root, "internal", "probe", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	probeImports := 0
	for _, file := range probeFiles {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if dir, ok := strings.CutPrefix(path, module); ok {
				want = append(want, dir+"/**")
				probeImports++
			}
		}
	}
	if probeImports == 0 {
		t.Fatal("internal/probe imports no package of this module")
	}
	for _, event := range []string{"pull_request", "push"} {
		paths := triggers[event]
		if len(paths) == 0 {
			t.Fatalf("upstream.yml has no paths filter for %s", event)
		}
		for _, path := range want {
			if !slices.Contains(paths, path) {
				t.Errorf("upstream.yml %s paths lack %s: a change there would not start the workflow\npaths: %v", event, path, paths)
			}
		}
		for _, file := range watchTests {
			if !slices.Contains(paths, file) && !slices.Contains(paths, filepath.ToSlash(filepath.Dir(file))+"/**") {
				t.Errorf("upstream.yml %s paths lack the watch test %s", event, file)
			}
		}
	}
}

// workflowPathFilters reads the `paths:` list of each event under `on:`.
func workflowPathFilters(workflow string) map[string][]string {
	filters := map[string][]string{}
	event, inPaths := "", false
	for _, line := range strings.Split(workflow, "\n") {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
		case indent == 0:
			event, inPaths = "", false
		case indent == 2 && strings.HasSuffix(trimmed, ":"):
			event, inPaths = strings.TrimSuffix(trimmed, ":"), false
		case indent == 4:
			inPaths = trimmed == "paths:"
		case inPaths && strings.HasPrefix(trimmed, "- "):
			filters[event] = append(filters[event], strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
		}
	}
	return filters
}

func TestParsePinsRefusesWhatWouldWeakenTheCheck(t *testing.T) {
	const good = `{"private": true, "dependencies": {
		"@anthropic-ai/claude-code": "2.1.348", "@openai/codex": "0.178.0", "@xai-official/grok": "1.0.112"}}`
	if _, err := ParsePins([]byte(good)); err != nil {
		t.Fatalf("good pins refused: %v", err)
	}
	withScript := strings.Replace(good, `"private": true`, `"private": true, "allowScripts": {"@anthropic-ai/claude-code": true}`, 1)
	pins, err := ParsePins([]byte(withScript))
	if err != nil {
		t.Fatalf("pins that allow one install script refused: %v", err)
	}
	for _, pin := range pins {
		if want := pin.PackageID == "claude-code"; pin.InstallScript != want {
			t.Fatalf("%s: InstallScript = %v, want %v", pin.NPMPackage, pin.InstallScript, want)
		}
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
		"script of an unwatched package": {strings.Replace(good, `"private": true`, `"private": true, "allowScripts": {"left-pad": true}`, 1),
			`allows install scripts for left-pad;`},
		"script of one version": {strings.Replace(good, `"private": true`, `"private": true, "allowScripts": {"@openai/codex@0.178.0": true}`, 1),
			`allows install scripts for @openai/codex@0.178.0;`},
		"script denied": {strings.Replace(good, `"private": true`, `"private": true, "allowScripts": {"@anthropic-ai/claude-code": false}`, 1),
			`denies the install script of @anthropic-ai/claude-code`},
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
