#!/usr/bin/env bash
# Tests ops/release-notes.sh: which lines of a changelog become a version's
# release notes, which links are pointed at the tag, and that every such link
# in this repository's own changelog names a file that exists.

set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
NOTES="$ROOT/ops/release-notes.sh"
CHANGELOG="${RELEASE_NOTES_CHANGELOG:-$ROOT/CHANGELOG.md}"
REPO=https://example.test/owner/project
WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT
passed=0
skipped=0

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

same() { # same <name> <expected file> <actual file>
  diff -u "$2" "$3" >"$WORK/diff" || {
    cat "$WORK/diff" >&2
    fail "$1"
  }
  passed=$((passed + 1))
}

cat >"$WORK/CHANGELOG.md" <<'CHANGELOG'
# Changelog

## [Unreleased]

- A line that quotes a heading, `## [v1.2.3]`, starts no section.
- Not released: [guide](docs/GUIDE.md).

## [v1.2.3] - 2026-01-02

First paragraph with [a guide](docs/GUIDE.md) and [a section](docs/GUIDE.md#one-section).

### Added

- Two on one line: [first](ops/tool/README.md), [second](CHANGELOG.md).
- Left alone: [site](https://example.test/page), [mail](mailto:someone@example.test), [anchor](#added).
- A path with a space is not a link target: [text](docs/a b.md).

## [v1.2.3-rc.1] - 2026-01-01

- The pre-release: [guide](docs/GUIDE.md).

## [v1.0.0] - 2025-12-01

- The first: [guide](docs/GUIDE.md).

[Unreleased]: https://example.test/owner/project/compare/v1.2.3...HEAD
[v1.2.3]: https://example.test/owner/project/releases/tag/v1.2.3
CHANGELOG

cat >"$WORK/want-v1.2.3" <<'WANT'
First paragraph with [a guide](https://example.test/owner/project/blob/v1.2.3/docs/GUIDE.md) and [a section](https://example.test/owner/project/blob/v1.2.3/docs/GUIDE.md#one-section).

### Added

- Two on one line: [first](https://example.test/owner/project/blob/v1.2.3/ops/tool/README.md), [second](https://example.test/owner/project/blob/v1.2.3/CHANGELOG.md).
- Left alone: [site](https://example.test/page), [mail](mailto:someone@example.test), [anchor](#added).
- A path with a space is not a link target: [text](docs/a b.md).
WANT
"$NOTES" v1.2.3 "$WORK/CHANGELOG.md" "$REPO" >"$WORK/got"
same "the section of v1.2.3, links at its tag" "$WORK/want-v1.2.3" "$WORK/got"

"$NOTES" v1.2.3 "$WORK/CHANGELOG.md" "$REPO/" >"$WORK/got"
same "a repository URL with a trailing slash" "$WORK/want-v1.2.3" "$WORK/got"

printf '%s\n' '- The pre-release: [guide](https://example.test/owner/project/blob/v1.2.3-rc.1/docs/GUIDE.md).' >"$WORK/want"
"$NOTES" v1.2.3-rc.1 "$WORK/CHANGELOG.md" "$REPO" >"$WORK/got"
same "a pre-release has its own section and tag" "$WORK/want" "$WORK/got"

printf '%s\n' '- The first: [guide](https://example.test/owner/project/blob/v1.0.0/docs/GUIDE.md).' >"$WORK/want"
"$NOTES" v1.0.0 "$WORK/CHANGELOG.md" "$REPO" >"$WORK/got"
same "the last section stops before the link definitions" "$WORK/want" "$WORK/got"

: >"$WORK/want"
"$NOTES" v9.9.9 "$WORK/CHANGELOG.md" "$REPO" >"$WORK/got"
same "a version with no section prints nothing" "$WORK/want" "$WORK/got"

check_section() { # check_section <name> <expected>
  printf '%s\n' "$2" >"$WORK/want"
  "$NOTES" v1.2.3 "$WORK/$1.md" "$REPO" >"$WORK/got"
  same "$1" "$WORK/want" "$WORK/got"
}

fixture() { # fixture <name> <body> <expected>
  printf '## [v1.2.3] - 2026-01-02\n\n%s\n' "$2" >"$WORK/$1.md"
  check_section "$1" "$3"
}

blob="$REPO/blob/v1.2.3"
block='```md
## not a heading
[example](docs/x.md)
```'
fixture backticks "$block
[guide](docs/x.md)" "$block
[guide]($blob/docs/x.md)"

block='   ~~~~md
~~~
```
## not a heading
[example](docs/x.md)
  ~~~~~
~~~
[example](../outside.md)
~~~'
fixture tildes "$block
[guide](docs/x.md)" "$block
[guide]($blob/docs/x.md)"

inline="\`[example](docs/x.md)\`"
fixture inline "$inline [guide](docs/x.md)" "$inline [guide]($blob/docs/x.md)"
double="\`\`a \` [example](docs/x.md)\`\`"
fixture double "$double [guide](docs/x.md)" "$double [guide]($blob/docs/x.md)"
fixture unmatched '` [guide](docs/x.md)' '` '"[guide]($blob/docs/x.md)"
fixture dot '[guide](./docs/x.md)' "[guide]($blob/docs/x.md)"
fixture root '[guide](/docs/x.md)' "[guide]($blob/docs/x.md)"
fixture fragment '[guide](docs/x.md#part)' "[guide]($blob/docs/x.md#part)"
fixture title '[guide](docs/x.md "Title")' "[guide]($blob/docs/x.md \"Title\")"
fixture image '![alt](docs/x.png)' "![alt]($REPO/raw/v1.2.3/docs/x.png)"
fixture nested '![alt [text]](/docs/x.png#part "Title") [guide](docs/x.md)' \
  "![alt [text]]($REPO/raw/v1.2.3/docs/x.png#part \"Title\") [guide]($blob/docs/x.md)"
fixture empty-target '[text]()' '[text]()'
unchanged='[site](https://example.test) [mail](mailto:someone@example.test) [up](#top) [host](//host/x) [other](git+ssh:repo)'
fixture external "$unchanged" "$unchanged"
fixture pair '[one](docs/x.md) [two](docs/y.md)' "[one]($blob/docs/x.md) [two]($blob/docs/y.md)"

fixture definitions 'First.

[guide]: ./docs/x.md#part "Title"

Read [guide].

[Unreleased]: https://example.test

[v1.2.3]: docs/y.md
' "First.

[guide]: $blob/docs/x.md#part \"Title\"

Read [guide]."

fixture last '[guide](docs/x.md)' "[guide]($blob/docs/x.md)"
awk '{printf "%s\r\n", $0}' "$WORK/last.md" >"$WORK/crlf.md"
check_section crlf "[guide]($blob/docs/x.md)"

cat >"$WORK/prefix.md" <<'CHANGELOG'
```
## [v1.2.3]
Example.
```
## [v1.2.30]
Patch 30.
## [v1.2.3-rc.1]
Release candidate.
## [v1.2.3]
Patch 3.
## [v1.2.3]
Duplicate.
CHANGELOG
check_section prefix 'Patch 3.'

printf '## [v1.2.3]\n\n[guide]: docs/x.md\n\n' >"$WORK/empty.md"
: >"$WORK/want"
"$NOTES" v1.2.3 "$WORK/empty.md" "$REPO" >"$WORK/got"
same "an empty section prints nothing" "$WORK/want" "$WORK/got"

usage_error() {
  local rc=0
  local -a args=("$@")
  "$NOTES" "${args[@]}" >"$WORK/got" 2>"$WORK/err" || rc=$?
  if [[ $rc -ne 2 || -s "$WORK/got" ]] || ! grep -q '^usage: ' "$WORK/err"; then
    fail "arguments '${args[*]}': exit $rc"
  fi
  passed=$((passed + 1))
}

usage_error 1.2.3 "$WORK/CHANGELOG.md" "$REPO"
usage_error v1.2.3 "$WORK/missing.md" "$REPO"
usage_error v1.2.3 "$WORK/CHANGELOG.md" http://example.test/x
usage_error v1.2.3 "$WORK/CHANGELOG.md"
usage_error v1.2.3 "$WORK/CHANGELOG.md" "$REPO?query"

link_error() { # link_error <name> <line> <target>
  local rc=0
  local -a args=(v1.2.3 "$WORK/$1.md" "$REPO")
  printf '## [v1.2.3]\n[guide](docs/x.md)\n%s\nEnd.\n' "$2" >"$WORK/$1.md"
  "$NOTES" "${args[@]}" >"$WORK/got" 2>"$WORK/err" || rc=$?
  [[ $rc -eq 1 ]] || fail "$1: exit $rc"
  : >"$WORK/want"
  same "$1 prints no partial notes" "$WORK/want" "$WORK/got"
  printf 'release notes: link target %s leaves the repository\n' "$3" >"$WORK/want"
  same "$1 error" "$WORK/want" "$WORK/err"
}

link_error escape '[bad](docs/../x.md#part "Title")' 'docs/../x.md#part'
link_error escape-image '![bad](/../x.png)' '/../x.png'
link_error escape-definition '[bad]: ..' '..'

# Read headings and destinations independently of the rewrite rules.
extract() { # extract versions|targets <file>
  python3 - "$1" "$2" <<'PY'
import re
import sys

mode, filename = sys.argv[1:]
fence = ""
with open(filename, encoding="utf-8") as lines:
    for line in lines:
        marker = re.match(r" {0,3}(`{3,}|~{3,})", line)
        if marker:
            if not fence:
                fence = marker[1]
            elif marker[1].startswith(fence):
                fence = ""
            continue
        if fence:
            continue
        if mode == "versions":
            heading = re.match(r"## \[(v[0-9]+\.[0-9]+\.[0-9]+[^]]*)\]", line)
            if heading:
                print(heading[1])
            continue

        line = re.sub(r"(?<!`)(`+)(?!`).*?(?<!`)\1(?!`)", " ", line)
        for target in re.findall(r"\]\(([^)\s]+)[^)]*\)", line):
            print(target)
        definition = re.match(r" {0,3}\[[^]]+\]:\s+(\S+)", line)
        if definition:
            print(definition[1])
PY
}

versions="$(extract versions "$CHANGELOG")"
[[ -n "$versions" ]] || fail "CHANGELOG.md has no released version"
top="${versions%%$'\n'*}"
while IFS= read -r version; do
  "$NOTES" "$version" "$CHANGELOG" "$REPO" >"$WORK/notes"
  [[ -s "$WORK/notes" ]] || fail "CHANGELOG.md section $version is empty"
  targets="$(extract targets "$WORK/notes")"
  tag="$(git -C "$ROOT" tag --list "$version")"
  if [[ -z "$tag" && $version != "$top" ]]; then
    echo "skipped $version: tag not present"
    skipped=$((skipped + 1))
  fi
  while IFS= read -r target; do
    case "$target" in
      "$REPO/blob/$version/"*|"$REPO/raw/$version/"*) path="${target#"$REPO"/*/"$version"/}" ;;
      https://*|mailto:*|'#'*|'') continue ;;
      *) fail "CHANGELOG.md section $version has an invalid link target: $target" ;;
    esac
    path="${path%%[?#]*}"
    if [[ -n "$tag" ]]; then
      git -C "$ROOT" cat-file -e "refs/tags/$tag:$path" || fail "CHANGELOG.md section $version links $path, missing at $version"
    elif [[ $version == "$top" ]]; then
      [[ -e "$ROOT/$path" ]] || fail "CHANGELOG.md section $version links $path, missing in the working tree"
    else
      continue
    fi
    passed=$((passed + 1))
  done <<<"$targets"
done <<<"$versions"

summary="Passed $passed release notes checks."
if [[ $skipped -gt 0 ]]; then summary+=" Skipped $skipped."; fi
echo "$summary"
