#!/usr/bin/env bash
# Tests check-release.sh and publish-release.sh with a copy of the documents and a stand-in for gh.
# Nothing here reaches GitHub.
#
# Usage: scripts/test-release.sh
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
checks=0
failed=0

# expect <name> <wanted> <found>
expect() {
    checks=$((checks + 1))
    if [ "$2" != "$3" ]; then
        failed=$((failed + 1))
        printf 'FAIL %s: wanted "%s", got "%s"\n' "$1" "$2" "$3"
    fi
}

# project <version in pyproject.toml> <changelog heading>...: a copy with these documents
project() {
    rm -rf "$work/project"
    mkdir -p "$work/project/scripts" "$work/project/docs/release-notes"
    cp "$repo/scripts/check-release.sh" "$work/project/scripts/"
    printf '[project]\nversion = "%s"\n' "$1" >"$work/project/pyproject.toml"
    shift
    printf '# Changelog\n\n## [Unreleased]\n' >"$work/project/CHANGELOG.md"
    local heading
    for heading in "$@"; do
        printf '\n## [%s] - 2027-01-01\n\nText\n' "$heading" >>"$work/project/CHANGELOG.md"
        echo notes >"$work/project/docs/release-notes/$heading.md"
    done
}
accepts() { if "$work/project/scripts/check-release.sh" "$1" >/dev/null 2>&1; then echo yes; else echo no; fi; }

test_check() {
    project 1.1.3 2.0.0-rc.1 1.1.3
    expect "a candidate" yes "$(accepts 2.0.0-rc.1)"
    expect "a version without documents" no "$(accepts 2.0.0)"
    local tag
    for tag in v2.0.0 2.0.0-rc.0 2.0.0-beta.1 1.2.0-rc.1 3.0.0 2.00.1 '2.0.0-rc.1;id'; do
        expect "the tag $tag" no "$(accepts "$tag")"
    done
    project 1.1.4 1.1.4 2.0.0-rc.1 1.1.3
    expect "1.1.4 above the candidate" yes "$(accepts 1.1.4)"
    project 1.1.4 2.0.0-rc.1 1.1.4 1.1.3
    expect "1.1.4 below the candidate" yes "$(accepts 1.1.4)"
    expect "an old version of the same program" no "$(accepts 1.1.3)"
    project 1.1.3 2.0.0-rc.1 1.1.4 1.1.3
    expect "another version in pyproject.toml" no "$(accepts 1.1.4)"
    project 1.1.3 2.0.0-rc.1
    rm "$work/project/docs/release-notes/2.0.0-rc.1.md"
    expect "no release notes" no "$(accepts 2.0.0-rc.1)"
    project 1.1.3 2.0.0-rc.1
    sed -i 's/^## \[Unreleased\]/&\n\n- an open entry/' "$work/project/CHANGELOG.md"
    expect "an open entry" no "$(accepts 2.0.0-rc.1)"
}

# The stand-in knows the latest release before and after gh release create.
make_gh() {
    mkdir -p "$work/bin" "$work/dist"
    touch "$work/dist/file"
    cat >"$work/bin/gh" <<'GH'
#!/usr/bin/env bash
case "$*" in
    api*releases/latest*)
        if [ "$BEFORE" = error ]; then echo "HTTP 502" >&2; exit 1; fi
        if [ -e "$LOG" ]; then echo "$AFTER"; else echo "$BEFORE"; fi ;;
    "release create"*) echo "$*" >"$LOG" ;;
    *) echo "unexpected: gh $*" >&2; exit 1 ;;
esac
GH
    chmod +x "$work/bin/gh"
}

# publish <tag> <latest before> [latest after]: prints the exit code and the two flags
publish() {
    local code=0 log="$work/gh.log"
    rm -f "$log"
    BEFORE="$2" AFTER="${3:-$2}" LOG="$log" PATH="$work/bin:$PATH" \
        "$repo/scripts/publish-release.sh" "$1" "$work/dist" >/dev/null 2>&1 || code=$?
    if [ ! -e "$log" ]; then echo "$code nothing"; return; fi
    echo "$code$(grep -oE -- ' --(prerelease|latest)[^ ]*' "$log" | tr -d '\n')"
}

test_publish() {
    make_gh
    expect "1.x while 1.x is the latest" "0" "$(publish 1.1.4 1.1.3 1.1.4)"
    expect "1.x after 2.0.0" "0 --latest=false" "$(publish 1.1.4 2.0.0)"
    expect "1.x after 2.0.0 becomes the latest" "1 --latest=false" "$(publish 1.1.4 2.0.0 1.1.4)"
    expect "a candidate" "0 --prerelease --latest=false" "$(publish 2.0.0-rc.1 1.1.3)"
    expect "a candidate after 2.0.0" "0 --prerelease --latest=false" "$(publish 2.1.0-rc.1 2.0.0)"
    expect "a candidate becomes the latest" "1 --prerelease --latest=false" "$(publish 2.0.0-rc.1 1.1.3 2.0.0-rc.1)"
    expect "2.0.0" "0" "$(publish 2.0.0 1.1.3 2.0.0)"
    expect "no answer from GitHub" "1 nothing" "$(publish 1.1.4 error)"
    expect "no latest release" "1 nothing" "$(publish 1.1.4 "")"
    expect "another program" "1 nothing" "$(publish 3.0.0 1.1.3)"
}

test_check
test_publish
echo "test-release: $checks checks, $failed failed"
[ "$checks" -eq 25 ] && [ "$failed" -eq 0 ]
