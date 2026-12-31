#!/usr/bin/env bash
# Fails when a tag does not match the version, the changelog and the release notes.
#
# Usage: scripts/check-release.sh <tag>
set -euo pipefail

tag="${1:?usage: scripts/check-release.sh <tag>}"
cd "$(dirname "${BASH_SOURCE[0]}")/.."

version="$(python3 -c 'import tomllib; print(tomllib.load(open("pyproject.toml", "rb"))["project"]["version"])')"
changelog="$(sed -n 's/^## \[\([^]]*\)\].*/\1/p' CHANGELOG.md | grep -vx Unreleased | sed -n 1p)"
unreleased="$(awk '/^## /{inside = /^## \[Unreleased\]/; next} inside && NF' CHANGELOG.md)"
notes="docs/release-notes/$tag.md"

failed=0
require_equal() {
    if [ "$2" != "$tag" ]; then
        echo "The tag is '$tag', but $1 is '$2'." >&2
        failed=1
    fi
}
require_equal "the version in pyproject.toml" "$version"
require_equal "the newest heading of CHANGELOG.md" "$changelog"
if [ -n "$unreleased" ]; then
    echo "CHANGELOG.md still has entries under [Unreleased]." >&2
    failed=1
fi
if [ ! -s "$notes" ]; then
    echo "$notes is missing or empty." >&2
    failed=1
fi
[ "$failed" -eq 0 ] && echo "The tag $tag matches the version, the changelog and $notes."
exit "$failed"
