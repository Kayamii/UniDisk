#!/usr/bin/env bash
# Release information from CHANGELOG.md, used by CI and the Publish workflow.
#
#   release-info.sh notes VERSION      print the CHANGELOG notes for VERSION
#                                      (e.g. 1.2.0 or 1.2.0-rc.1); fails if the
#                                      section is missing or empty
#   release-info.sh pending            print the newest version in CHANGELOG.md
#                                      that has no vX.Y.Z git tag yet, or
#                                      nothing if every version is released;
#                                      fails if that version's notes are empty,
#                                      it is not valid semver, or it is not
#                                      newer than the latest stable tag
#   release-info.sh newest             print the newest version in CHANGELOG.md,
#                                      released or not
#
# A release is made by merging a pull request that moves the "Unreleased"
# entries into a "## [X.Y.Z] — YYYY-MM-DD" section (see CONTRIBUTING.md).
set -euo pipefail

changelog="${CHANGELOG:-CHANGELOG.md}"
semver='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'

die() { echo "release-info: $*" >&2; exit 1; }

# notes VERSION: the lines between "## [VERSION]" and the next "## " heading
# (or the link definitions at the end of the file), trimmed.
notes() {
  local v="$1" out
  out=$(awk -v v="$v" '
    index($0, "## [" v "]") == 1 { on = 1; next }
    on && (/^## / || /^\[[^]]+\]: /) { exit }
    on { print }
  ' "$changelog" | sed -e '/./,$!d' | sed -e ':a' -e '/^\n*$/{$d;N;ba' -e '}')
  [ -n "$(printf '%s' "$out" | tr -d '[:space:]')" ] ||
    die "CHANGELOG.md has no notes for $v (expected a '## [$v] — <date>' section with entries)"
  printf '%s\n' "$out"
}

# The newest released version heading in the changelog (not "Unreleased").
# (Each grep below may legitimately match nothing; under pipefail that must
# not fail the script.)
newest() {
  { grep -oE '^## \[[^]]+\]' "$changelog" || true; } | sed -E 's/^## \[(.*)\]$/\1/' |
    { grep -v -i '^unreleased$' || true; } | head -n1
}

# Highest stable vX.Y.Z tag, without the "v".
latest_tag() {
  git tag --list 'v*' | sed 's/^v//' | { grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' || true; } |
    sort -t. -k1,1n -k2,2n -k3,3n | tail -n1
}

# a_gt_b A B: is A's X.Y.Z core greater than B's (pre-release of a newer core
# counts as newer)?
a_gt_b() {
  local a="${1%%-*}" b="${2%%-*}"
  [ "$a" != "$b" ] && [ "$(printf '%s\n%s\n' "$a" "$b" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n1)" = "$a" ]
}

pending() {
  local v last
  v=$(newest)
  if [ -z "$v" ]; then
    grep -qE '^## \[' "$changelog" ||
      echo "release-info: warning: no '## [X.Y.Z]' headings in $changelog; nothing to release" >&2
    return 0
  fi
  if git rev-parse -q --verify "refs/tags/v$v" >/dev/null; then
    return 0 # already released
  fi
  [[ "$v" =~ $semver ]] || die "CHANGELOG version '$v' is not semver (X.Y.Z or X.Y.Z-pre)"
  last=$(latest_tag)
  if [ -n "$last" ] && ! a_gt_b "$v" "$last"; then
    die "CHANGELOG version $v is not newer than the latest release v$last"
  fi
  notes "$v" >/dev/null
  echo "$v"
}

case "${1:-}" in
  notes) [ -n "${2:-}" ] || die "usage: $0 notes VERSION"; notes "$2" ;;
  pending) pending ;;
  newest) newest ;;
  *) die "usage: $0 notes VERSION | pending | newest" ;;
esac
