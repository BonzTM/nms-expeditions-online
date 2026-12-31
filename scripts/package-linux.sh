#!/usr/bin/env bash
# Builds dist/nms-expeditions-online-linux.tar.gz from the files that Git tracks.
#
# Usage: scripts/package-linux.sh [output file]
# The same content always gives the same bytes.
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
output="$(realpath -m "${1:-$repo/dist/nms-expeditions-online-linux.tar.gz}")"

cd "$repo"
mkdir -p "$(dirname "$output")"
git ls-files -z -- nms_expeditions_online README.md LICENSE requirements.txt pyproject.toml run.sh \
    | tar --create --null --files-from=- --transform='s,^,nms-expeditions-online/,' \
        --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$(git log -1 --format=%ct)" \
        --mode='u=rwX,go=rX' \
    | gzip --no-name >"$output"
sha256sum "$output"
