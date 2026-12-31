#!/usr/bin/env bash
# Downloads the published files of 1.1.3, for the proof of AC-30: the Go program and the
# last Python program clean up after each other.
#
# Usage: scripts/fetch-1.1.3.sh <folder> <file name>...
set -euo pipefail

declare -A sums=(
    [NMSExpeditionsOnline.exe]=176b9e41bbaad3721a79329bca52f2057c2efaa0a65daa14ee7fc7aac78df8f2
    [nms-expeditions-online-linux.tar.gz]=738d68dc6386a7a141c7f8cc44c44b002c0adf2c0e74059c280ef757b52760ac
)
releases=https://github.com/BonzTM/nms-expeditions-online/releases/download/1.1.3

folder="${1:?usage: scripts/fetch-1.1.3.sh <folder> <file name>...}"
shift
[ "$#" -gt 0 ] || { echo "fetch-1.1.3: name at least one file" >&2; exit 1; }
mkdir -p "$folder"
cd "$folder"
for name in "$@"; do
    [ -n "${sums[$name]:-}" ] || { echo "fetch-1.1.3: 1.1.3 has no file $name" >&2; exit 1; }
    curl --fail --silent --show-error --location --retry 3 --max-time 120 --output "$name.part" "$releases/$name"
    echo "${sums[$name]}  $name.part" | sha256sum --check --strict
    mv "$name.part" "$name"
done
