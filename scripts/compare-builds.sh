#!/usr/bin/env bash
# Fails when two builds of the Go program do not have the same files with the same bytes.
#
# Usage: scripts/compare-builds.sh <folder> <second folder>
set -euo pipefail

first="$(realpath -e "${1:?usage: scripts/compare-builds.sh <folder> <second folder>}")"
second="$(realpath -e "${2:?usage: scripts/compare-builds.sh <folder> <second folder>}")"
sums="$(cd "$first" && sha256sum nms-expeditions-online-linux.tar.gz NMSExpeditionsOnline.exe THIRD-PARTY-LICENSES.txt)"
echo "$sums"
cd "$second"
sha256sum --check --strict <<<"$sums"
