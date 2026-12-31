#!/usr/bin/env bash
# Fails when a tag does not match the version, the changelog and the release notes.
#
# Usage: scripts/check-release.sh <tag>
#   1.x.y                 the Python program. Its version is in pyproject.toml
#   2.x.y or 2.x.y-rc.z   the Go program. The build takes its version from the tag, and
#                         `make go-artifact-check` compares what the program prints
set -euo pipefail

tag="${1:?usage: scripts/check-release.sh <tag>}"
cd "$(dirname "${BASH_SOURCE[0]}")/.."

# The newest heading of the same program, because 1.x and 2.x are released side by side.
changelog="$(sed -n 's/^## \[\([^]]*\)\].*/\1/p' CHANGELOG.md | grep -E "^${tag%%.*}\." | sed -n 1p || true)"
unreleased="$(awk '/^## /{inside = /^## \[Unreleased\]/; next} inside && NF' CHANGELOG.md)"
notes="docs/release-notes/$tag.md"

failed=0
require_equal() {
    if [ "$2" != "$tag" ]; then
        echo "The tag is '$tag', but $1 is '$2'." >&2
        failed=1
    fi
}
number='(0|[1-9][0-9]*)'
if [[ "$tag" =~ ^1\.$number\.$number$ ]]; then
    program=Python
    require_equal "the version in pyproject.toml" "$(python3 -c \
        'import tomllib; print(tomllib.load(open("pyproject.toml", "rb"))["project"]["version"])')"
elif [[ "$tag" =~ ^2\.$number\.$number(-rc\.[1-9][0-9]*)?$ ]]; then
    program=Go
else
    echo "The tag '$tag' is not 1.x.y, 2.x.y or 2.x.y-rc.z." >&2
    exit 1
fi
require_equal "the newest heading of this program in CHANGELOG.md" "$changelog"
if [ -n "$unreleased" ]; then
    echo "CHANGELOG.md still has entries under [Unreleased]." >&2
    failed=1
fi
if [ ! -s "$notes" ]; then
    echo "$notes is missing or empty." >&2
    failed=1
fi
[ "$failed" -eq 0 ] && echo "The tag $tag matches the changelog and $notes. It releases the $program program."
exit "$failed"
