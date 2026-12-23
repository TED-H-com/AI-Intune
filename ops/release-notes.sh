#!/usr/bin/env bash
# Print the release notes of one version: its "## [<version>] - ..." section
# of a changelog, with links to repository files and raw images at that tag.
#
# Usage: ops/release-notes.sh vMAJOR.MINOR.PATCH[-pre] <changelog> <repository URL>
#
# Prints nothing when the changelog has no such section or the section is
# empty. Links with a scheme, a leading // or only an anchor stay unchanged.

set -euo pipefail

[[ $# -eq 3 && -f $2 && $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ && $3 =~ ^https://[A-Za-z0-9./_-]+$ ]] || {
  echo "usage: $0 vMAJOR.MINOR.PATCH[-pre] <changelog> <repository URL>" >&2
  exit 2
}
version=$1 changelog=$2 repository=${3%/}

awk -v version="$version" -v repo="$repository" '
  # Keep the title and fragment intact. Only the path can leave the repository.
  function destination(text, image,    target, path) {
    target = text
    sub(/[[:space:]].*$/, "", target)
    if (target ~ /^[A-Za-z][A-Za-z0-9+.-]*:/ || target ~ /^(\/\/|#)/)
      return text
    path = target
    sub(/[?#].*$/, "", path)
    if (path ~ /(^|\/)\.\.(\/|$)/) {
      print "release notes: link target " target " leaves the repository" > "/dev/stderr"
      exit 1
    }
    sub(/^\//, "", text)
    sub(/^\.\//, "", text)
    return repo (image ? "/raw/" : "/blob/") version "/" text
  }

  # Only a run of the same length closes a span. An unmatched run is literal.
  function span(s, width,    pos) {
    pos = width
    while (match(substr(s, pos + 1), /`+/)) {
      pos += RSTART + RLENGTH - 1
      if (RLENGTH == width) return pos
    }
    return width
  }

  # Match each closing bracket to its opener, including brackets in image text.
  function links(s,    out, n, token, depth, images, image) {
    while (match(s, /`+|\[|\]\([^[:space:])]+([[:space:]]+"[^"]*")?\)|\]/)) {
      out = out substr(s, 1, RSTART - 1)
      s = substr(s, RSTART)
      n = RLENGTH
      if (substr(s, 1, 1) == "`") n = span(s, n)
      token = substr(s, 1, n)
      if (token == "[") {
        images[++depth] = (out ~ /!$/)
      } else if (substr(token, 1, 1) == "]") {
        image = depth && images[depth]
        if (depth) depth--
        if (n > 1) token = "](" destination(substr(token, 3, n - 3), image) ")"
      }
      out = out token
      s = substr(s, n + 1)
    }
    return out s
  }

  {
    sub(/\r$/, "")
    code = (fence != "")
    if (match($0, /^ ? ? ?(```+|~~~+)/)) {
      mark = substr($0, 1, RLENGTH)
      sub(/^ +/, "", mark)
      if (!code) fence = mark
      else if (index(mark, fence) == 1) fence = ""
      code = 1
    }
    if (!on) {
      if (!code && index($0, "## [" version "]") == 1) on = 1
      next
    }
    if (!code && /^## /) exit
    if (!count && !NF) next

    # Keep definitions and blanks only up to the last line of body text.
    body[++count] = $0
    fenced[count] = code
    if (!code && match($0, /^ ? ? ?\[[^]]+\]:[ \t]+[^[:space:]]/))
      prefix[count] = RLENGTH - 1
    else if (code || NF)
      last = count
  }

  END {
    # Resolve every target before printing any part of the section.
    for (i = 1; i <= last; i++) {
      if (fenced[i]) continue
      if (prefix[i]) {
        rest = substr(body[i], prefix[i] + 1)
        body[i] = substr(body[i], 1, prefix[i]) destination(rest, 0)
      } else {
        body[i] = links(body[i])
      }
    }
    for (i = 1; i <= last; i++) print body[i]
  }
' "$changelog"
