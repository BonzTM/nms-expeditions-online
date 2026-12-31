#!/usr/bin/env bash
# Publishes the built files as a release on GitHub. Only the job publish of release.yml runs it.
#
# Usage: scripts/publish-release.sh <tag> <folder with the files>
#
# Both programs have the same file names, and the README links to the latest release. So the
# latest release must not change by accident:
#   2.x.y-rc.z  is a prerelease and never the latest release
#   1.x.y       is not the latest release when a 2.x.y already is
#   all others  GitHub decides by date and version
set -euo pipefail

usage="usage: scripts/publish-release.sh <tag> <folder with the files>"
tag="${1:?$usage}"
folder="${2:?$usage}"

latest_release() { gh api 'repos/{owner}/{repo}/releases/latest' --jq .tag_name; }

# Without an answer this stops, because the wrong program could become the latest release.
before="$(latest_release)"
[ -n "$before" ] || { echo "GitHub names no latest release." >&2; exit 1; }

stays=no
options=(--verify-tag --title "$tag" --notes-file "docs/release-notes/$tag.md")
case "$tag" in
    2.*-rc.*) stays=yes; options+=(--prerelease) ;;
    1.*) case "$before" in 1.*) ;; *) stays=yes ;; esac ;;
    2.*) ;;
    *) echo "The tag $tag belongs to no program." >&2; exit 1 ;;
esac
if [ "$stays" = yes ]; then options+=(--latest=false); fi

# gh uploads the files to a draft and publishes it afterwards.
gh release create "$tag" "$folder"/* "${options[@]}"

after="$(latest_release)"
echo "The latest release was $before and is $after."
if [ "$stays" = yes ] && [ "$after" != "$before" ]; then
    echo "The latest release changed. Correct it: gh release edit $before --latest" >&2
    exit 1
fi
