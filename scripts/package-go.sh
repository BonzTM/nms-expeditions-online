#!/usr/bin/env bash
# Builds what a player of the Go program downloads beside the exe: the Linux archive, and
# the licenses of the code inside both programs.
#
# Usage: scripts/package-go.sh <linux program> <output folder>
# The same commit, program and Go version always give the same bytes.
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
program="$(realpath "${1:?usage: scripts/package-go.sh <linux program> <output folder>}")"
output="$(realpath -m "${2:?usage: scripts/package-go.sh <linux program> <output folder>}")"
name=nms-expeditions-online
stage="$(mktemp -d)"
trap 'rm -rf -- "$stage"' EXIT

cd "$repo"
export GOWORK=off

# Some distributions move the license out of the Go folder.
go_license() {
    local root file
    root="$(go env GOROOT)"
    for file in "$root/LICENSE" /usr/share/licenses/go/LICENSE; do
        if [ -s "$file" ]; then cat "$file"; return; fi
    done
    echo "package-go: the license of Go is not in $root" >&2
    return 1
}

# Prints "<module> <version> <folder>" for each module that one of the programs contains.
modules() {
    local system
    for system in linux windows; do
        GOOS=$system GOARCH=amd64 CGO_ENABLED=0 go list -deps \
            -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' "./cmd/$name"
    done | sort -u
}

licenses() {
    local list module version folder
    echo "NMS Expeditions Online contains code of other projects. These are their licenses."
    printf '\n==== Go %s: runtime and standard library ====\n\n' "$(go env GOVERSION | cut -d- -f1)"
    go_license
    list="$(modules)"
    while read -r module version folder; do
        printf '\n==== %s %s ====\n\n' "$module" "$version"
        cat "$folder/LICENSE"
    done <<<"$list"
}

mkdir -p "$output" "$stage/$name"
licenses >"$stage/licenses"
install -m 644 "$stage/licenses" "$output/THIRD-PARTY-LICENSES.txt"
install -m 755 "$program" "$stage/$name/$name"
install -m 755 packaging/linux/run.sh "$stage/$name/run.sh"
install -m 644 packaging/linux/README.md LICENSE "$output/THIRD-PARTY-LICENSES.txt" "$stage/$name/"
tar --create --directory="$stage" --sort=name --owner=0 --group=0 --numeric-owner \
    --mtime="@$(git log -1 --format=%ct)" --mode='u=rwX,go=rX' "$name" \
    | gzip --no-name >"$stage/archive"
install -m 644 "$stage/archive" "$output/$name-linux.tar.gz"
cd "$output"
sha256sum "$name-linux.tar.gz" THIRD-PARTY-LICENSES.txt
